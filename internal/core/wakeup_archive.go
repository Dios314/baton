package core

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"
)

// Check both directions after all records, including historical script
// versions, have been restored. Record order does not imply ownership.
func validateWakeupArchive(q reader, project string, events map[string]Entry, rules map[string]Wakeup, receipts map[string]WakeupReceipt) error {
	type selection struct {
		thread, agent string
		execution     Execution
	}
	chats := map[selection]bool{}
	delivered := map[string]bool{}
	for _, e := range events {
		if isVerificationEvent(e) {
			if err := validateVerificationEvent(q, e, rules); err != nil {
				return err
			}
		}
		if e.Type == "user.message" && chatChoice(e) != "" {
			chats[selection{e.Thread, e.ChatAgent, e.Execution}] = true
		}
		if strings.HasPrefix(e.Type, "wakeup.") || e.Source == "scheduler" && e.Type != "timer.due" {
			if e.Type != "wakeup.fired" || e.Source != "scheduler" || e.TaskID != "" || e.WorkID != "" ||
				e.ScriptQuestion != "" || e.RepairRun != "" || !identifier.MatchString(e.Thread) {
				return invalid("reserved wakeup event")
			}
			r, ok := receipts[strings.TrimPrefix(e.Key, "wakeup/")]
			if !ok || r.LeaderID != "" || e.Key != "wakeup/"+r.ID || r.EventID != e.ID || r.TaskID != "" ||
				(e.ScriptID == "") == (e.ChatAgent == "") || e.ScriptID != "" && e.Execution != (Execution{}) {
				return invalid("unbound wakeup delivery")
			}
			if !validArchivedGroup(e, r, receipts, delivered) {
				return invalid("wakeup delivery group")
			}
		} else if _, grouped := e.Payload["wakeups"]; grouped && e.Type == "task.pick" {
			return invalid("grouped task wakeup")
		} else if (e.ChatAgent != "" || e.Execution != (Execution{})) && chatChoice(e) == "" {
			return invalid("unexpected chat selection")
		}
	}
	for _, w := range rules {
		if w.Revision < 1 || !identifier.MatchString(w.Thread) || strings.TrimSpace(w.Instruction) == "" ||
			!validArchivedSubscription(w) || !validArchivedTrigger(q, events, w) {
			return invalid("wakeup definition %q", w.Key)
		}

		src := events[w.SourceEventID]
		if w.SourceEventID != "" && src.ID == "" {
			return invalid("missing wakeup source")
		}
		if w.SourceRunID != "" {
			run, err := get[Run](q, "run", w.SourceRunID)
			if err != nil || run.ID != w.SourceRunID || run.ProjectID != project || src.ID == "" ||
				run.Thread != src.Thread || run.Thread != w.Thread || run.EventID != src.ID {
				return invalid("wakeup source run")
			}
			if w.Target.Kind == "chat" && chatChoice(src) == "" {
				return invalid("wakeup source chat")
			}
		} else if w.Target.Kind == "script" && w.SourceEventID != "" {
			return invalid("unbound wakeup source")
		}
		if w.Target.Kind != "chat" && (w.ChatAgent != "" || w.Execution != (Execution{})) ||
			w.Target.Kind != "script" && (w.ScriptVersion != 0 || w.ScriptSHA != "" || w.Target.ScriptID != "") ||
			w.Target.Kind != "task" && w.Target.TaskID != "" {
			return invalid("mixed wakeup targets")
		}
		switch w.Target.Kind {
		case "chat":
			valid := chats[selection{w.Thread, w.ChatAgent, w.Execution}] && chatChoice(src) == w.ChatAgent && src.Execution == w.Execution
			id := w.SourceRunID
			if id == "" {
				id = src.LastRun
			}
			if id != "" {
				r, err := get[Run](q, "run", id)
				if err != nil || r.Thread != w.Thread || r.EventID != src.ID || r.ProjectID != project {
					return invalid("wakeup chat origin")
				}
				var resolved Wakeup
				resolved.bindWakeChat(src, r)
				valid = valid || (resolved.ChatAgent == w.ChatAgent && resolved.Execution == w.Execution)
			}
			if w.ChatAgent == "" || src.Thread != w.Thread || chatChoice(src) == "" || !valid ||
				w.OnTimeout != "" && w.OnTimeout != "wake" && w.OnTimeout != "end" {
				return invalid("wakeup chat selection")
			}
		case "script":
			if !validArchivedScript(q, w.Target.ScriptID, w.ScriptVersion, w.ScriptSHA) || w.OnTimeout != "" && w.OnTimeout != "end" {
				return invalid("wakeup script version")
			}
		case "task":
			t, err := get[Task](q, "task", w.Target.TaskID)
			if err != nil || t.ID != w.Target.TaskID || t.Thread != w.Thread ||
				w.OnTimeout != "" && w.OnTimeout != "wake" && w.OnTimeout != "block" {
				return invalid("wakeup task")
			}
			if w.SourceRunID != "" {
				run, err := get[Run](q, "run", w.SourceRunID)
				if err != nil {
					return invalid("wakeup task source")
				}
				if submitted := run.TaskReceipt; submitted != nil && submitted.VerificationPending() &&
					(!verificationMatches(q, *submitted, w, events[submitted.VerifyEventID]) ||
						w.State == "armed" && !t.VerificationPending()) {
					return invalid("unbound verification rule")
				}
			}
		default:
			return invalid("wakeup target")
		}
	}

	type revision struct {
		key     string
		version int64
	}
	// Sequence, not archive order or wall time, identifies the latest hit.
	history := map[revision]map[int]string{}
	for _, r := range receipts {
		w, ok := rules[r.Key]
		v := revision{r.Key, r.Revision}
		if !ok || r.Revision < 1 || r.Revision > w.Revision || strings.TrimSpace(r.TriggerKey) == "" ||
			strings.TrimSpace(r.Instruction) == "" || r.At.IsZero() || r.SourceEventID != "" && events[r.SourceEventID].ID == "" ||
			r.Sequence < 0 || r.Sequence > 1000 || !validArchivedLineage(r.Lineage) ||
			(r.Sequence > 0 || len(r.Lineage) != 0) && !slices.Contains(r.Lineage, r.Key) {
			return invalid("wakeup receipt identity")
		}
		if history[v] == nil {
			history[v] = map[int]string{}
		}
		if history[v][r.Sequence] != "" {
			return invalid("duplicate wakeup sequence")
		}
		history[v][r.Sequence] = r.ID
		switch r.State {
		case "pending", "claimed", "consumed", "failed", "withdrawn":
		default:
			return invalid("wakeup receipt state")
		}
		switch r.Reason {
		case "time", "event", "condition_met", "blocked", "cancelled", "timeout":
		default:
			return invalid("wakeup receipt reason")
		}
		e := events[r.EventID]
		current := r.Revision == w.Revision
		if e.Type == "wakeup.fired" && e.ChatAgent != "" {
			// The rule may have since been repointed at another thread.
			src := events[r.SourceEventID]
			if chatChoice(src) == "" || src.Thread != e.Thread {
				return invalid("wakeup delivery origin")
			}
		}
		if current {
			if r.TaskID != w.Target.TaskID || !validArchivedReason(w, r) ||
				r.Instruction != w.Instruction || r.SourceEventID != w.SourceEventID {
				return invalid("wakeup receipt binding")
			}
			if r.EventID != "" && (e.Thread != w.Thread || e.ScriptID != w.Target.ScriptID || e.ChatAgent != w.ChatAgent || e.Execution != w.Execution) {
				return invalid("wakeup delivery target")
			}
		}
		if !validArchivedSignalHit(q, w, r, current) {
			return invalid("wakeup signal evidence")
		}
		// Replacing a rule must never make an old notification runnable.
		active := w.State == "fired" || (w.Mode == "repeat" || w.Mode == "edge") && (w.State == "armed" || w.State == "expired")
		if (!current || !active || r.State == "withdrawn" || r.State == "consumed") &&
			(e.State == "pending" || r.State == "pending" || r.State == "claimed") {
			return invalid("inactive wakeup delivery")
		}
		if r.TaskID != "" {
			t, err := get[Task](q, "task", r.TaskID)
			if err != nil || t.ID != r.TaskID || r.LeaderID != "" || r.EventID != "" &&
				(e.Type != "task.pick" || e.TaskID != t.ID || e.Thread != t.Thread || e.ScriptID != "" || !matchesArchivedReceipt(e.Payload["wakeup"], r)) {
				return invalid("wakeup task delivery")
			}
		} else if !delivered[r.ID] || e.Type != "wakeup.fired" ||
			(e.State != r.State && !(e.State == "suppressed" && (r.State == "withdrawn" || r.State == "failed"))) {
			return invalid("wakeup event reference")
		}
		if r.EventID != "" {
			switch e.State {
			case "pending", "failed", "suppressed", "consumed":
			default:
				return invalid("wakeup event state")
			}
		}
		if r.RunID != "" {
			run, err := get[Run](q, "run", r.RunID)
			if err != nil || run.ID != r.RunID || run.ProjectID != project || run.TaskID != r.TaskID ||
				(current && w.Target.Kind == "script" && (run.ScriptVersion != w.ScriptVersion || run.ScriptSHA != w.ScriptSHA)) ||
				(r.EventID != "" && (run.EventID != e.ID || run.Thread != e.Thread || run.ScriptID != e.ScriptID)) {
				return invalid("wakeup receipt run")
			}
		}
	}
	for v, ids := range history {
		// Legacy once receipts have no sequence or fires counter.
		if ids[0] != "" {
			if len(ids) != 1 {
				return invalid("mixed wakeup sequences")
			}
		} else {
			first := receipts[ids[1]]
			origin := events[first.EventID]
			for i := 1; i <= len(ids); i++ {
				if ids[i] == "" {
					return invalid("missing wakeup sequence")
				}
				// Old revisions no longer have a rule to compare against, but
				// all hits of one revision must still share a single target.
				r := receipts[ids[i]]
				e := events[r.EventID]
				if i > 1 && (r.TaskID != "" || first.TaskID != "" || r.SourceEventID != first.SourceEventID ||
					r.Instruction != first.Instruction || e.Thread != origin.Thread || e.ChatAgent != origin.ChatAgent ||
					e.Execution != origin.Execution || e.ScriptID != origin.ScriptID) {
					return invalid("inconsistent wakeup history")
				}
			}
		}
		if v.version != rules[v.key].Revision {
			continue
		}
		w := rules[v.key]
		if ids[0] != "" {
			if w.Mode != "" && w.Mode != "once" || w.Fires != 0 || w.ReceiptID != ids[0] {
				return invalid("legacy wakeup receipt")
			}
		} else if w.Fires != len(ids) || w.ReceiptID != ids[len(ids)] {
			return invalid("wakeup receipt count or latest reference")
		}
	}
	for _, w := range rules {
		if len(history[revision{w.Key, w.Revision}]) == 0 && (w.ReceiptID != "" || w.Fires != 0) {
			return invalid("missing wakeup history")
		}
	}
	return nil
}

// The event preserves the observation at enqueue time. The receipt acquires
// delivery and processing metadata later. Compare the immutable evidence.
func matchesArchivedReceipt(raw any, r WakeupReceipt) bool {
	m, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	b, err := json.Marshal(m)
	var initial WakeupReceipt
	if err != nil || decodeRecord(b, &initial) != nil || initial.EventID != "" && initial.EventID != r.EventID {
		return false
	}
	if r.TaskID == "" && (initial.State != "pending" || initial.RunID != "" || initial.ProcessedAt != nil) {
		return false
	}
	r.EventID, r.State, r.RunID, r.ProcessedAt = initial.EventID, initial.State, initial.RunID, initial.ProcessedAt
	// Preserve JSON numbers in signal payloads, including 64-bit identifiers.
	b, err = json.Marshal(r)
	var expected map[string]any
	return err == nil && decodeRecord(b, &expected) == nil && fingerprint(expected) == fingerprint(m)
}

func validArchivedTrigger(q reader, events map[string]Entry, w Wakeup) bool {
	t := w.Trigger
	if t.Match != "" && t.Match != "current" && !(t.Kind == "until" && t.Match == "next") {
		return false
	}
	if t.Event != "signal" && (t.Source != "" || t.SignalType != "") ||
		t.Event != "file.changed" && t.Event != "file.deleted" && t.Path != "" ||
		t.Kind != "at" && (t.At != nil || t.After != 0) ||
		t.Kind != "on" && (t.Event != "" || t.TaskID != "" || t.ScriptID != "") ||
		t.Kind != "until" && t.Condition != nil {
		return false
	}
	if t.Condition == nil || t.Condition.Type != "check" {
		if w.CheckVersion != 0 || w.CheckSHA != "" || w.CheckDueMS != 0 || w.CheckState != "" ||
			w.CheckFingerprint != "" || w.CheckSummary != "" || w.CheckFailures != 0 || w.CheckedAt != nil {
			return false
		}
	}
	switch t.Kind {
	case "at":
		return t.At != nil && !t.At.IsZero() && t.After == 0 || t.At == nil && t.After > 0
	case "on":
		switch t.Event {
		case "signal":
			return identifier.MatchString(t.Source) && identifier.MatchString(t.SignalType) && t.ScriptID == "" && t.TaskID == ""
		case "file.changed", "file.deleted":
			return ValidPath(t.Path) && t.ScriptID == "" && t.TaskID == ""
		case "task.done", "task.blocked", "task.cancelled":
			return t.ScriptID == "" && (t.TaskID == "" || identifier.MatchString(t.TaskID)) &&
				(t.Event == "task.done" || w.Target.Kind != "script")
		case "script.succeeded", "script.failed":
			return t.TaskID == "" && (t.ScriptID == "" || identifier.MatchString(t.ScriptID))
		}
	case "until":
		c := t.Condition
		if c == nil || c.Type != "file" && c.Path != "" || c.Type != "check" && (c.CheckID != "" || c.Interval != 0) {
			return false
		}
		switch c.Type {
		case "file":
			return ValidPath(c.Path) && (c.All == "exists" || c.All == "changed" || c.All == "deleted") &&
				len(c.IDs) == 0 && c.EventID == "" && !c.WakeOnBlocked
		case "check":
			return c.Interval >= 5 && c.Interval <= 86400 && c.All == "" && len(c.IDs) == 0 && c.EventID == "" &&
				!c.WakeOnBlocked && w.CheckFailures >= 0 &&
				(w.CheckState == "" || w.CheckState == "true" || w.CheckState == "false" || w.CheckState == "unknown") &&
				validArchivedScript(q, c.CheckID, w.CheckVersion, w.CheckSHA)
		case "tasks":
			if len(c.IDs) == 0 || c.All != "done" || c.EventID != "" || c.WakeOnBlocked && w.Target.Kind != "chat" {
				return false
			}
			seen := map[string]bool{}
			for _, id := range c.IDs {
				if seen[id] || id == w.Target.TaskID {
					return false
				}
				seen[id] = true
				if task, err := get[Task](q, "task", id); err != nil || task.ID != id {
					return false
				}
			}
			return true
		case "script_event":
			return events[c.EventID].ScriptID != "" && c.All == "terminal" && len(c.IDs) == 0 && !c.WakeOnBlocked
		}
	}
	return false
}

func validArchivedLineage(keys []string) bool {
	if len(keys) > 8 {
		return false
	}
	for _, key := range keys {
		if !identifier.MatchString(key) {
			return false
		}
	}
	return true
}

func validArchivedSubscription(w Wakeup) bool {
	const maxSeconds = math.MaxInt64 / int64(time.Second)
	if w.Fires < 0 || w.MaxFires < 0 || w.MaxFires > 1000 || w.Cooldown < 0 ||
		w.Cooldown > maxSeconds || w.ExpiresIn < 0 || w.ExpiresIn > maxSeconds ||
		w.Trigger.After > maxSeconds || !validArchivedLineage(w.Lineage) {
		return false
	}
	switch w.Mode {
	case "", "once":
		if w.MaxFires > 1 || w.Fires > 1 || w.State == "paused" || w.State == "armed" && w.ReceiptID != "" {
			return false
		}
	case "repeat", "edge":
		if w.Target.Kind == "task" || w.Trigger.Kind == "at" || w.Mode == "edge" && w.Trigger.Kind != "until" ||
			w.MaxFires == 0 || w.Fires > w.MaxFires || w.Fires == w.MaxFires && (w.State == "armed" || w.State == "paused") {
			return false
		}
	default:
		return false
	}
	switch w.State {
	case "armed", "paused", "expired", "cancelled":
		return true
	case "fired":
		return w.ReceiptID != ""
	}
	return false
}

func validArchivedScript(q reader, id string, version int64, sha string) bool {
	d, err := get[Script](q, "script_version", versionKey(Script{ID: id, Version: version}))
	return err == nil && version > 0 && d.ID == id && d.Version == version &&
		!d.Disabled && !d.AutoRepair && d.SHA != "" && d.SHA == sha
}

func validArchivedReason(w Wakeup, r WakeupReceipt) bool {
	switch r.Reason {
	case "timeout":
		return w.Trigger.Kind != "at" && w.Target.Kind != "script" && (w.OnTimeout == "" || w.OnTimeout == "wake")
	case "time":
		return w.Trigger.Kind == "at"
	case "event":
		return w.Trigger.Kind == "on"
	case "condition_met":
		return w.Trigger.Kind == "until"
	case "blocked", "cancelled":
		c := w.Trigger.Condition
		return c != nil && c.Type == "tasks" && c.WakeOnBlocked
	}
	return false
}

// A signal remains evidence even if a subsequent revision changes the filter.
func validArchivedSignalHit(q reader, w Wakeup, r WakeupReceipt, current bool) bool {
	id, hasID := r.Observed["signal_id"]
	key, hasPrefix := strings.CutPrefix(r.TriggerKey, "signal/")
	filter := current && w.Trigger.Event == "signal" && r.Reason == "event"
	if !hasID && !hasPrefix && !filter {
		return true
	}
	if !hasPrefix || key == "" || id != key || r.Sequence == 0 || r.Reason != "event" || current && !filter {
		return false
	}
	s, err := get[Signal](q, "signal", key)
	if err != nil || s.ID != key || current && (s.Source != w.Trigger.Source || s.Type != w.Trigger.SignalType) {
		return false
	}
	return fingerprint(r.Observed) == fingerprint(map[string]any{
		"signal_id": s.ID, "source": s.Source, "source_event_id": s.Key, "type": s.Type, "payload": s.Payload,
	})
}

// Walk each delivery once. The reverse pass over receipts also rejects a
// follower omitted from the event, even when all remaining entries are valid.
func validArchivedGroup(e Entry, leader WakeupReceipt, receipts map[string]WakeupReceipt, delivered map[string]bool) bool {
	if !matchesArchivedReceipt(e.Payload["wakeup"], leader) {
		return false
	}
	raw, grouped := e.Payload["wakeups"]
	if !grouped {
		delivered[leader.ID] = true
		return true
	}
	items, ok := raw.([]any)
	if !ok || len(items) < 2 || len(items) > 1000 || chatChoice(e) == "" || leader.Sequence < 1 ||
		fingerprint(items[0]) != fingerprint(e.Payload["wakeup"]) {
		return false
	}
	last := 0
	for i, item := range items {
		m, _ := item.(map[string]any)
		id, _ := m["receipt_id"].(string)
		r, ok := receipts[id]
		if !ok || delivered[id] || r.EventID != e.ID || r.TaskID != "" || r.Key != leader.Key ||
			r.Revision != leader.Revision || r.Sequence <= last || r.Instruction != leader.Instruction ||
			r.SourceEventID != leader.SourceEventID || r.State != leader.State || r.RunID != leader.RunID ||
			i == 0 && id != leader.ID || i > 0 && r.LeaderID != leader.ID || !matchesArchivedReceipt(item, r) {
			return false
		}
		delivered[id] = true
		last = r.Sequence
	}
	return true
}
