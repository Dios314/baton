package core

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"alwayson/internal/logbook"
)

// Even a syntactically valid identifier can look like a credential. Never
// truncate or escape a rejected value into something that looks like an ID.
var factSensitive = regexp.MustCompile(`(?i)bearer|session[-_]?id|(^|[._-])(sk[-_]|gh[pousr]_|github_pat_|glpat-|xox[baprs]-|akia|asia[A-Z0-9]{16}|aiza|eyJ[A-Za-z0-9_-]+\.)`)

var factRunID = regexp.MustCompile(`^run-[0-9a-f]{24}$`)

func factID(s string) string {
	if !identifier.MatchString(s) || strings.Contains(s, "..") || confidential.MatchString(s) || factSensitive.MatchString(s) {
		return ""
	}
	return s
}

func factEnum(s string, allowed ...string) string {
	if slices.Contains(allowed, s) {
		return s
	}
	return ""
}

// put writes concrete records. Also accept pointers from record decoders,
// without serializing the record or inspecting unrecognized fields.
func factRecord[T any](v any) T {
	if p, ok := v.(*T); ok && p != nil {
		return *p
	}
	x, _ := v.(T)
	return x
}

func factExecution(e *logbook.Entry, agent string, x Execution) {
	e.Agent = factEnum(cmp.Or(agent, x.Provider), "codex", "claude", "codebuddy", "qodercli", "agy", "bash", "demo")
	if ValidModelID(x.Model) {
		e.Model = factID(x.Model)
	}
	if EffortToken(x.Effort) {
		e.Effort = factID(x.Effort)
	}
}

func factDuration(start time.Time, end *time.Time) int64 {
	if start.IsZero() || end == nil || end.Before(start) {
		return 0
	}
	return end.Sub(start).Milliseconds()
}

func factState(kind string, v any) string { return logFact(kind, "", v).State }

// logFact projects a single record. The writer owns time, sequence and action
// transitions. Project identity comes from the database serving the query.
func logFact(kind, id string, v any) logbook.Entry {
	e := logbook.Entry{Kind: kind, Level: "info", Action: "save"}
	switch kind {
	case "meta":
		c := factRecord[Control](v)
		e.ObjectID, e.RunID, e.Revision = "project", factID(c.Owner), c.Revision
		e.State = factEnum(c.Status, "active", "paused", "frozen")
		factExecution(&e, c.Agent, Execution{})
	case "runtime":
		// RuntimeConfig has no safe per-change fields.
		e.ObjectID = "config"
	case "event":
		x := factRecord[Entry](v)
		e.EventID = factID(cmp.Or(id, x.ID))
		e.ObjectID, e.ThreadID = e.EventID, factID(x.Thread)
		e.RunID = factID(cmp.Or(x.LastRun, x.RepairRun, x.DraftRun))
		e.TaskID, e.WorkID = factID(x.TaskID), factID(x.WorkID)
		e.ScriptID, e.QuestionID = factID(x.ScriptID), factID(x.ScriptQuestion)
		e.Attempt, e.DueMS = x.Attempts, x.Ready
		e.State = factEnum(x.State, "pending", "claimed", "consumed", "suppressed", "failed", "waiting_human")
		factExecution(&e, x.ChatAgent, x.Execution)
		factEventLinks(&e, x.Event)
		switch {
		case e.State == "pending" && x.RepairRun != "":
			e.Level, e.Reason = "warn", "script_repair"
		case e.State == "pending" && x.Attempts > 0 && x.Error != "":
			e.Level, e.Reason = "warn", "retry"
		case e.State == "pending" && x.Ready > 0:
			e.Reason = "deferred"
		}
	case "run":
		factRun(&e, id, factRecord[Run](v))
	case "task":
		t := factRecord[Task](v)
		e.TaskID = factID(cmp.Or(id, t.ID))
		e.ObjectID, e.ThreadID = e.TaskID, factID(t.Thread)
		e.RunID, e.EventID = factID(cmp.Or(t.RunID, t.DraftRun)), factID(t.LastEvent)
		e.State = factEnum(t.Status, "todo", "running", "waiting", "done", "blocked", "cancelled")
		e.Attempt, e.Revision, e.DueMS = t.Attempts, int64(t.Version), t.ReadyMS
		factTaskResult(&e, t)
		// Link the verifier while processing its result. The originating
		// developer run keeps the pick event in its own log entry.
		if strings.HasPrefix(e.Reason, "verify_") && t.VerifyEventID != "" {
			e.EventID = factID(t.VerifyEventID)
		}
	case "wakeup":
		w := factRecord[Wakeup](v)
		e.WakeupID = factID(cmp.Or(id, w.Key))
		e.ObjectID, e.ThreadID = e.WakeupID, factID(w.Thread)
		e.EventID, e.RunID, e.ReceiptID = factID(w.SourceEventID), factID(w.SourceRunID), factID(w.ReceiptID)
		e.TaskID = factID(cmp.Or(w.Target.TaskID, w.Trigger.TaskID))
		e.ScriptID = factID(cmp.Or(w.Target.ScriptID, w.Trigger.ScriptID))
		e.State = factEnum(w.State, "armed", "paused", "expired", "cancelled", "fired")
		e.Attempt, e.Revision, e.DueMS = w.Fires, w.Revision, w.DueMS
		e.EventType = factEnum(w.Trigger.Event, "signal", "file.changed", "file.deleted", "task.done", "task.blocked", "task.cancelled", "script.succeeded", "script.failed")
		factExecution(&e, w.ChatAgent, w.Execution)
		if c := w.Trigger.Condition; c != nil {
			switch c.Type {
			case "script_event":
				e.EventID = cmp.Or(e.EventID, factID(c.EventID))
			case "tasks":
				if len(c.IDs) == 1 {
					e.TaskID = cmp.Or(e.TaskID, factID(c.IDs[0]))
				}
			case "check":
				e.ScriptID = cmp.Or(e.ScriptID, factID(c.CheckID))
				e.Outcome = factEnum(w.CheckState, "true", "false", "unknown")
				if e.State == "armed" && w.CheckFailures > 0 {
					e.Level, e.Reason = "warn", "check_retry"
					e.Attempt = w.CheckFailures
					if w.CheckDueMS > 0 {
						e.DueMS = w.CheckDueMS
					}
				}
			}
		}
		if w.LastError != "" && e.Reason == "" && (e.State == "armed" || e.State == "cancelled") {
			e.Level, e.Reason = "warn", "wakeup_error"
		}
	case "wakeup_receipt":
		r := factRecord[WakeupReceipt](v)
		e.ReceiptID = factID(cmp.Or(id, r.ID))
		e.ObjectID, e.WakeupID, e.TaskID = e.ReceiptID, factID(r.Key), factID(r.TaskID)
		e.EventID, e.RunID = factID(cmp.Or(r.EventID, r.SourceEventID)), factID(r.RunID)
		e.State = factEnum(r.State, "pending", "claimed", "consumed", "failed", "withdrawn")
		e.Reason = factEnum(r.Reason, "time", "event", "condition_met", "blocked", "cancelled", "timeout")
		e.Attempt, e.Revision, e.DurationMS = r.Sequence, r.Revision, factDuration(r.At, r.ProcessedAt)
		if e.Reason == "timeout" || e.Reason == "blocked" || e.Reason == "cancelled" {
			e.Level = "warn"
		}
	case "question":
		q := factRecord[Question](v)
		e.QuestionID = factID(cmp.Or(id, q.ID))
		e.ObjectID, e.ThreadID, e.Revision = e.QuestionID, factID(q.Thread), int64(q.Rev)
		e.TaskID, e.WorkID, e.EventID = factID(q.TaskID), factID(q.WorkID), factID(q.ScriptEvent)
		e.State = factEnum(q.State, "open", "answered", "dismissed", "expired", "superseded")
		factExecution(&e, q.ChatAgent, q.Execution)
		if q.Request.Expires != nil {
			e.DueMS = q.Request.Expires.UnixMilli()
		}
		if q.Reply != nil {
			e.ReceiptID = factID(q.Reply.ID)
		}
		if e.State == "open" && q.Reminded {
			e.Reason = "reminder"
		}
	case "message":
		m := factRecord[Message](v)
		e.ObjectID, e.ThreadID = factID(id), factID(m.Thread)
		for _, prefix := range []string{"msg-", "done-", "blocked-", "work-"} {
			if tail, ok := strings.CutPrefix(id, prefix); ok && factID(tail) != "" {
				e.ObjectID = id
				break
			}
		}
		e.EventID, e.QuestionID = factID(m.EventID), factID(m.QuestionID)
		e.State = factEnum(m.State, "pending", "sending", "delivered", "unknown", "failed", "suppressed")
		e.Attempt, e.DueMS = m.Attempts, m.Ready
		factExecution(&e, m.Agent, Execution{})
		if e.State == "pending" && m.Attempts > 0 {
			e.Level, e.Reason = "warn", "retry"
		}
	case "operation":
		op := factRecord[Operation](v)
		e.ObjectID, e.ThreadID, e.RunID = factID(id), factID(op.Thread), factID(op.RunID)
		e.State = factEnum(op.State, "started", "unknown", "succeeded")
	case "timer":
		t := factRecord[Timer](v)
		e.TimerID = factID(cmp.Or(id, t.ID))
		e.ObjectID, e.ThreadID, e.ScriptID = e.TimerID, factID(t.Thread), factID(t.ScriptID)
		e.State = factEnum(t.State, "armed", "fired", "cancelled")
		e.Revision, e.DueMS = t.Version, t.DueMS
	case "work":
		w := factRecord[Work](v)
		e.WorkID = factID(cmp.Or(id, w.ID))
		e.ObjectID, e.ThreadID, e.Revision = e.WorkID, factID(w.Thread), int64(w.Version)
		e.EventID, e.QuestionID = factID(w.FailedEvent), factID(w.Question)
		e.State = factEnum(w.State, "ready", "waiting_human", "blocked", "completed", "budget_exhausted", "stalled", "failed", "cancelled")
		factExecution(&e, "", w.Execution)
	case "script", "script_version":
		d := factRecord[Script](v)
		e.ScriptID, e.Revision = factID(d.ID), d.Version
		if kind == "script" {
			e.ScriptID = factID(cmp.Or(id, d.ID))
		}
		e.ObjectID = e.ScriptID
		if d.Disabled {
			e.State = "disabled"
		} else if d.ID != "" {
			e.State = "enabled"
		}
	case "doc", "version", "draft":
		d := factRecord[Document](v)
		e.Revision = d.Revision
		if d.Deleted {
			e.State = "deleted"
		}
		// The storage keys contain paths. Only a generated run may be
		// attributed as the author, never a free-form source.
		if factRunID.MatchString(d.Source) {
			e.RunID = factID(d.Source)
		}
	case "signal":
		s := factRecord[Signal](v)
		e.ObjectID, e.EventID = factID(id), factID(s.OriginEventID)
	case "image":
		if validImageID(id) {
			e.ObjectID = id
		}
	default:
		return logbook.Entry{}
	}
	switch e.State {
	case "failed", "blocked", "unknown":
		e.Level, e.Reason = "error", cmp.Or(e.Reason, e.State)
	case "interrupted", "expired", "suppressed", "withdrawn", "stalled", "budget_exhausted", "paused", "frozen":
		e.Level, e.Reason = "warn", cmp.Or(e.Reason, e.State)
	case "waiting_human", "open":
		e.Reason = cmp.Or(e.Reason, "wait_question")
	case "fired", "cancelled", "superseded", "dismissed", "disabled":
		e.Reason = cmp.Or(e.Reason, e.State)
	}
	return e
}

func factRun(e *logbook.Entry, id string, r Run) {
	e.RunID = factID(cmp.Or(id, r.ID))
	e.ObjectID, e.ThreadID, e.EventID = e.RunID, factID(r.Thread), factID(r.EventID)
	e.TaskID, e.ScriptID, e.QuestionID = factID(r.TaskID), factID(r.ScriptID), factID(r.QuestionID)
	e.State = factEnum(r.State, "running", "completed", "failed", "interrupted")
	e.Phase = factEnum(r.Phase, BuildScript, RepairScript, ExecuteScript)
	e.Outcome = factEnum(r.Outcome, "silent", "send", "ask", "repaired_waiting_retry")
	e.Revision, e.Tokens, e.DurationMS = r.Revision, r.Tokens, factDuration(r.At, r.End)
	factExecution(e, r.Agent, Execution{Model: r.Model, Effort: r.Effort})
	if e.Model == r.Session {
		e.Model = ""
	}
	if e.Effort == r.Session {
		e.Effort = ""
	}
	if r.ExitCode != nil {
		code := *r.ExitCode
		e.ExitCode = &code
	}
	if t := r.TaskReceipt; t != nil && t.ID == r.TaskID {
		e.Attempt = t.Attempts
		factTaskResult(e, *t)
	}
	switch {
	case e.State == "interrupted":
		e.Reason = "interrupted"
	case e.ExitCode != nil && *e.ExitCode != 0:
		e.Level, e.Reason = "error", "script_exit"
	case e.State == "failed":
		// The run stores a localized message, the task a category. Only
		// recognize exact provider diagnostics generated by this package.
		for _, k := range []string{FailureAuth, FailureConfig, FailureNetwork, FailureRateLimit, FailureQuota, FailureCLI, failureOperation} {
			if r.Error == (taskFailure{kind: k}).message("") {
				e.Reason = k
				break
			}
		}
	case e.Outcome == "ask":
		e.Reason = "wait_question"
	case e.Outcome == "repaired_waiting_retry":
		e.Level, e.Reason = "warn", "manual_retry"
	}
}

func factTaskResult(e *logbook.Entry, t Task) {
	e.QuestionID = cmp.Or(e.QuestionID, factID(t.QuestionID))
	e.WakeupID = factID(t.WakeupID)
	e.ReceiptID = factID(cmp.Or(t.ResumeReceiptID, t.VerifyReceiptID))
	e.ScriptID = cmp.Or(e.ScriptID, factID(t.Verify))
	failure := factEnum(t.FailureKind, FailureAuth, FailureConfig, FailureNetwork, FailureRateLimit, FailureQuota, FailureCLI, failureOperation)
	switch {
	case failure != "":
		e.Level, e.Reason = "warn", failure
	case t.VerificationPending():
		e.Reason = "verify_pending"
	case t.Status == "waiting" && t.WaitKind == "wakeup":
		e.Reason = "wait_wakeup"
	case t.Status == "waiting":
		e.Reason = "wait_question"
	case t.Status == "done" && t.VerifyReceiptID != "":
		e.Reason = "verify_passed"
	case t.Status == "blocked" && t.VerifyEventID != "":
		e.Level, e.Reason = "error", "verify_blocked"
	case t.Status == "blocked":
		e.Level, e.Reason = "error", "blocked"
	case t.Status == "todo" && (t.ReadyMS > 0 || t.Misses > 0):
		e.Level, e.Reason = "warn", "retry"
	case t.Status == "todo" && t.ResumeReceiptID != "":
		e.Reason = "wakeup_resume"
		if t.ResumeReceiptID == t.VerifyReceiptID {
			e.Level, e.Reason = "warn", "verify_retry"
		}
	case t.Status == "todo" && t.QuestionID != "":
		e.Reason = "answered"
	case t.Status == "done":
		e.Reason = "done"
	}
}

// Only reserved source/type pairs can contribute links from JSON. In
// particular, script.run from the public events API has arbitrary input.
func factEventLinks(e *logbook.Entry, x Event) {
	e.EventType = factEnum(x.Type, "user.message", "script.run", "task.pick", "work.continue", "question.answered", "wakeup.fired", "timer.due")
	readID := func(m map[string]any, field string) string {
		s, _ := m[field].(string)
		return factID(s)
	}
	// Compare the payload ID with the versioned key from the producer.
	// Never copy any portion of the source key into the log.
	versioned := func(prefix, suffix string) bool {
		v, ok := strings.CutPrefix(x.Key, prefix)
		if !ok {
			return false
		}
		v, ok = strings.CutSuffix(v, suffix)
		if !ok || len(v) > 19 {
			return false
		}
		n, err := strconv.ParseUint(v, 10, 63)
		return err == nil && strconv.FormatUint(n, 10) == v
	}
	switch {
	case x.Source == "runtime" && x.Type == "task.pick":
		task := readID(x.Payload, "task_id")
		if task == "" || !versioned("task/"+task+"/", "") || e.TaskID != "" && e.TaskID != task {
			return
		}
		e.TaskID = task
		e.QuestionID = readID(x.Payload, "question_id")
		w, _ := x.Payload["wakeup"].(map[string]any)
		if readID(w, "task_id") == task && readID(w, "receipt_id") != "" {
			e.ReceiptID, e.WakeupID = readID(w, "receipt_id"), readID(w, "key")
		}
	case x.Source == "scheduler" && x.Type == "wakeup.fired":
		w, _ := x.Payload["wakeup"].(map[string]any)
		if rid := readID(w, "receipt_id"); rid != "" && e.EventID != "" && x.Key == "wakeup/"+rid && readID(w, "event_id") == e.EventID {
			e.ReceiptID, e.WakeupID = rid, readID(w, "key")
		}
	case x.Source == "scheduler" && x.Type == "timer.due":
		if timer := readID(x.Payload, "timer_id"); timer != "" && !x.At.IsZero() && versioned(timer+"/v", "/"+strconv.FormatInt(x.At.UnixMilli(), 10)) {
			e.TimerID = timer
			if e.DueMS == 0 {
				e.DueMS = x.At.UnixMilli()
			}
		}
	case x.Source == "question-service" && x.Type == "question.answered":
		if q := readID(x.Payload, "question_id"); q != "" && versioned(q+"/v", "/answered") {
			e.QuestionID, e.ReceiptID = q, readID(x.Payload, "answer_id")
		}
	case x.Source == "runtime" && x.Type == "work.continue":
		if work := readID(x.Payload, "work_id"); work != "" && versioned(work+"/v", "") {
			e.WorkID = work
		}
	case x.Source == "runtime" && x.Type == "script.run" && e.ScriptID != "" && strings.HasPrefix(x.Key, "task.wait/"):
		if !factRunID.MatchString(strings.TrimPrefix(x.Key, "task.wait/")) {
			return
		}
		e.TaskID = readID(x.Payload, "verify_task_id")
	}
}
