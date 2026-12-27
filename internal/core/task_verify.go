package core

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const taskVerifyLimit = 3

func (t *Task) resetVerification() {
	t.VerifyAttempts, t.VerifyEventID, t.VerifyReceiptID = 0, "", ""
}

// VerificationPending distinguishes automatic acceptance from a task
// explicitly waiting on a wakeup, even after an earlier rejected attempt.
func (t Task) VerificationPending() bool {
	return t.Verify != "" && t.Status == "waiting" && t.WaitKind == "wakeup" &&
		t.VerifyEventID != "" && t.VerifyReceiptID == ""
}

// Rebind only on an explicit edit. In particular a repeated add, a title
// edit or reopening the task must never silently authorize a new release.
func bindTaskVerify(tx *sql.Tx, t *Task, id string) error {
	var d Script
	if id != "" {
		if !identifier.MatchString(id) {
			return invalid("invalid verify script id")
		}
		var err error
		d, err = activeScript(tx, id)
		if err != nil && !errors.Is(err, ErrMissing) && !errors.Is(err, ErrConflict) {
			return err
		}
		if err != nil || d.SHA == "" || d.AutoRepair || checkScriptDocument(tx, d) != nil ||
			!validArchivedScript(tx, id, d.Version, d.SHA) {
			return invalid("验收脚本 %q 必须已发布、启用、内容一致并关闭自动修复", id)
		}
	}
	if id != t.Verify || d.Version != t.VerifyVersion || d.SHA != t.VerifySHA {
		t.resetVerification()
		t.Verify, t.VerifyVersion, t.VerifySHA = id, d.Version, d.SHA
	}
	return nil
}

func verificationAvailable(tx *sql.Tx, t Task) bool {
	d, err := activeScript(tx, t.Verify)
	return err == nil && !d.AutoRepair && d.SHA != "" && d.SHA == t.VerifySHA &&
		d.Version == t.VerifyVersion && checkScriptDocument(tx, d) == nil &&
		validArchivedScript(tx, t.Verify, d.Version, d.SHA)
}

func markTaskDone(tx *sql.Tx, t *Task, now time.Time) error {
	t.Status, t.Error = "done", ""
	return queueMessage(tx, Message{ID: "done-" + t.LastEvent, Thread: t.Thread, EventID: t.LastEvent,
		Kind: "message", Text: "任务 " + t.ID + " 已完成 · " + t.Title, At: now})
}

func blockVerification(tx *sql.Tx, t *Task, reason string, now time.Time) error {
	t.Status, t.Error = "blocked", reason
	return queueMessage(tx, Message{ID: "blocked-" + t.LastEvent, Thread: t.Thread, EventID: t.LastEvent,
		Kind: "message", Text: "任务 " + t.ID + " 已阻塞 · " + reason, At: now})
}

func unavailableVerifier(t Task) string {
	return fmt.Sprintf("验收脚本 %s v%d 已变更或不可用，请核对脚本、更新验收配置后重新打开任务", t.Verify, t.VerifyVersion)
}

func startTaskVerification(tx *sql.Tx, t *Task, r Run, now time.Time) error {
	if !verificationAvailable(tx, *t) {
		return blockVerification(tx, t, unavailableVerifier(*t), now)
	}
	if t.VerifyAttempts >= taskVerifyLimit {
		return blockVerification(tx, t, "验收已达三次，请核实后重新打开任务", now)
	}
	return startTaskWait(tx, t, r, TaskWait{RunID: r.ID, RunScript: t.Verify,
		Instruction: "验收未通过，请核对脚本事件和运行回执，修复后重新提交任务。"}, now, true)
}

func isVerificationEvent(e Entry) bool {
	_, ok := e.Payload["verify_task_id"]
	return ok && e.Source == "runtime" && e.Type == "script.run"
}

func matchesScriptRun(e Entry, r Run) bool {
	return r.ID != "" && r.ID == e.LastRun && r.EventID == e.ID && r.ProjectID == e.ProjectID &&
		r.Thread == e.Thread && r.ScriptID == e.ScriptID && r.ScriptID != "" && r.Agent == "bash" &&
		r.Phase == ExecuteScript && r.ScriptVersion > 0 && r.ScriptSHA != "" && r.End != nil
}

func successfulScriptRun(e Entry, r Run) bool {
	if e.Source == "runtime" && e.Type == "script.run" && strings.HasPrefix(e.Key, "task.wait/") &&
		(e.Payload["wait_script_sha256"] != r.ScriptSHA || fingerprint(e.Payload["wait_script_version"]) != fingerprint(r.ScriptVersion)) {
		return false
	}
	return e.State == "consumed" && e.Error == "" && matchesScriptRun(e, r) &&
		r.State == "completed" && r.Error == "" && r.ExitCode != nil && *r.ExitCode == 0
}

// The developer's immutable submission is the authority for the rule, the
// result and the invocation. Watching the same script with task.wait cannot
// complete a task, nor can a receipt from a previous submission.
func verificationMatches(q reader, t Task, w Wakeup, e Entry) bool {
	c := w.Trigger.Condition
	if !t.VerificationPending() || w.Key != t.WakeupID || w.Key != "wait-"+fingerprint(w.SourceRunID)[:32] ||
		w.Target.Kind != "task" || w.Target.TaskID != t.ID || w.Thread != t.Thread || w.SourceEventID != t.LastEvent ||
		w.Mode != "once" || w.Revision != 1 || w.OnTimeout != "block" || w.Trigger.Kind != "until" ||
		w.Trigger.Match != "current" || c == nil || c.Type != "script_event" || c.All != "terminal" || c.EventID != e.ID ||
		e.ID != t.VerifyEventID || e.Key != "task.wait/"+w.SourceRunID || !isVerificationEvent(e) ||
		e.ScriptID != t.Verify || e.Thread != t.Thread || e.Repaired || e.RepairRun != "" || e.ScriptQuestion != "" ||
		e.TaskID != "" || e.WorkID != "" || e.DraftRun != "" || e.ChatAgent != "" || e.Execution != (Execution{}) ||
		fingerprint(e.Payload) != fingerprint(map[string]any{"verify_task_id": t.ID, "verify_attempt": t.VerifyAttempts,
			"wait_script_version": t.VerifyVersion, "wait_script_sha256": t.VerifySHA}) {
		return false
	}
	src, err := get[Run](q, "run", w.SourceRunID)
	return err == nil && src.ID == w.SourceRunID && src.ProjectID == e.ProjectID && src.TaskID == t.ID &&
		src.EventID == t.LastEvent && src.Thread == t.Thread && src.State == "completed" && src.TaskReceipt != nil &&
		src.ActionHash != "" && src.Outcome == "silent" && src.End != nil &&
		fingerprint(*src.TaskReceipt) == fingerprint(t)
}

func finishTaskVerification(tx *sql.Tx, t *Task, w Wakeup, rec *WakeupReceipt, now time.Time) error {
	e, err := get[Entry](tx, "event", t.VerifyEventID)
	if err != nil {
		return err
	}
	matched := verificationMatches(tx, *t, w, e) && rec.Reason == "condition_met" &&
		fingerprint(rec.Observed) == fingerprint(scriptFact(tx, e))
	t.clearWait()
	t.VerifyReceiptID = rec.ID
	// The runtime consumes the receipt unless a developer needs to see it.
	rec.State, rec.ProcessedAt = "consumed", &now
	if !verificationAvailable(tx, *t) {
		err = blockVerification(tx, t, unavailableVerifier(*t), now)
	} else {
		run, runErr := get[Run](tx, "run", e.LastRun)
		if runErr != nil && !errors.Is(runErr, ErrMissing) {
			return runErr
		}
		switch {
		case !matched || !matchesScriptRun(e, run) || run.ScriptVersion != t.VerifyVersion || run.ScriptSHA != t.VerifySHA ||
			run.State == "interrupted" || run.ExitCode == nil || *run.ExitCode < 0 || e.State == "suppressed":
			err = blockVerification(tx, t, "验收未取得匹配的 Bash 退出回执，请核实事件 "+e.ID+" · "+e.Error, now)
		case successfulScriptRun(e, run):
			err = markTaskDone(tx, t, now)
		default:
			reason := fmt.Sprintf("第 %d 次验收失败 · %s · 退出码 %d · %s", t.VerifyAttempts, e.ID, *run.ExitCode, e.Error)
			if t.VerifyAttempts >= taskVerifyLimit {
				err = blockVerification(tx, t, reason, now)
			} else {
				t.Status, t.Error, t.ResumeReceiptID = "todo", reason, rec.ID
				rec.State, rec.ProcessedAt = "pending", nil
			}
		}
	}
	if err != nil {
		return err
	}
	_, err = saveTask(tx, *t, now)
	return err
}

// Validate historical bindings against immutable releases. A later publication
// is allowed in a snapshot, but cannot be substituted for a queued verifier.
func validateTaskVerification(q reader, t Task) error {
	bad := invalid("invalid verification for task %q", t.ID)
	if t.Verify == "" {
		if t.VerifyVersion != 0 || t.VerifySHA != "" || t.VerifyAttempts != 0 || t.VerifyEventID != "" || t.VerifyReceiptID != "" {
			return bad
		}
		return nil
	}
	if !validArchivedScript(q, t.Verify, t.VerifyVersion, t.VerifySHA) ||
		t.VerifyAttempts < 0 || t.VerifyAttempts > taskVerifyLimit || t.VerifyAttempts > t.Attempts {
		return bad
	}
	if t.VerifyAttempts == 0 {
		if t.VerifyEventID != "" || t.VerifyReceiptID != "" || t.Status == "done" {
			return bad
		}
		return nil
	}
	e, err := get[Entry](q, "event", t.VerifyEventID)
	if err != nil || !identifier.MatchString(t.VerifyEventID) || e.ID != t.VerifyEventID || !isVerificationEvent(e) {
		return bad
	}
	sourceID, ok := strings.CutPrefix(e.Key, "task.wait/")
	if !ok {
		return bad
	}
	source, err := get[Run](q, "run", sourceID)
	if err != nil || source.TaskReceipt == nil {
		return bad
	}
	submitted := *source.TaskReceipt
	w, err := get[Wakeup](q, "wakeup", submitted.WakeupID)
	if err != nil || !verificationMatches(q, submitted, w, e) || submitted.ID != t.ID ||
		submitted.Verify != t.Verify || submitted.VerifyVersion != t.VerifyVersion || submitted.VerifySHA != t.VerifySHA ||
		submitted.VerifyAttempts != t.VerifyAttempts || submitted.Version > t.Version || w.ReceiptID != t.VerifyReceiptID {
		return bad
	}
	if t.VerificationPending() {
		if w.State != "armed" || e.State != "pending" || fingerprint(submitted) != fingerprint(t) {
			return bad
		}
		return nil
	}
	if t.VerifyReceiptID == "" {
		if (w.State != "cancelled" && w.State != "expired") || (t.Status != "blocked" && t.Status != "cancelled") {
			return bad
		}
		return nil
	}
	rec, err := get[WakeupReceipt](q, "wakeup_receipt", t.VerifyReceiptID)
	if err != nil || rec.ID != t.VerifyReceiptID || rec.Key != w.Key || rec.TaskID != t.ID ||
		rec.Revision != w.Revision || rec.Reason != "condition_met" || rec.SourceEventID != w.SourceEventID ||
		fingerprint(rec.Observed) != fingerprint(scriptFact(q, e)) || rec.TriggerKey != "condition/"+conditionKey(w, rec.Observed) {
		return bad
	}
	run, err := get[Run](q, "run", e.LastRun)
	if e.LastRun != "" && (err != nil || !matchesScriptRun(e, run) || run.ScriptVersion != t.VerifyVersion || run.ScriptSHA != t.VerifySHA) {
		return bad
	}
	if t.Status == "done" {
		if !successfulScriptRun(e, run) || w.State != "fired" || rec.State != "consumed" || rec.ProcessedAt == nil ||
			rec.EventID != "" || rec.RunID != "" || t.LastEvent != submitted.LastEvent || t.Result != submitted.Result ||
			t.Version != submitted.Version+1 || fingerprint(t.TaskSpec) != fingerprint(submitted.TaskSpec) {
			return bad
		}
	} else if successfulScriptRun(e, run) || t.VerifyAttempts >= taskVerifyLimit && t.Status != "blocked" && t.Status != "cancelled" {
		return bad
	}
	return nil
}

// A removed task reference must not convert an old verification into a new
// executable event. Check all invocations including those preceding a reopen.
func validateVerificationEvent(q reader, e Entry, rules map[string]Wakeup) error {
	bad := invalid("invalid verification event %q", e.ID)
	sourceID, ok := strings.CutPrefix(e.Key, "task.wait/")
	if !ok || !identifier.MatchString(sourceID) {
		return bad
	}
	w, ok := rules["wait-"+fingerprint(sourceID)[:32]]
	if !ok {
		return bad
	}
	r, err := get[Run](q, "run", sourceID)
	if err != nil || r.TaskReceipt == nil || !verificationMatches(q, *r.TaskReceipt, w, e) {
		return bad
	}
	submitted := *r.TaskReceipt
	src, err := get[Entry](q, "event", r.EventID)
	if err != nil || src.Type != "task.pick" || src.TaskID != submitted.ID || src.State != "consumed" ||
		src.LastRun != r.ID || src.Thread != r.Thread || !validArchivedScript(q, submitted.Verify, submitted.VerifyVersion, submitted.VerifySHA) {
		return bad
	}
	switch w.State {
	case "armed":
		t, err := get[Task](q, "task", submitted.ID)
		if err != nil || fingerprint(t) != fingerprint(submitted) || e.State != "pending" {
			return bad
		}
	case "fired":
		if e.State != "consumed" && e.State != "failed" && e.State != "suppressed" {
			return bad
		}
		t, err := get[Task](q, "task", submitted.ID)
		if err != nil || t.Status == "done" && t.LastEvent == submitted.LastEvent && t.Version == submitted.Version+1 && t.VerifyEventID != e.ID {
			return bad
		}
	case "cancelled", "expired":
		if e.State != "suppressed" && e.State != "failed" {
			return bad
		}
	default:
		return bad
	}
	if e.LastRun == "" {
		if e.State == "consumed" || e.Attempts != 0 {
			return bad
		}
		return nil
	}
	run, err := get[Run](q, "run", e.LastRun)
	if err != nil || !matchesScriptRun(e, run) || run.ScriptVersion != submitted.VerifyVersion ||
		run.ScriptSHA != submitted.VerifySHA || e.Attempts < 1 ||
		e.State == "pending" && (run.State != "interrupted" || run.External) ||
		e.State == "consumed" && run.State != "completed" ||
		e.State == "failed" && run.State != "failed" && run.State != "interrupted" {
		return bad
	}
	return nil
}
