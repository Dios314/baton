package core

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTaskWaitScriptAtomicReplay(t *testing.T) {
	s, _ := taskFixture(t)
	body := "echo verified"
	script, err := s.PutScript(t.Context(), workspaceHost{}, "verify", ScriptInput{Content: &body})
	check(t, err)
	r, closeSession := leaseTask(t, s)
	in := TaskWait{RunID: r.ID, RunScript: script.ID, Instruction: "check the result", ExpiresIn: 1200, OnTimeout: "block"}

	// Fail after the workspace, script event and rule have been written.
	_, err = s.db.Exec(`CREATE TEMP TRIGGER prevent_wait BEFORE UPDATE ON records
		WHEN new.kind='task' AND new.data->>'status'='waiting'
		BEGIN SELECT RAISE(ABORT, 'injected settlement failure'); END`)
	check(t, err)
	if _, err = s.WaitTask("one", in); err == nil || !strings.Contains(err.Error(), "injected settlement failure") {
		t.Fatalf("expected rollback at settlement, got %v", err)
	}
	if _, _, err = s.File("artifacts/t"); !errors.Is(err, ErrMissing) {
		t.Fatal("leaked material", err)
	}
	checkWaitCounts(t, s, 0, 0)
	before, err := s.Run(r.ID)
	check(t, err)
	if before.ActionHash != "" || before.State != "running" || currentTask(t, s, "running").RunID != r.ID {
		t.Fatal(before)
	}
	_, err = s.db.Exec("DROP TRIGGER prevent_wait")
	check(t, err)
	waiting, err := s.WaitTask("one", in)
	check(t, err)
	if !closeSession() || waiting.Status != "waiting" || waiting.WaitKind != "wakeup" ||
		!identifier.MatchString(waiting.WakeupID) || waiting.QuestionID != "" || waiting.ResumeReceiptID != "" ||
		waiting.RunID != "" || waiting.Misses != 0 || waiting.Attempts != 1 || waiting.ReadyMS != 0 {
		t.Fatal(waiting)
	}
	_, got, err := s.File("artifacts/t")
	check(t, err)
	after, err := s.Run(r.ID)
	check(t, err)
	c, err := s.Info()
	check(t, err)
	if got != "result" || c.Owner != "" || c.Until != 0 || after.State != "completed" || after.TaskReceipt == nil ||
		after.TaskReceipt.WakeupID != waiting.WakeupID {
		t.Fatal(got, c, after)
	}
	w, err := get[Wakeup](s.db, "wakeup", waiting.WakeupID)
	check(t, err)
	cond := w.Trigger.Condition
	if w.Thread != r.Thread || w.SourceRunID != r.ID || w.Target.Kind != "task" || w.Target.TaskID != "one" ||
		w.Mode != "once" || w.Instruction != in.Instruction || w.OnTimeout != "block" ||
		w.Trigger.Kind != "until" || cond == nil || cond.Type != "script_event" || cond.All != "terminal" {
		t.Fatal(w)
	}
	event, err := s.Event(cond.EventID)
	check(t, err)
	if event.State != "pending" || event.Type != "script.run" || event.ScriptID != script.ID || event.Thread != r.Thread ||
		fmt.Sprint(event.Payload["wait_script_version"]) != fmt.Sprint(script.Version) || event.Payload["wait_script_sha256"] != script.SHA {
		t.Fatal(event)
	}
	check(t, validateTasks(s.db))
	check(t, validateTaskLinks(s.db))
	checkStoredTaskIDs(t, s, true)
	for range 100 {
		replay, err := s.WaitTask("one", in)
		check(t, err)
		if fingerprint(replay) != fingerprint(waiting) {
			t.Fatal(replay)
		}
	}
	in.ExpiresIn++
	if _, err = s.WaitTask("one", in); !errors.Is(err, ErrConflict) {
		t.Fatal("changed parameters accepted", err)
	}
	checkWaitCounts(t, s, 1, 1)
}

func checkWaitCounts(t *testing.T, s *Store, rules, scripts int) {
	t.Helper()
	ws, err := list[Wakeup](s.db, "wakeup", "")
	check(t, err)
	es, err := list[Entry](s.db, "event", "AND data->>'type'='script.run'")
	check(t, err)
	if len(ws) != rules || len(es) != scripts {
		t.Fatalf("unexpected rules or scripts: %+v %+v", ws, es)
	}
}

func TestTaskWaitInvalidScriptAndAction(t *testing.T) {
	s, _ := taskFixture(t)
	body := "echo ok"
	for id, in := range map[string]ScriptInput{
		"lazy":     {ScriptSpec: ScriptSpec{Goal: "build this"}},
		"repair":   {Content: &body, ScriptSpec: ScriptSpec{Goal: "fix this", AutoRepair: true}},
		"disabled": {Content: &body},
	} {
		_, err := s.PutScript(t.Context(), workspaceHost{}, id, in)
		check(t, err)
	}
	_, err := s.DisableScript("disabled", 1)
	check(t, err)
	r, closeSession := leaseTask(t, s)
	defer closeSession()
	for _, id := range []string{"lazy", "repair", "disabled", "unknown"} {
		if _, err := s.WaitTask("one", TaskWait{RunID: r.ID, RunScript: id, Instruction: "verify"}); err == nil {
			t.Fatal("accepted", id)
		}
	}
	at := WakeupTrigger{Kind: "at", After: 60}
	for _, in := range []TaskWait{
		{Trigger: at, Instruction: "no run"},
		{RunID: r.ID, Trigger: at, RunScript: "verify", Instruction: "both"},
		{RunID: r.ID, Instruction: "neither"},
		{RunID: r.ID, Trigger: at, Instruction: " "},
		{RunID: r.ID, Trigger: at, ExpiresAt: &r.At, ExpiresIn: 30, Instruction: "both deadlines"},
	} {
		if _, err = s.WaitTask("one", in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid wait %+v: %v", in, err)
		}
	}
	bad := TaskWait{RunID: "another", Trigger: at, Instruction: "wrong owner"}
	for _, action := range []RunAction{
		{Action: "task.wait", TaskID: "one", Wait: &bad},
		{Action: "task.wait", TaskID: "one"},
		{Action: "task.complete", TaskID: "one", Wait: &bad},
	} {
		if _, err = s.Submit(r.ID, action); err == nil {
			t.Fatal("accepted", action)
		}
	}
	checkWaitCounts(t, s, 0, 0)
	currentTask(t, s, "running")
}

func TestTaskWaitCombinesDependencyAndWaitEdges(t *testing.T) {
	s, _ := taskFixture(t)
	addStoredTask(t, s, "two", 0, "one")
	addStoredTask(t, s, "three", 0, "two")
	other := addStoredTask(t, s, "other", 0)
	r, closeSession := leaseTask(t, s)
	in := TaskWait{RunID: r.ID, Instruction: "check task state", Trigger: WakeupTrigger{
		Kind: "until", Condition: &WakeupCondition{Type: "tasks", All: "done"},
	}}
	for _, id := range []string{"one", "three"} {
		in.Trigger.Condition.IDs = []string{"other", id}
		if _, err := s.WaitTask("one", in); err == nil {
			t.Fatal("accepted cycle", id)
		}
	}
	checkWaitCounts(t, s, 0, 0)
	in.Trigger.Condition.IDs = []string{"other"}
	_, err := s.WaitTask("one", in)
	check(t, err)
	closeSession()
	if _, err := s.UpdateTask(other.ID, TaskPatch{Version: other.Version, DependsOn: &[]string{"three"}}); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted cyclic edit", err)
	}
	_, e, next, err := s.claimFor("codex", time.Minute, taskHost{}.Agents())
	check(t, err)
	if next.TaskID != other.ID {
		t.Fatal(next)
	}
	tools := &Tools{s: s, token: next}
	defer tools.BindSession(t.Context(), Turn{RunID: next.ID, Task: &other, Event: e.Event}, func(*Tools) error { return nil })()
	in.RunID = next.ID
	in.Trigger = WakeupTrigger{Kind: "on", Event: "task.done", TaskID: "three"}
	if _, err = s.WaitTask(other.ID, in); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted unclaimed wait", err)
	}
	_, err = s.ClaimTask(TaskClaim{RunID: next.ID})
	check(t, err)
	if _, err = s.WaitTask(other.ID, in); err == nil {
		t.Fatal("accepted cycle through an existing wait")
	}
	checkWaitCounts(t, s, 1, 0)
}

func TestTaskWaitResumeRetryAndQuestion(t *testing.T) {
	s, now := taskFixture(t)
	r, closeSession := leaseTask(t, s)
	in := TaskWait{RunID: r.ID, Trigger: WakeupTrigger{Kind: "at", After: 600}, Instruction: "continue"}
	waiting, err := s.WaitTask("one", in)
	check(t, err)
	closeSession()
	check(t, validateTaskLinks(s.db))
	*now = now.Add(10 * time.Minute)
	_, err = s.CheckWakeup(waiting.WakeupID, 1)
	check(t, err)
	receipt := oneWakeReceipt(t, s, waiting.WakeupID, "pending")
	check(t, validateTasks(s.db))
	check(t, validateTaskLinks(s.db))
	err = s.transaction(func(tx *sql.Tx) error {
		bad := receipt
		bad.TaskID = "unrelated"
		if err := put(tx, "wakeup_receipt", bad.ID, bad); err != nil {
			return err
		}
		return validateTaskLinks(tx)
	})
	if !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted a receipt for another task", err)
	}
	replay, err := s.WaitTask("one", in)
	check(t, err)
	if replay.Version != waiting.Version || currentTask(t, s, "todo").ResumeReceiptID != receipt.ID {
		t.Fatal("replay changed the resumed task", replay)
	}
	for attempt := range 2 {
		next, closeNext := leaseTask(t, s)
		e, err := s.Event(next.EventID)
		check(t, err)
		data, ok := e.Payload["wakeup"].(map[string]any)
		if !ok || data["receipt_id"] != receipt.ID || data["instruction"] != in.Instruction || e.Type != "task.pick" {
			t.Fatal(e)
		}
		if attempt == 0 {
			retry, err := s.ActTask("one", "release", TaskAction{RunID: next.ID})
			check(t, err)
			if retry.ResumeReceiptID != receipt.ID {
				t.Fatal(retry)
			}
			*now = time.UnixMilli(retry.ReadyMS)
		} else {
			card, err := s.PostQuestion(QuestionInput{Ask: askCard(), RunID: next.ID})
			check(t, err)
			pending := currentTask(t, s, "waiting")
			if pending.WaitKind != "question" || pending.QuestionID != card.ID || pending.WakeupID != "" || pending.ResumeReceiptID != "" {
				t.Fatal(pending)
			}
			_, err = s.Answer(card.ID, reply(card, "goods"))
			check(t, err)
			if currentTask(t, s, "todo").WaitKind != "" {
				t.Fatal("resolved question still waiting")
			}
		}
		closeNext()
	}
}
