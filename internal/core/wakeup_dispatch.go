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
		if scriptOutcome(e) != "" || e.State == "suppressed" {
			reason = "condition_met"
		}
		return reason, scriptFact(tx, e), "脚本 " + e.ScriptID + " · " + e.State, nil
	}
	return "", nil, "", invalid("unknown condition")
}

func scriptOutcome(e Entry) string {
	switch e.State {
	case "consumed":
		return "script.succeeded"
	case "failed":
		return "script.failed"
	}
	return ""
}

func scriptFact(tx *sql.Tx, e Entry) map[string]any {
	facts := map[string]any{"event_id": e.ID, "script_id": e.ScriptID, "state": e.State, "run_id": e.LastRun}
	if e.Error != "" {
		facts["error"] = e.Error
	}
	if e.LastRun != "" {
		if r, err := get[Run](tx, "run", e.LastRun); err == nil {
			facts["script_version"] = r.ScriptVersion
			if r.ExitCode != nil {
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
	if reason == "" {
		if w.Baseline != "" {
			w.Baseline = ""
			return put(tx, "wakeup", w.Key, *w)
		}
		return nil
	}
	key := fingerprint(facts)
	if key == w.Baseline {
		return nil
	}
	return deliverWakeup(tx, w, reason, "condition/"+key, facts, now)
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

// A once rule has one logical firing. The rule, the receipt and the input
// to the existing scheduler always commit or roll back together.
func deliverWakeup(tx *sql.Tx, w *Wakeup, reason, key string, observed map[string]any, now time.Time) error {
	if w.State != "armed" {
		return nil
	}
	rec := WakeupReceipt{ID: ID("wr"), Key: w.Key, Revision: w.Revision, TriggerKey: key, Reason: reason,
		At: now, Instruction: w.Instruction, Observed: observed, SourceEventID: w.SourceEventID, State: "pending"}
	w.ReceiptID, w.State = rec.ID, "fired"
	if err := put(tx, "wakeup", w.Key, *w); err != nil {
		return err
	}
	if w.Target.Kind == "task" {
		t, err := get[Task](tx, "task", w.Target.TaskID)
		if err != nil {
			return err
		}
		rec.TaskID = t.ID
		if t.Status != "waiting" || t.WakeupID != w.Key {
			rec.State, rec.ProcessedAt = "withdrawn", &now
		} else {
			t.Status, t.WaitKind, t.WakeupID, t.ResumeReceiptID = "todo", "", "", rec.ID
			t.ReadyMS, t.Error = 0, ""
			if _, err = saveTask(tx, t, now); err != nil {
				return err
			}
		}
	} else {
		c, err := control(tx)
		if err != nil {
			return err
		}
		rec.EventID = ID("ev")
		e := Event{ID: rec.EventID, ProjectID: c.ID, Thread: w.Thread, Type: "wakeup.fired", Source: "scheduler", Key: "wakeup/" + rec.ID,
			ChatAgent: w.ChatAgent, Execution: w.Execution, ScriptID: w.Target.ScriptID, Payload: map[string]any{"wakeup": payload(rec)}}
		if _, err = enqueue(tx, e, now); err != nil {
			return err
		}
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
	if w.Revision != r.Revision || w.State != "fired" || w.ReceiptID != id {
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
			if reason == "" || "condition/"+fingerprint(data) != r.TriggerKey {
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
