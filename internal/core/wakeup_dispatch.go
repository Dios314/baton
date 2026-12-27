package core

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// A condition reads current facts. Raw event rules instead take their input
// from a transition in the transaction that produced it (see wakeup_index.go).
func observeWakeup(tx *sql.Tx, w Wakeup) (string, map[string]any, string, error) {
	c := w.Trigger.Condition
	if w.Trigger.Kind != "until" || c == nil {
		return "", nil, "等待指定时间或新事件", nil
	}
	switch c.Type {
	case "file":
		return observeFile(tx, w)
	case "check":
		reason := ""
		if w.CheckState == "true" {
			reason = "condition_met"
		}
		state := w.CheckState
		if state == "" {
			state = "pending"
		}
		return reason, map[string]any{"check_id": c.CheckID, "script_version": w.CheckVersion, "state": state, "fingerprint": w.CheckFingerprint, "summary": w.CheckSummary}, "检查 " + c.CheckID + " · " + state + " · " + w.CheckSummary, nil
	case "tasks":
		if len(c.IDs) == 0 {
			return "", nil, "", invalid("empty wakeup condition")
		}
		states := make([]map[string]any, 0, len(c.IDs))
		reason := "condition_met"
		detail := "全部任务已完成"
		for _, id := range c.IDs {
			t, err := get[Task](tx, "task", id)
			if err != nil {
				return "", nil, "", err
			}
			states = append(states, map[string]any{"task_id": id, "version": t.Version, "status": t.Status})
			if t.Status == "done" {
				continue
			}
			if reason == "condition_met" {
				reason = ""
				detail = fmt.Sprintf("等待 %s · %s", id, t.Status)
			}
			if c.WakeOnBlocked && reason == "" && (t.Status == "blocked" || t.Status == "cancelled") {
				reason = t.Status
				detail = fmt.Sprintf("%s · %s", id, t.Status)
			}
		}
		return reason, map[string]any{"tasks": states}, detail, nil
	case "script_event":
		e, err := get[Entry](tx, "event", c.EventID)
		if err != nil {
			return "", nil, "", err
		}
		if e.ScriptID == "" {
			return "", nil, "", invalid("not a script event")
		}
		reason := ""
		if e.State == "consumed" || e.State == "failed" || e.State == "suppressed" {
			reason = "condition_met"
		}
		return reason, scriptFact(tx, e), "脚本 " + e.ScriptID + " · " + e.State, nil
	}
	return "", nil, "", invalid("unknown condition")
}

// Consuming an event alone does not establish a successful Bash exit.
func scriptOutcome(q reader, e Entry) string {
	switch e.State {
	case "consumed":
		run, err := get[Run](q, "run", e.LastRun)
		if err == nil && successfulScriptRun(e, run) {
			return "script.succeeded"
		}
		return "script.failed"
	case "failed":
		return "script.failed"
	}
	return ""
}

func scriptFact(tx reader, e Entry) map[string]any {
	facts := map[string]any{"event_id": e.ID, "script_id": e.ScriptID, "state": e.State, "run_id": e.LastRun}
	if e.Error != "" {
		facts["error"] = e.Error
	}
	if e.LastRun != "" {
		if r, err := get[Run](tx, "run", e.LastRun); err == nil && r.ID == e.LastRun && r.EventID == e.ID && r.ScriptID == e.ScriptID {
			facts["script_version"] = r.ScriptVersion
			// An interrupted run may receive late accounting information.
			// Its execution outcome remains unknown.
			if r.ExitCode != nil && r.State != "interrupted" {
				facts["exit_code"] = *r.ExitCode
			}
		}
	}
	return facts
}

// evaluateWakeup is shared by registration, a manual check, dependency changes
// and the daemon clock. At the deadline an unmatched rule can no longer win.
func evaluateWakeup(tx *sql.Tx, w *Wakeup, now time.Time) error {
	if w.State != "armed" {
		return nil
	}
	if w.Trigger.Kind == "at" {
		if w.DueMS > now.UnixMilli() {
			return nil
		}
		return deliverWakeup(tx, w, "time", fmt.Sprintf("time/%d", w.DueMS), map[string]any{"due_ms": w.DueMS}, now)
	}
	if w.Deadline != nil && !now.Before(*w.Deadline) {
		if w.OnTimeout == "wake" {
			if err := withdrawVerifier(tx, *w, "等待已超时"); err != nil {
				return err
			}
			return deliverWakeup(tx, w, "timeout", "timeout", map[string]any{"deadline": w.Deadline}, now)
		}
		w.State = "expired"
		if err := blockWaitingTask(tx, *w, "等待已超时", now); err != nil {
			return err
		}
		return put(tx, "wakeup", w.Key, *w)
	}
	if w.Trigger.Kind != "until" {
		return nil
	}
	reason, facts, _, err := observeWakeup(tx, *w)
	if err != nil {
		return err
	}
	return matchCondition(tx, w, reason, facts, now)
}

func dueWakeups(tx *sql.Tx, now time.Time, all bool) error {
	tail := "AND data->>'state'='armed'"
	var args []any
	if !all {
		tail += " AND data->>'due_ms'<=? ORDER BY data->>'due_ms',seq LIMIT 64"
		args = append(args, now.UnixMilli())
	}
	rules, err := list[Wakeup](tx, "wakeup", tail, args...)
	if err != nil {
		return err
	}
	for i := range rules {
		if err = evaluateWakeup(tx, &rules[i], now); err != nil {
			return err
		}
	}
	return nil
}

// Commit the matching evidence, rule state and durable delivery together.
func deliverWakeup(tx *sql.Tx, w *Wakeup, reason, key string, observed map[string]any, now time.Time) error {
	if w.State != "armed" {
		return nil
	}
	rec := WakeupReceipt{ID: ID("wr"), Key: w.Key, Revision: w.Revision, TriggerKey: key, Reason: reason,
		At: now, Instruction: w.Instruction, Observed: observed, SourceEventID: w.SourceEventID, State: "pending"}
	chain, err := causalChain(tx, *w, observed)
	if err != nil {
		return err
	}
	if len(chain) == 0 {
		w.LastError = "已阻止循环唤醒或超过 8 层来源链"
		if !recurring(*w) {
			w.State = "cancelled"
			if err := blockWaitingTask(tx, *w, w.LastError, now); err != nil {
				return err
			}
		}
		return put(tx, "wakeup", w.Key, *w)
	}
	rec.Lineage, rec.Sequence, rec.TriggerKey = chain, w.Fires+1, checkTriggerKey(*w, key)
	if recurring(*w) {
		var found bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM records WHERE kind='wakeup_receipt' AND data->>'key'=? AND data->>'revision'=? AND data->>'trigger_key'=?)", w.Key, w.Revision, rec.TriggerKey).Scan(&found); err != nil || found {
			return err
		}
	}
	merged, err := mergeChat(tx, *w, &rec)
	if err != nil {
		return err
	}
	markTriggered(w, rec)
	if w.Target.Kind == "task" {
		t, err := get[Task](tx, "task", w.Target.TaskID)
		if err != nil {
			return err
		}
		rec.TaskID = t.ID
		if t.Status != "waiting" || t.WakeupID != w.Key {
			rec.State, rec.ProcessedAt = "withdrawn", &now
		} else if t.VerificationPending() {
			if err = finishTaskVerification(tx, &t, *w, &rec, now); err != nil {
				return err
			}
		} else {
			t.Status, t.WaitKind, t.WakeupID, t.ResumeReceiptID = "todo", "", "", rec.ID
			t.ReadyMS, t.Error = 0, ""
			if _, err = saveTask(tx, t, now); err != nil {
				return err
			}
		}
	} else if !merged {
		c, err := control(tx)
		if err != nil {
			return err
		}
		rec.EventID = ID("ev")
		e := Event{ID: rec.EventID, ProjectID: c.ID, Thread: w.Thread, Type: "wakeup.fired", Source: "scheduler", Key: "wakeup/" + rec.ID,
			ChatAgent: w.ChatAgent, Execution: w.Execution, ScriptID: w.Target.ScriptID, Payload: map[string]any{"wakeup": payload(rec)}}
		entry, err := enqueue(tx, e, now)
		if err != nil {
			return err
		}
		if ready := nextDelivery(w, now); ready > now.UnixMilli() {
			entry.Ready = ready
			if err := put(tx, "event", entry.ID, entry); err != nil {
				return err
			}
		}
	}
	if err := put(tx, "wakeup", w.Key, *w); err != nil {
		return err
	}
	return put(tx, "wakeup_receipt", rec.ID, rec)
}

func blockWaitingTask(tx *sql.Tx, w Wakeup, reason string, now time.Time) error {
	if w.Target.Kind != "task" {
		return nil
	}
	t, err := get[Task](tx, "task", w.Target.TaskID)
	if err != nil {
		return err
	}
	if t.Status == "waiting" && t.WakeupID == w.Key || t.Status == "todo" && w.ReceiptID != "" && t.ResumeReceiptID == w.ReceiptID {
		t.Status, t.WaitKind, t.WakeupID, t.ResumeReceiptID, t.Error = "blocked", "", "", "", reason
		if _, err = saveTask(tx, t, now); err != nil {
			return err
		}
		if err = queueMessage(tx, Message{ID: "blocked-" + w.Key, Thread: t.Thread, Kind: "message", Text: "任务 " + t.ID + " 已阻塞 · " + reason, At: now}); err != nil {
			return err
		}
	}
	return withdrawVerifier(tx, w, reason)
}

func withdrawVerifier(tx *sql.Tx, w Wakeup, reason string) error {
	// Withdraw only a queued verifier created by this wait action. Merely
	// observing an existing event does not give a wait ownership of that event.
	if c := w.Trigger.Condition; w.Target.Kind == "task" && c != nil && c.Type == "script_event" {
		e, err := get[Entry](tx, "event", c.EventID)
		if err != nil {
			return err
		}
		if e.State == "pending" && e.Payload["wait_script_sha256"] != nil && e.Source == "runtime" && e.Key == "task.wait/"+w.SourceRunID {
			e.State, e.Error = "suppressed", reason
			return put(tx, "event", e.ID, e)
		}
	}
	return nil
}

func withdrawWakeup(tx *sql.Tx, w Wakeup, now time.Time) error {
	if recurring(w) {
		return withdrawSubscription(tx, w)
	}
	if w.ReceiptID != "" {
		r, err := get[WakeupReceipt](tx, "wakeup_receipt", w.ReceiptID)
		if err != nil {
			return err
		}
		if r.State != "pending" || r.RunID != "" {
			return ErrConflict
		}
		if r.EventID != "" {
			e, err := get[Entry](tx, "event", r.EventID)
			if err != nil {
				return err
			}
			if e.State != "pending" || e.LastRun != "" {
				return ErrConflict
			}
			e.State, e.Error = "suppressed", "唤醒已撤回"
			if err = put(tx, "event", e.ID, e); err != nil {
				return err
			}
		}
		r.State, r.ProcessedAt = "withdrawn", &now
		if err = put(tx, "wakeup_receipt", r.ID, r); err != nil {
			return err
		}
	}
	return blockWaitingTask(tx, w, "唤醒已取消", now)
}

// Only the scheduler may create a wakeup delivery. Check before launch so
// changes made while queued cannot silently switch the script under a rule.
func wakeupDeliveryValid(tx *sql.Tx, e Entry) (bool, error) {
	if isVerificationEvent(e) {
		id, _ := e.Payload["verify_task_id"].(string)
		t, err := get[Task](tx, "task", id)
		if err != nil || !t.VerificationPending() || t.VerifyEventID != e.ID {
			return false, nil
		}
		w, err := taskWakeup(tx, t)
		return err == nil && verificationMatches(tx, t, w, e), nil
	}
	if e.Type != "wakeup.fired" {
		return true, nil
	}
	if e.Source != "scheduler" {
		return false, nil
	}
	id := receiptIn(e)
	r, err := get[WakeupReceipt](tx, "wakeup_receipt", id)
	if errors.Is(err, ErrMissing) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if r.EventID != e.ID || r.State == "withdrawn" {
		return false, nil
	}
	w, err := get[Wakeup](tx, "wakeup", r.Key)
	if err != nil {
		return false, err
	}
	if e.State == "claimed" && r.State == "claimed" && r.RunID == e.LastRun {
		return true, nil
	}
	if !validReceiptRevision(w, r) || r.LeaderID != "" {
		return false, nil
	}
	if e.ScriptID != "" && e.State == "pending" {
		d, err := activeScript(tx, e.ScriptID)
		if err != nil || d.SHA == "" || w.ScriptVersion != d.Version || w.ScriptSHA != d.SHA || d.AutoRepair {
			return false, nil
		}
		if w.Trigger.Kind == "until" {
			reason, data, _, err := observeWakeup(tx, w)
			if err != nil {
				return false, err
			}
			if reason == "" || conditionKey(w, data) != observedKey(w, r.Observed) {
				return false, nil
			}
		}
	}
	return true, nil
}
func receiptIn(e Entry) string {
	if e.Type != "wakeup.fired" && (e.Type != "task.pick" || e.TaskID == "") {
		return ""
	}
	v, _ := e.Payload["wakeup"].(map[string]any)
	id, _ := v["receipt_id"].(string)
	return id
}

func withdrawPendingResume(tx *sql.Tx, t Task, now time.Time) error {
	if t.ResumeReceiptID == "" {
		return nil
	}
	r, err := taskResumeReceipt(tx, t)
	if err != nil {
		return err
	}
	if r.State != "pending" {
		return nil
	}
	r.State, r.ProcessedAt = "withdrawn", &now
	return put(tx, "wakeup_receipt", r.ID, r)
}
