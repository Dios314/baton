package core

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// WaitTask has no manual form. Submit fences the current lease and keeps the
// original task receipt for identical retries, even after the task resumes.
func (s *Store) WaitTask(id string, in TaskWait) (Task, error) {
	if !identifier.MatchString(id) || !identifier.MatchString(in.RunID) {
		return Task{}, invalid("task_id and run_id required")
	}
	return s.submitTaskAction(in.RunID, RunAction{Action: "task.wait", TaskID: id, Wait: &in})
}

func (in TaskWait) validate() error {
	if !identifier.MatchString(in.RunID) || strings.TrimSpace(in.Instruction) == "" {
		return invalid("run_id and instruction required")
	}
	if in.ExpiresAt != nil && in.ExpiresIn != 0 {
		return invalid("choose expires_at or expires_in_seconds")
	}
	if in.RunScript == "" {
		if in.Trigger.Kind == "" {
			return invalid("trigger or run_script required")
		}
	} else if !identifier.MatchString(in.RunScript) || in.Trigger != (WakeupTrigger{}) {
		return invalid("run_script requires a script id and excludes trigger")
	}
	return nil
}

// The script and the rule are written by the task's settlement transaction.
// Follow one concrete invocation, never a later run of the same script.
func startTaskWait(tx *sql.Tx, t *Task, r Run, in TaskWait, now time.Time, verify bool) error {
	if in.RunID != r.ID {
		return ErrConflict
	}
	spec := WakeupSpec{
		Key: "wait-" + fingerprint(r.ID)[:32], SourceRunID: r.ID, Thread: r.Thread,
		Target: WakeupTarget{Kind: "task", TaskID: t.ID}, Mode: "once",
		Trigger: in.Trigger, Instruction: in.Instruction, ExpiresIn: in.ExpiresIn,
		ExpiresAt: in.ExpiresAt, OnTimeout: in.OnTimeout,
	}
	if in.RunScript != "" {
		d, err := activeScript(tx, in.RunScript)
		if err != nil {
			return err
		}
		if d.SHA == "" || d.AutoRepair {
			return fmt.Errorf("%w: task wait requires a published script with auto_repair disabled", ErrConflict)
		}
		data := map[string]any{"wait_script_version": d.Version, "wait_script_sha256": d.SHA}
		if verify {
			data["verify_task_id"], data["verify_attempt"] = t.ID, t.VerifyAttempts+1
		}
		e, err := enqueue(tx, Event{
			ProjectID: r.ProjectID, Thread: r.Thread, Source: "runtime", Key: "task.wait/" + r.ID,
			Type: "script.run", ScriptID: d.ID,
			Payload: data,
		}, now)
		if err != nil {
			return err
		}
		if e.State != "pending" || e.Attempts != 0 || e.LastRun != "" {
			return ErrConflict
		}
		if verify {
			t.VerifyAttempts++
			t.VerifyEventID, t.VerifyReceiptID = e.ID, ""
		}
		spec.Trigger = WakeupTrigger{Kind: "until", Condition: &WakeupCondition{
			Type: "script_event", EventID: e.ID, All: "terminal",
		}}
	}
	w, err := registerTaskWakeup(tx, spec, now)
	if err != nil {
		return err
	}
	t.clearWait()
	t.Status, t.WaitKind, t.WakeupID, t.Misses = "waiting", "wakeup", w.Key, 0
	if len(taskWaitIDs(w.Trigger)) != 0 {
		graph, err := loadTaskGraph(tx)
		if err != nil {
			return err
		}
		graph[t.ID] = t
		return graph.validate(tx)
	}
	return nil
}

func taskWaitIDs(trigger WakeupTrigger) []string {
	if trigger.Kind == "on" && trigger.TaskID != "" {
		return []string{trigger.TaskID}
	}
	if trigger.Kind == "until" && trigger.Condition != nil && trigger.Condition.Type == "tasks" {
		return trigger.Condition.IDs
	}
	return nil
}

func taskWakeup(q reader, t Task) (Wakeup, error) {
	w, err := get[Wakeup](q, "wakeup", t.WakeupID)
	if err != nil || w.Key != t.WakeupID || w.State != "armed" || w.Mode != "once" || w.ReceiptID != "" ||
		w.Thread != t.Thread || w.Target.Kind != "task" || w.Target.TaskID != t.ID {
		return Wakeup{}, invalid("invalid wakeup for task %q", t.ID)
	}
	return w, nil
}

func taskResumeReceipt(q reader, t Task) (WakeupReceipt, error) {
	r, err := get[WakeupReceipt](q, "wakeup_receipt", t.ResumeReceiptID)
	if err != nil || r.ID != t.ResumeReceiptID || r.TaskID != t.ID || r.State == "withdrawn" {
		return WakeupReceipt{}, invalid("invalid resume receipt for task %q", t.ID)
	}
	return r, nil
}
