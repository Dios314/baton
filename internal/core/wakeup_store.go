package core

import (
	"database/sql"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
)

func (s *Store) Wakeup(key string) (Wakeup, error) {
	return get[Wakeup](s.db, "wakeup", key)
}

func (s *Store) Wakeups() ([]Wakeup, error) {
	return list[Wakeup](s.db, "wakeup", "ORDER BY seq DESC")
}

func (s *Store) WakeupReceipts(key string) ([]WakeupReceipt, error) {
	return list[WakeupReceipt](s.db, "wakeup_receipt", "AND data->>'key'=? ORDER BY seq DESC", key)
}

func (s *Store) ExplainWakeup(key string) (x WakeupExplanation, err error) {
	err = s.transaction(func(tx *sql.Tx) error {
		w, err := get[Wakeup](tx, "wakeup", key)
		if err != nil {
			return err
		}
		x.Rule = w
		switch w.Trigger.Kind {
		case "until":
			reason, observed, detail, err := observeWakeup(tx, w)
			if err != nil {
				return err
			}
			x.Met, x.Observed, x.Detail = reason != "", observed, detail
			if x.Met && w.Baseline != "" && conditionKey(w, observed) == w.Baseline {
				x.Met, x.Detail = false, "当前结果与登记时相同，等待新结果"
			}
		case "on":
			x.Detail = "等待登记后的事件 " + w.Trigger.Event
		case "at":
			x.Met = s.clock().UnixMilli() >= w.DueMS
			x.Detail = "计划时间 " + time.UnixMilli(w.DueMS).UTC().Format(time.RFC3339Nano)
		}
		if w.ReceiptID != "" {
			r, err := get[WakeupReceipt](tx, "wakeup_receipt", w.ReceiptID)
			if err != nil {
				return err
			}
			summary := w.State + " · " + r.Reason + " · " + r.State
			if w.Trigger.Kind == "on" {
				x.Met = r.Reason == "event"
				x.Observed = r.Observed
				x.Detail = summary + " · " + w.Trigger.Event
			} else {
				x.Detail = summary + " · 当前复核 · " + x.Detail
			}
			if (r.State == "failed" || r.State == "withdrawn") && r.EventID != "" {
				e, err := get[Entry](tx, "event", r.EventID)
				if err != nil {
					return err
				}
				x.Rule.LastError = e.Error
				if e.Error == "" && w.Target.Kind == "script" && r.State == "withdrawn" && w.State == "fired" {
					x.Rule.LastError = "领取前脚本版本或触发条件已变化，未执行"
				}
			}
		} else if w.State != "armed" {
			x.Detail = w.State
			if w.Trigger.Kind != "on" {
				x.Detail += " · " + w.Trigger.Kind + " · " + w.Instruction
			}
		} else if w.Deadline != nil && !s.clock().Before(*w.Deadline) {
			x.Detail = "已到截止时间，等待超时处理"
		} else if c, err := control(tx); err != nil {
			return err
		} else if c.Status != "active" {
			x.Detail = c.Status + " · " + x.Detail
		}
		return nil
	})
	return
}

func (s *Store) CancelWakeup(key string, revision int64) (Wakeup, error) {
	return s.wakeAction(key, revision, true)
}

func (s *Store) CheckWakeup(key string, revision int64) (Wakeup, error) {
	return s.wakeAction(key, revision, false)
}

func (s *Store) wakeAction(key string, revision int64, cancel bool) (w Wakeup, err error) {
	err = s.transaction(func(tx *sql.Tx) error {
		c, err := wakeControl(tx)
		if err != nil {
			return err
		}
		w, err = get[Wakeup](tx, "wakeup", key)
		if err != nil {
			return err
		}
		if revision != w.Revision {
			return ErrConflict
		}
		if !cancel {
			if c.Status == "active" && w.State == "armed" {
				now := s.clock()
				if isProbe(w) && w.CheckDueMS > now.UnixMilli() {
					// Do not let manual rechecks bypass the minimum check interval.
					if w.CheckedAt != nil && now.Before(w.CheckedAt.Add(5*time.Second)) {
						return nil
					}
					w.CheckDueMS = now.UnixMilli()
					if err := put(tx, "wakeup", w.Key, w); err != nil {
						return err
					}
				}
				if isProbe(w) && w.Deadline != nil && now.Before(*w.Deadline) {
					return nil
				}
				return evaluateWakeup(tx, &w, now)
			}
			return nil
		}
		if w.State == "cancelled" {
			return nil
		}
		if w.State == "expired" && !recurring(w) {
			return ErrConflict
		}
		if err := withdrawWakeup(tx, w, s.clock()); err != nil {
			return err
		}
		w.State = "cancelled"
		return put(tx, "wakeup", key, w)
	})
	if err == nil {
		s.signal()
	}
	return
}

func wakeControl(tx *sql.Tx) (Control, error) {
	c, err := control(tx)
	if err == nil && c.Status == "frozen" {
		return c, ErrPaused
	}
	return c, err
}

func (s *Store) SaveWakeup(in WakeupSpec, revision int64) (w Wakeup, err error) {
	err = s.transaction(func(tx *sql.Tx) error {
		var e error
		w, e = wakeRegister(tx, in, revision, s.clock(), false)
		return e
	})
	if err == nil {
		s.signal()
	}
	return
}

// The task owner still has to save the waiting task in this transaction.
// Evaluation must not race ahead of that write.
func registerTaskWakeup(tx *sql.Tx, spec WakeupSpec, now time.Time) (Wakeup, error) {
	return wakeRegister(tx, spec, 0, now, true)
}

func wakeRegister(tx *sql.Tx, in WakeupSpec, revision int64, now time.Time, task bool) (Wakeup, error) {
	c, err := wakeControl(tx)
	if err != nil {
		return Wakeup{}, err
	}
	if task != (in.Target.Kind == "task") {
		return Wakeup{}, invalid("task targets require task wait")
	}
	if err := wakeNormalize(&in); err != nil {
		return Wakeup{}, err
	}
	old, err := get[Wakeup](tx, "wakeup", in.Key)
	if err != nil && !errors.Is(err, ErrMissing) {
		return Wakeup{}, err
	}
	if revision < 0 || revision > old.Revision {
		return Wakeup{}, ErrConflict
	}
	if err == nil {
		if old.Target.Kind == "task" && !task {
			return Wakeup{}, ErrConflict
		}
		if in.SourceRunID != "" && in.SourceRunID == old.SourceRunID && in.Thread == "" {
			in.Thread = old.Thread
		}
		// Resolve neither the clock nor mutable target metadata on a retry.
		if fingerprint(in) == fingerprint(old.WakeupSpec) {
			return old, nil
		}
	}
	if revision != old.Revision {
		return Wakeup{}, ErrConflict
	}

	w := Wakeup{WakeupSpec: in, Revision: revision + 1, State: "armed", CreatedAt: now}
	// A versioned edit may retain the original management run after it
	// has ended. Never let an edit use that run to select another thread.
	if w.Target.Kind == "script" && w.Target == old.Target && w.SourceRunID != "" && w.SourceRunID == old.SourceRunID && w.Thread == old.Thread {
		// A deadline-only edit must not repin the script to a different release.
		w.ScriptVersion, w.ScriptSHA, w.SourceEventID = old.ScriptVersion, old.ScriptSHA, old.SourceEventID
	} else if w.Target.Kind == "chat" && old.Target.Kind == "chat" && w.SourceRunID != "" &&
		w.SourceRunID == old.SourceRunID && w.Thread == old.Thread {
		w.ChatAgent, w.Execution, w.SourceEventID = old.ChatAgent, old.Execution, old.SourceEventID
	} else if err := wakeBindTarget(tx, c, &w, now); err != nil {
		return Wakeup{}, err
	}
	if err := bindSubscription(tx, &w, now); err != nil {
		return Wakeup{}, err
	}
	if err := wakeValidateRefs(tx, w); err != nil {
		return Wakeup{}, err
	}
	if w.Trigger.Kind == "at" {
		w.DueMS = wakeResolveTime(now, w.Trigger.At, w.Trigger.After).UnixMilli()
	} else {
		d := wakeResolveTime(now, w.ExpiresAt, w.ExpiresIn)
		w.Deadline, w.DueMS = &d, d.UnixMilli()
	}
	if revision != 0 && old.State != "cancelled" && (old.State != "expired" || recurring(old)) {
		if err := withdrawWakeup(tx, old, now); err != nil {
			return Wakeup{}, err
		}
	}
	if isProbe(w) && w.Trigger.Match == "next" {
		w.Baseline = "awaiting-check"
	} else if w.Trigger.Match == "next" || w.Trigger.Condition != nil && w.Trigger.Condition.Type == "file" && w.Trigger.Condition.All == "changed" {
		reason, observed, _, err := observeWakeup(tx, w)
		if err != nil {
			return Wakeup{}, err
		}
		if reason != "" {
			w.Baseline = conditionKey(w, observed)
		}
	}
	if err := put(tx, "wakeup", w.Key, w); err != nil {
		return Wakeup{}, err
	}
	if !task && c.Status == "active" {
		if err := evaluateWakeup(tx, &w, now); err != nil {
			return Wakeup{}, err
		}
	}
	return w, nil
}

func wakeResolveTime(now time.Time, absolute *time.Time, seconds int64) time.Time {
	if absolute != nil {
		return *absolute
	}
	return now.Add(time.Duration(seconds) * time.Second)
}

// Normalize only caller input. Keep relative times in the spec, and copy
// pointer/slice fields before canonicalizing so the caller can reuse them.
func wakeNormalize(in *WakeupSpec) error {
	in.Instruction = strings.TrimSpace(in.Instruction)
	if in.Mode == "" {
		in.Mode = "once"
	}
	if !identifier.MatchString(in.Key) || in.Instruction == "" || len(in.Instruction) > 8192 ||
		in.Thread != "" && !identifier.MatchString(in.Thread) {
		return invalid("wakeup key, thread_id and instruction")
	}
	if err := normalizeSubscription(in); err != nil {
		return err
	}
	if err := wakeNormalizeTarget(in); err != nil {
		return err
	}
	return wakeNormalizeTrigger(in)
}

func wakeNormalizeTarget(in *WakeupSpec) error {
	target := in.Target
	defaultTimeout := "end"
	switch target.Kind {
	case "chat":
		if target.ScriptID != "" || target.TaskID != "" || in.SourceRunID == "" && in.Thread == "" {
			return invalid("chat requires a management run or thread_id")
		}
		defaultTimeout = "wake"
	case "script":
		if !identifier.MatchString(target.ScriptID) || target.TaskID != "" {
			return invalid("script target requires script_id")
		}
		if in.SourceRunID == "" && in.Thread == "" {
			in.Thread = "main"
		}
	case "task":
		if !identifier.MatchString(target.TaskID) || target.ScriptID != "" || in.SourceRunID == "" {
			return invalid("task target requires task_id and source_run_id")
		}
		defaultTimeout = "block"
	default:
		return invalid("wakeup target")
	}
	if in.OnTimeout == "" {
		in.OnTimeout = defaultTimeout
	}
	if in.OnTimeout != defaultTimeout && !(target.Kind == "chat" && in.OnTimeout == "end") && !(target.Kind == "task" && in.OnTimeout == "wake") {
		return invalid("on_timeout for %s", target.Kind)
	}
	return nil
}

func wakeNormalizeTrigger(in *WakeupSpec) error {
	t := &in.Trigger
	if t.Match == "" {
		t.Match = "current"
	}
	if t.Match != "current" && !(t.Kind == "until" && t.Match == "next") {
		return invalid("trigger match")
	}
	if t.Event != "signal" && (t.Source != "" || t.SignalType != "") || t.Event != "file.changed" && t.Event != "file.deleted" && t.Path != "" {
		return invalid("unexpected event filters")
	}
	const maxSeconds = math.MaxInt64 / int64(time.Second)
	if t.After < 0 || t.After > maxSeconds || in.ExpiresIn < 0 || in.ExpiresIn > maxSeconds {
		return invalid("duration out of range")
	}
	if t.Kind != "on" && (t.Event != "" || t.TaskID != "" || t.ScriptID != "") ||
		t.Kind != "until" && t.Condition != nil {
		return invalid("conflicting trigger fields")
	}
	if t.Kind == "at" {
		if (t.At == nil) == (t.After == 0) || in.ExpiresAt != nil || in.ExpiresIn != 0 {
			return invalid("use exactly one of at or after_seconds without expiration")
		}
		if t.At != nil {
			if t.At.IsZero() {
				return invalid("at")
			}
			at := t.At.UTC()
			t.At = &at
		}
		return nil
	}
	if t.At != nil || t.After != 0 {
		return invalid("at and after_seconds require a time trigger")
	}
	if in.ExpiresAt != nil {
		if in.ExpiresAt.IsZero() || in.ExpiresIn != 0 {
			return invalid("expires_at or expires_in_seconds")
		}
		at := in.ExpiresAt.UTC()
		in.ExpiresAt = &at
	} else if in.ExpiresIn == 0 {
		in.ExpiresIn = 86400
	}
	switch t.Kind {
	case "on":
		switch t.Event {
		case "signal":
			if !identifier.MatchString(t.Source) || !identifier.MatchString(t.SignalType) || t.TaskID != "" || t.ScriptID != "" {
				return invalid("signal requires source and signal_type")
			}
		case "file.changed", "file.deleted":
			if !ValidPath(t.Path) || t.TaskID != "" || t.ScriptID != "" {
				return invalid("file event requires a managed path")
			}
		case "task.done", "task.blocked", "task.cancelled":
			if t.ScriptID != "" || t.TaskID != "" && !identifier.MatchString(t.TaskID) ||
				in.Target.Kind == "script" && (t.Event == "task.blocked" || t.Event == "task.cancelled") {
				return invalid("task event filter or target")
			}
		case "script.succeeded", "script.failed":
			if t.TaskID != "" || t.ScriptID != "" && !identifier.MatchString(t.ScriptID) {
				return invalid("script event filter")
			}
		default:
			return invalid("wakeup event")
		}
	case "until":
		if t.Condition == nil {
			return invalid("until requires a condition")
		}
		cond := *t.Condition
		t.Condition = &cond
		return wakeNormalizeCondition(&cond, in.Target.Kind)
	default:
		return invalid("trigger kind")
	}
	return nil
}

func wakeNormalizeCondition(cond *WakeupCondition, target string) error {
	if cond.Type != "file" && cond.Path != "" || cond.Type != "check" && (cond.CheckID != "" || cond.Interval != 0) {
		return invalid("conflicting condition fields")
	}
	switch cond.Type {
	case "file", "check":
		if len(cond.IDs) != 0 || cond.WakeOnBlocked || cond.EventID != "" {
			return invalid("unexpected condition fields")
		}
		if cond.Type == "file" {
			if cond.All == "" {
				cond.All = "exists"
			}
			if !ValidPath(cond.Path) || cond.All != "exists" && cond.All != "changed" && cond.All != "deleted" {
				return invalid("managed file and exists, changed or deleted required")
			}
		} else {
			if cond.Interval == 0 {
				cond.Interval = 60
			}
			if !identifier.MatchString(cond.CheckID) || cond.Interval < 5 || cond.Interval > 86400 || cond.All != "" {
				return invalid("check requires published script and interval_seconds 5..86400")
			}
		}
	case "tasks":
		if cond.All == "" {
			cond.All = "done"
		}
		if cond.All != "done" || cond.EventID != "" || len(cond.IDs) < 1 || len(cond.IDs) > 50 ||
			cond.WakeOnBlocked && target != "chat" {
			return invalid("tasks condition")
		}
		cond.IDs = slices.Clone(cond.IDs)
		slices.Sort(cond.IDs)
		for i, id := range cond.IDs {
			if !identifier.MatchString(id) || i > 0 && id == cond.IDs[i-1] {
				return invalid("invalid or duplicate task_id %q", id)
			}
		}
	case "script_event":
		if cond.All == "" {
			cond.All = "terminal"
		}
		if cond.All != "terminal" || !identifier.MatchString(cond.EventID) || len(cond.IDs) != 0 || cond.WakeOnBlocked {
			return invalid("script_event condition")
		}
	default:
		return invalid("condition type")
	}
	return nil
}

// All routing metadata comes from the same project snapshot as the rule.
func wakeBindTarget(tx *sql.Tx, c Control, w *Wakeup, now time.Time) error {
	var r Run
	var e Entry
	var err error
	if w.SourceRunID != "" {
		if c.Status != "active" || c.Owner != w.SourceRunID || c.Until <= now.UnixMilli() {
			return ErrConflict
		}
		r, err = get[Run](tx, "run", w.SourceRunID)
		if err != nil {
			return err
		}
		if r.ID != c.Owner || r.Epoch != c.Epoch || r.ProjectID != c.ID || r.State != "running" ||
			w.Thread != "" && w.Thread != r.Thread {
			return ErrConflict
		}
		e, err = get[Entry](tx, "event", r.EventID)
		if err != nil {
			return err
		}
		if e.ProjectID != c.ID || e.Thread != r.Thread || e.State != "claimed" || e.LastRun != r.ID {
			return ErrConflict
		}
		w.Thread, w.SourceEventID = r.Thread, r.EventID
	}

	switch w.Target.Kind {
	case "script":
		d, err := activeScript(tx, w.Target.ScriptID)
		if errors.Is(err, ErrMissing) {
			return invalid("unknown script %q", w.Target.ScriptID)
		}
		if err != nil {
			return err
		}
		if d.SHA == "" || d.AutoRepair {
			return invalid("script must be published with auto_repair disabled")
		}
		w.ScriptVersion, w.ScriptSHA = d.Version, d.SHA
	case "task":
		if r.TaskID != w.Target.TaskID || e.TaskID != r.TaskID || e.Type != "task.pick" {
			return ErrConflict
		}
		t, err := get[Task](tx, "task", r.TaskID)
		if err != nil {
			return err
		}
		if t.Status != "running" || t.RunID != r.ID || t.LastEvent != e.ID || t.Thread != w.Thread {
			return ErrConflict
		}
	case "chat":
		if w.SourceRunID == "" {
			// A steering input shares its owner's run and is not itself
			// the source event of that run. Bind to a standalone message.
			events, err := list[Entry](tx, "event", `AND data->>'thread_id'=? AND data->>'source'='chat'
				AND data->>'type'='user.message' AND data->>'steer_run_id' IS NULL
				AND data->>'state'!='suppressed' ORDER BY seq DESC LIMIT 1`, w.Thread)
			if err != nil {
				return err
			}
			if len(events) == 0 {
				return invalid("unknown chat thread %q", w.Thread)
			}
			e = events[0]
			if e.LastRun != "" {
				r, err = get[Run](tx, "run", e.LastRun)
				if err != nil {
					return err
				}
				if r.EventID != e.ID || r.Thread != e.Thread || r.ProjectID != c.ID {
					return ErrConflict
				}
			}
		}
		if chatChoice(e) == "" || e.ProjectID != c.ID || r.TaskID != "" || r.ScriptID != "" {
			return invalid("chat target requires a management conversation")
		}
		w.bindWakeChat(e, r)
	}
	return nil
}

func wakeValidateRefs(tx *sql.Tx, w Wakeup) error {
	cond := w.Trigger.Condition
	if cond != nil && cond.Type == "script_event" {
		e, err := get[Entry](tx, "event", cond.EventID)
		if errors.Is(err, ErrMissing) || err == nil && e.ScriptID == "" {
			return invalid("expected an existing script event %q", cond.EventID)
		}
		return err
	}
	var ids []string
	if cond != nil {
		ids = cond.IDs
	} else if w.Target.Kind == "task" && w.Trigger.TaskID != "" {
		ids = []string{w.Trigger.TaskID}
	}
	// Only task waits can deadlock. Walk their prerequisites once, without
	// loading unrelated tasks or modifying the normalized set of watched IDs.
	seen := map[string]bool{}
	for len(ids) > 0 {
		id := ids[0]
		ids = ids[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		if id == w.Target.TaskID {
			return invalid("task cannot wait for itself or its dependents")
		}
		t, err := get[Task](tx, "task", id)
		if errors.Is(err, ErrMissing) {
			return invalid("unknown task %q", id)
		}
		if err != nil {
			return err
		}
		if w.Target.Kind == "task" {
			ids = append(ids, t.DependsOn...)
		}
	}
	return nil
}

func (w *Wakeup) bindWakeChat(e Entry, r Run) {
	w.SourceEventID, w.ChatAgent, w.Execution = e.ID, e.ChatAgent, e.Execution
	if w.ChatAgent == "default" && r.Agent != "" {
		w.ChatAgent = r.Agent
	}
	if w.Execution.Profile == "" && r.Runtime != nil {
		w.Execution.Profile = r.Runtime.Profile
	}
	if w.Execution.Model == "" && r.Model != r.Agent {
		w.Execution.Model = r.Model
	}
	if w.Execution.Effort == "" {
		w.Execution.Effort = r.Effort
	}
}
