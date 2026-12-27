package core

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func verifyFixture(t *testing.T, body string) (*Store, Task) {
	t.Helper()
	s, _ := testStore(t)
	s.EnableWork(true)
	d, err := s.PutScript(t.Context(), workspaceHost{}, "verify", ScriptInput{Content: &body})
	check(t, err)
	task, err := s.AddTask(TaskSpec{ID: "one", Title: "build", Verify: d.ID})
	check(t, err)
	if task.VerifyVersion != d.Version || task.VerifySHA != d.SHA {
		t.Fatal(task)
	}
	if _, err = s.ActTask(task.ID, "complete", TaskAction{Version: task.Version}); !errors.Is(err, ErrConflict) {
		t.Fatalf("manual bypass: %v", err)
	}
	return s, task
}

func submitVerification(t *testing.T, s *Store) Task {
	t.Helper()
	r, closeRun := leaseTask(t, s)
	defer closeRun()
	in := TaskAction{RunID: r.ID, Result: "candidate"}
	v, err := s.ActTask("one", "complete", in)
	check(t, err)
	again, err := s.ActTask("one", "complete", in)
	check(t, err)
	if !v.VerificationPending() || v.Result != "candidate" || fingerprint(v) != fingerprint(again) {
		t.Fatal(v, again)
	}
	return v
}

// Exercise the real Bash process status and Store.Step settlement together.
func runVerification(t *testing.T, s *Store, task Task, want int) {
	t.Helper()
	h := workspaceHost{&chatHost{infos: chatInfos(), fn: func(in Turn, tools *Tools) (Output, error) {
		if in.Script == nil || in.Script.Phase != ExecuteScript || in.Event.ID != task.VerifyEventID || in.Script.Version != task.VerifyVersion || in.Script.SHA != task.VerifySHA {
			t.Fatal(in.Event, in.Script)
		}
		_, body, err := s.ScriptSource(in.Script.ID, in.Script.Version)
		check(t, err)
		check(t, tools.BeginExternal())
		cmd := exec.CommandContext(t.Context(), "bash", "-c", body)
		err = cmd.Run()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want {
			t.Fatal(err)
		}
		code := cmd.ProcessState.ExitCode()
		out := Output{Outcome: "silent", ShellResult: ShellResult{ExitCode: &code}}
		if err != nil {
			return out, ErrScriptExit
		}
		return out, nil
	}}}
	ok, err := s.Step(t.Context(), h, nil)
	if !ok || want == 0 && err != nil || want != 0 && !errors.Is(err, ErrScriptExit) {
		t.Fatal(ok, err)
	}
}

func TestTaskVerificationSuccessRestartAndReplay(t *testing.T) {
	s, _ := verifyFixture(t, "exit 0")
	addStoredTask(t, s, "next", 1, "one")
	waiting := submitVerification(t, s)
	checkStoredTaskIDs(t, s, true)
	checkWaitCounts(t, s, 1, 1)
	dst := transferWakeupStore(t, s, true)
	dst.EnableWork(true)
	dst.now = s.now
	check(t, dst.Control("activate"))
	runVerification(t, dst, waiting, 0)
	done := currentTask(t, dst, "done")
	rec := oneWakeReceipt(t, dst, waiting.WakeupID, "consumed")
	if done.Result != "candidate" || done.VerifyAttempts != 1 || done.VerifyEventID != waiting.VerifyEventID ||
		done.VerifyReceiptID != rec.ID || rec.Observed["event_id"] != done.VerifyEventID || fmt.Sprint(rec.Observed["exit_code"]) != "0" {
		t.Fatal(done, rec)
	}
	checkStoredTaskIDs(t, dst, true, "next")
	transferWakeupStore(t, dst, true)
	reopened := actOnStoredTask(t, dst, done, "reopen")
	if reopened.VerifyAttempts != 0 || reopened.VerifyEventID != "" || reopened.VerifyReceiptID != "" {
		t.Fatal(reopened)
	}
	newWait := submitVerification(t, dst)
	if newWait.VerifyEventID == waiting.VerifyEventID {
		t.Fatal("reused script event")
	}
	_, err := dst.CheckWakeup(waiting.WakeupID, 1)
	check(t, err)
	currentTask(t, dst, "waiting")
	checkStoredTaskIDs(t, dst, true)
	runVerification(t, dst, newWait, 0)
	currentTask(t, dst, "done")
	transferWakeupStore(t, dst, true)
}

func TestTaskVerificationFailureBudget(t *testing.T) {
	s, _, rule := wakeFixture(t)
	body := "exit 7"
	d, err := s.PutScript(t.Context(), workspaceHost{}, "verify", ScriptInput{Content: &body})
	check(t, err)
	task, err := s.UpdateTask("one", TaskPatch{Version: 1, Verify: &d.ID})
	check(t, err)
	rule.Trigger = WakeupTrigger{Kind: "on", Event: "task.blocked", TaskID: task.ID}
	_, err = s.SaveWakeup(rule, 0)
	check(t, err)
	addStoredTask(t, s, "dependent", 3, task.ID)
	var prior string
	for i := 1; i <= 3; i++ {
		waiting := submitVerification(t, s)
		if i > 1 {
			e, err := s.Event(waiting.LastEvent)
			check(t, err)
			if receiptIn(e) != prior {
				t.Fatalf("missing evidence: %+v", e)
			}
		}
		runVerification(t, s, waiting, 7)
		state := "todo"
		if i == 3 {
			state = "blocked"
		}
		v := currentTask(t, s, state)
		if v.Misses != 0 || v.VerifyAttempts != i || !strings.Contains(v.Error, "退出码 7") || v.VerifyReceiptID == "" {
			t.Fatal(v)
		}
		if i < 3 && v.ResumeReceiptID != v.VerifyReceiptID {
			t.Fatal(v)
		}
		prior = v.VerifyReceiptID
		if err = s.Retry(v.VerifyEventID); !errors.Is(err, ErrConflict) {
			t.Fatal("retry verifier", err)
		}
		if _, err = s.ActTask(v.ID, "complete", TaskAction{Version: v.Version}); !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
		transferWakeupStore(t, s, true)
	}
	checkStoredTaskIDs(t, s, true)
	rec := oneWakeReceipt(t, s, rule.Key, "pending")
	blocked := currentTask(t, s, "blocked")
	if rec.Observed["verify_event_id"] != blocked.VerifyEventID {
		t.Fatal(rec)
	}
	v := actOnStoredTask(t, s, blocked, "reopen")
	if v.VerifyAttempts != 0 || v.VerifyEventID != "" || v.VerifyVersion != 1 {
		t.Fatal(v)
	}
}

func TestTaskVerificationBinding(t *testing.T) {
	s, task := verifyFixture(t, "exit 0")
	body := "exit 1"
	for id, in := range map[string]ScriptInput{
		"auto":     {Content: &body, ScriptSpec: ScriptSpec{AutoRepair: true}},
		"lazy":     {ScriptSpec: ScriptSpec{Goal: "write it"}},
		"disabled": {Content: &body},
	} {
		_, err := s.PutScript(t.Context(), workspaceHost{}, id, in)
		check(t, err)
	}
	_, err := s.DisableScript("disabled", 1)
	check(t, err)
	for _, id := range []string{"auto", "lazy", "disabled", "missing", "invalid id"} {
		if _, err = s.AddTask(TaskSpec{ID: "other", Title: "other", Verify: id}); !errors.Is(err, ErrInvalid) {
			t.Fatal(id, err)
		}
		if _, err = s.UpdateTask(task.ID, TaskPatch{Version: task.Version, Verify: &id}); !errors.Is(err, ErrInvalid) {
			t.Fatal(id, err)
		}
	}
	_, err = s.PutScript(t.Context(), workspaceHost{}, task.Verify, ScriptInput{Content: &body, Expected: 1})
	check(t, err)
	same, err := s.AddTask(task.TaskSpec)
	check(t, err)
	if same.VerifyVersion != 1 {
		t.Fatal(same)
	}
	r, finish := leaseTask(t, s)
	blocked, err := s.ActTask(task.ID, "complete", TaskAction{RunID: r.ID})
	check(t, err)
	finish()
	if blocked.Status != "blocked" || blocked.Error == "" || blocked.VerifyEventID != "" {
		t.Fatal(blocked)
	}
	checkWaitCounts(t, s, 0, 0)
	bound, err := s.UpdateTask(task.ID, TaskPatch{Version: blocked.Version, Verify: &task.Verify})
	check(t, err)
	if bound.VerifyVersion != 2 {
		t.Fatal(bound)
	}
	clear := ""
	plain, err := s.UpdateTask(task.ID, TaskPatch{Version: bound.Version, Verify: &clear})
	check(t, err)
	actOnStoredTask(t, s, actOnStoredTask(t, s, plain, "reopen"), "complete")
	transferWakeupStore(t, s, true)
}

func TestTaskVerificationStaleOrCancelled(t *testing.T) {
	for _, op := range []string{"replace", "disable", "cancel", "withdraw", "interrupt"} {
		t.Run(op, func(t *testing.T) {
			s, _ := verifyFixture(t, "exit 0")
			v := submitVerification(t, s)
			var err error
			status := "blocked"
			switch op {
			case "replace":
				body := "exit 0"
				_, err = s.PutScript(t.Context(), workspaceHost{}, v.Verify, ScriptInput{Content: &body, Expected: 1})
			case "disable":
				_, err = s.DisableScript(v.Verify, 1)
			case "cancel":
				_, err = s.ActTask(v.ID, "cancel", TaskAction{Version: v.Version})
				status = "cancelled"
			case "withdraw":
				_, err = s.CancelWakeup(v.WakeupID, 1)
			case "interrupt":
				_, _, r, e := s.claimFor("codex", time.Minute, chatInfos())
				check(t, e)
				check(t, (&Tools{s: s, token: r}).BeginExternal())
				check(t, s.Close())
				s, err = Open(s.dir)
				check(t, err)
				defer s.Close()
			}
			check(t, err)
			_, _, r, err := s.claimFor("codex", time.Minute, chatInfos())
			check(t, err)
			if r.ID != "" {
				t.Fatal(r)
			}
			got := currentTask(t, s, status)
			if status == "blocked" && got.Error == "" {
				t.Fatal(got)
			}
			transferWakeupStore(t, s, true)
		})
	}
}

func TestTaskVerificationArchiveRejectsForgery(t *testing.T) {
	s, _ := verifyFixture(t, "exit 0")
	v := submitVerification(t, s)
	runVerification(t, s, v, 0)
	done := currentTask(t, s, "done")
	e, err := s.Event(done.VerifyEventID)
	check(t, err)
	run, err := s.Run(e.LastRun)
	check(t, err)
	for _, op := range []string{"exit", "phase", "version", "run-event", "task-result", "task-version", "missing-receipt", "attempt", "replay"} {
		t.Run(op, func(t *testing.T) {
			r, task, event := run, done, e
			switch op {
			case "exit":
				r.ExitCode = nil
			case "phase":
				r.Phase = RepairScript
			case "version":
				r.ScriptVersion++
			case "run-event":
				r.EventID = task.LastEvent
			case "task-result":
				task.Result = "forged"
			case "task-version":
				task.VerifyVersion++
			case "missing-receipt":
				task.VerifyReceiptID = ""
			case "attempt":
				task.VerifyAttempts++
			case "replay":
				event.State = "pending"
			}
			check(t, s.transaction(func(tx *sql.Tx) error {
				if err := put(tx, "run", r.ID, r); err != nil {
					return err
				}
				if err := put(tx, "task", task.ID, task); err != nil {
					return err
				}
				data, err := json.Marshal(event)
				if err != nil {
					return err
				}
				_, err = tx.Exec("UPDATE records SET data=? WHERE kind='event' AND id=?", string(data), event.ID)
				return err
			}))
			transferWakeupStore(t, s, false)
		})
	}
}

func TestTaskVerificationOnlyFreshBashExit(t *testing.T) {
	s, _ := verifyFixture(t, "exit 0")
	r, closeRun := leaseTask(t, s)
	wait, err := s.WaitTask("one", TaskWait{RunID: r.ID, RunScript: "verify", Instruction: "ordinary wait"})
	check(t, err)
	closeRun()
	w, err := s.Wakeup(wait.WakeupID)
	check(t, err)
	wait.VerifyEventID = w.Trigger.Condition.EventID
	runVerification(t, s, wait, 0)
	task := currentTask(t, s, "todo")
	if task.VerifyEventID != "" || task.VerifyAttempts != 0 {
		t.Fatal(task)
	}
	old, err := s.Event(wait.VerifyEventID)
	check(t, err)
	if scriptOutcome(s.db, old) != "script.succeeded" {
		t.Fatal(old)
	}
	next := submitVerification(t, s)
	verify, err := s.Event(next.VerifyEventID)
	check(t, err)
	verify.State, verify.LastRun = "consumed", old.LastRun
	if scriptOutcome(s.db, verify) == "script.succeeded" {
		t.Fatal("reused previous run")
	}
	h := workspaceHost{&chatHost{infos: chatInfos(), fn: func(Turn, *Tools) (Output, error) {
		return Output{Outcome: "silent"}, nil
	}}}
	if !stepHost(t, s, h) {
		t.Fatal("verification skipped")
	}
	currentTask(t, s, "blocked")
	event, err := s.Event(next.VerifyEventID)
	check(t, err)
	if scriptOutcome(s.db, event) == "script.succeeded" {
		t.Fatal("missing exit code passed")
	}
	transferWakeupStore(t, s, true)
}
