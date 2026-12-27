package core

import (
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"
)

func wakeFixture(t *testing.T) (*Store, *time.Time, WakeupSpec) {
	t.Helper()
	s, now := taskFixture(t)
	h := &chatHost{infos: chatInfos(), fn: send}
	_, err := s.Chat(ChatInput{Key: "ask", Text: "Report back", Agent: "claude", Thread: "origin"}, h.Agents())
	check(t, err)
	if !stepHost(t, s, h) {
		t.Fatal("chat was not started")
	}
	return s, now, WakeupSpec{Key: "report", Thread: "origin", Instruction: "Report result", Target: WakeupTarget{Kind: "chat"},
		Trigger: WakeupTrigger{Kind: "until", Condition: &WakeupCondition{Type: "tasks", IDs: []string{"one"}, All: "done"}}}
}

func oneWakeReceipt(t *testing.T, s *Store, key, state string) WakeupReceipt {
	t.Helper()
	rs, err := s.WakeupReceipts(key)
	check(t, err)
	if len(rs) != 1 || rs[0].State != state {
		t.Fatalf("%s expected one %s receipt, got %+v", key, state, rs)
	}
	return rs[0]
}

func TestWakeDeliveryAcrossRestart(t *testing.T) {
	s, now, x := wakeFixture(t)
	two := addStoredTask(t, s, "two", 20)
	x.Trigger.Condition.IDs = append(x.Trigger.Condition.IDs, "two")
	w, err := s.SaveWakeup(x, 0)
	check(t, err)
	if w.State != "armed" {
		t.Fatal(w)
	}
	actOnStoredTask(t, s, two, "complete")
	rs, err := s.WakeupReceipts(x.Key)
	check(t, err)
	if len(rs) > 0 {
		t.Fatal(rs)
	}
	actOnStoredTask(t, s, currentTask(t, s, "todo"), "complete")
	pending := oneWakeReceipt(t, s, x.Key, "pending")
	check(t, s.Close())
	s, err = Open(s.dir)
	check(t, err)
	defer s.Close()
	s.now = func() time.Time { return *now }
	s.EnableWork(true)
	h := &chatHost{infos: chatInfos(), fn: send}
	if !stepHost(t, s, h) || stepHost(t, s, h) {
		t.Fatal("expected exactly one turn after reopen")
	}
	turn := h.lastTurn()
	if turn.Management == nil || turn.Event.Thread != "origin" || turn.Agent != "claude" || turn.Event.Type != "wakeup.fired" {
		t.Fatal(turn.Event, turn.Agent)
	}
	rec := oneWakeReceipt(t, s, x.Key, "consumed")
	if rec.ID != pending.ID || rec.EventID != turn.Event.ID || rec.RunID != turn.RunID || rec.ProcessedAt == nil {
		t.Fatal(rec)
	}
	check(t, s.Control("pause"))
	zip, err := s.Export()
	check(t, err)
	restored, err := Import(t.TempDir(), zip)
	check(t, err)
	defer restored.Close()
	oneWakeReceipt(t, restored, x.Key, "consumed")
}

func TestWakeOnceContentionAndRollback(t *testing.T) {
	s, _, x := wakeFixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Go(func() {
			_, err := s.SaveWakeup(x, 0)
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	tsk := currentTask(t, s, "todo")
	// Abort after both wakeup and input were written.
	err := s.transaction(func(tx *sql.Tx) error {
		w, e := get[Wakeup](tx, "wakeup", x.Key)
		if e != nil {
			return e
		}
		if e = deliverWakeup(tx, &w, "condition_met", "test", nil, s.clock()); e != nil {
			return e
		}
		return ErrConflict
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	rs, err := s.WakeupReceipts(x.Key)
	check(t, err)
	if len(rs) != 0 {
		t.Fatal(rs)
	}
	actOnStoredTask(t, s, tsk, "complete")
	for range 100 {
		_, err := s.SaveWakeup(x, 0)
		check(t, err)
	}
	oneWakeReceipt(t, s, x.Key, "pending")
	h := &chatHost{infos: chatInfos(), fn: send}
	if !stepHost(t, s, h) || stepHost(t, s, h) {
		t.Fatal("duplicate dispatch")
	}
}

func TestWakeDeadlineAndEventVsCondition(t *testing.T) {
	s, now, x := wakeFixture(t)
	x.ExpiresIn = 60
	x.OnTimeout = "wake"
	_, err := s.SaveWakeup(x, 0)
	check(t, err)
	*now = now.Add(time.Minute)
	actOnStoredTask(t, s, currentTask(t, s, "todo"), "complete")
	if r := oneWakeReceipt(t, s, x.Key, "pending"); r.Reason != "timeout" {
		t.Fatal(r)
	}
	x.Key = "already"
	_, err = s.SaveWakeup(x, 0)
	check(t, err)
	if r := oneWakeReceipt(t, s, x.Key, "pending"); r.Reason != "condition_met" {
		t.Fatal(r)
	}
	x.Key = "next"
	x.Trigger.Match = "next"
	_, err = s.SaveWakeup(x, 0)
	check(t, err)
	x.Key = "future"
	x.Trigger = WakeupTrigger{Kind: "on", Event: "task.done", TaskID: "one"}
	_, err = s.SaveWakeup(x, 0)
	check(t, err)
	for _, key := range []string{"next", "future"} {
		rs, err := s.WakeupReceipts(key)
		check(t, err)
		if len(rs) != 0 {
			t.Fatal(rs)
		}
	}
	actOnStoredTask(t, s, currentTask(t, s, "done"), "reopen")
	actOnStoredTask(t, s, currentTask(t, s, "todo"), "complete")
	oneWakeReceipt(t, s, "next", "pending")
	oneWakeReceipt(t, s, "future", "pending")
}

func TestWakeCancelPendingAndFencedAfterClaim(t *testing.T) {
	s, _, x := wakeFixture(t)
	actOnStoredTask(t, s, currentTask(t, s, "todo"), "complete")
	w, err := s.SaveWakeup(x, 0)
	check(t, err)
	_, err = s.CancelWakeup(x.Key, w.Revision)
	check(t, err)
	oneWakeReceipt(t, s, x.Key, "withdrawn")
	h := &chatHost{infos: chatInfos(), fn: send}
	if stepHost(t, s, h) {
		t.Fatal("cancelled delivery executed")
	}
	x.Key = "claimed"
	w, err = s.SaveWakeup(x, 0)
	check(t, err)
	_, _, run, err := s.claimFor(h.Name(), time.Minute, h.Agents())
	check(t, err)
	r := oneWakeReceipt(t, s, x.Key, "claimed")
	if r.RunID != run.ID {
		t.Fatal(r)
	}
	if _, err = s.CancelWakeup(x.Key, w.Revision); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func TestWakeWaitTimeoutRecord(t *testing.T) {
	s, now := taskFixture(t)
	r, close := leaseTask(t, s)
	w, err := s.WaitTask("one", TaskWait{RunID: r.ID, Trigger: WakeupTrigger{Kind: "on", Event: "script.failed"}, ExpiresIn: 10, OnTimeout: "block", Instruction: "check"})
	check(t, err)
	close()
	if w.Status != "waiting" || w.Misses != 0 {
		t.Fatal(w)
	}
	*now = now.Add(11 * time.Second)
	_, _, _, err = s.claimFor("codex", time.Minute, taskHost{}.Agents())
	check(t, err)
	blocked := currentTask(t, s, "blocked")
	if blocked.WakeupID != "" || blocked.Misses != 0 || blocked.Attempts != 1 {
		t.Fatal(blocked)
	}
}

func TestWakeWaitInterruptedRedeliveryAndArchive(t *testing.T) {
	s, now := taskFixture(t)
	r, end := leaseTask(t, s)
	waiting, err := s.WaitTask("one", TaskWait{RunID: r.ID, Trigger: WakeupTrigger{Kind: "at", After: 10}, Instruction: "continue"})
	check(t, err)
	end()
	*now = now.Add(10 * time.Second)
	check(t, s.Control("pause"))
	_, err = s.CheckWakeup(waiting.WakeupID, 1)
	check(t, err)
	currentTask(t, s, "waiting")
	restored := transferWakeupStore(t, s, true)
	restored.now = func() time.Time { return *now }
	restored.EnableWork(true)
	check(t, restored.Control("activate"))
	resume := oneWakeReceipt(t, restored, waiting.WakeupID, "pending")
	first, closeFirst := leaseTask(t, restored)
	closeFirst()
	check(t, restored.Control("pause"))
	failed := oneWakeReceipt(t, restored, waiting.WakeupID, "failed")
	if failed.RunID != first.ID || failed.ID != resume.ID {
		t.Fatal(failed)
	}
	retry := currentTask(t, restored, "todo")
	*now = time.UnixMilli(retry.ReadyMS)
	check(t, restored.Control("resume"))
	second, closeSecond := leaseTask(t, restored)
	_, err = restored.ActTask("one", "complete", TaskAction{RunID: second.ID, Result: "done"})
	check(t, err)
	closeSecond()
	final := oneWakeReceipt(t, restored, waiting.WakeupID, "consumed")
	if final.ID != resume.ID || final.RunID != second.ID || final.EventID != second.EventID {
		t.Fatal(final)
	}
	transferWakeupStore(t, restored, true)
}

func TestWakeManualIntervention(t *testing.T) {
	for _, action := range []string{"complete", "block", "cancel"} {
		t.Run(action, func(t *testing.T) {
			s, now := taskFixture(t)
			r, end := leaseTask(t, s)
			w, err := s.WaitTask("one", TaskWait{RunID: r.ID, Trigger: WakeupTrigger{Kind: "at", After: 10}, Instruction: "review"})
			check(t, err)
			end()
			*now = now.Add(10 * time.Second)
			_, err = s.CheckWakeup(w.WakeupID, 1)
			check(t, err)
			actOnStoredTask(t, s, currentTask(t, s, "todo"), action)
			oneWakeReceipt(t, s, w.WakeupID, "withdrawn")
			if _, err = s.CancelWakeup(w.WakeupID, 1); !errors.Is(err, ErrConflict) {
				t.Fatal(err)
			}
			transferWakeupStore(t, s, true)
		})
	}
}

func TestWakeWaitVerifierDeadline(t *testing.T) {
	s, now := taskFixture(t)
	body := "echo verify"
	d, err := s.PutScript(t.Context(), workspaceHost{}, "verify", ScriptInput{Content: &body})
	check(t, err)
	r, end := leaseTask(t, s)
	waiting, err := s.WaitTask("one", TaskWait{RunID: r.ID, RunScript: d.ID, Instruction: "review", ExpiresIn: 60, OnTimeout: "wake"})
	check(t, err)
	end()
	*now = now.Add(time.Minute)
	w, err := s.CheckWakeup(waiting.WakeupID, 1)
	check(t, err)
	event, err := s.Event(w.Trigger.Condition.EventID)
	check(t, err)
	if event.State != "suppressed" || event.LastRun != "" {
		t.Fatal(event)
	}
	receipt := oneWakeReceipt(t, s, w.Key, "pending")
	if receipt.Reason != "timeout" || currentTask(t, s, "todo").ResumeReceiptID != receipt.ID {
		t.Fatal(receipt)
	}
	transferWakeupStore(t, s, true)
}

func TestWakeOnBlockRequiresTransition(t *testing.T) {
	s, _, x := wakeFixture(t)
	blocked := actOnStoredTask(t, s, currentTask(t, s, "todo"), "block")
	x.Trigger = WakeupTrigger{Kind: "on", Event: "task.blocked", TaskID: blocked.ID}
	_, err := s.SaveWakeup(x, 0)
	check(t, err)
	title := "updated"
	blocked, err = s.UpdateTask(blocked.ID, TaskPatch{Version: blocked.Version, Title: &title})
	check(t, err)
	w, err := s.Wakeup(x.Key)
	check(t, err)
	if w.State != "armed" {
		t.Fatal(w)
	}
	todo := actOnStoredTask(t, s, blocked, "reopen")
	actOnStoredTask(t, s, todo, "block")
	oneWakeReceipt(t, s, x.Key, "pending")
	xpl, err := s.ExplainWakeup(w.Key)
	check(t, err)
	if !xpl.Met || xpl.Observed["task_id"] != "one" || xpl.Observed["event_type"] != "task.blocked" {
		t.Fatal(xpl)
	}
	oneWakeReceipt(t, s, x.Key, "pending")
}

func TestWakeStaleBashCannotRun(t *testing.T) {
	for _, replace := range []bool{false, true} {
		s, _ := taskFixture(t)
		body := "echo verify"
		d, err := s.PutScript(t.Context(), workspaceHost{}, "verify", ScriptInput{Content: &body})
		check(t, err)
		done := actOnStoredTask(t, s, currentTask(t, s, "todo"), "complete")
		spec := WakeupSpec{Key: "verify", Target: WakeupTarget{Kind: "script", ScriptID: d.ID}, Trigger: WakeupTrigger{Kind: "until", Condition: &WakeupCondition{Type: "tasks", IDs: []string{"one"}}}, Instruction: "verify"}
		w, err := s.SaveWakeup(spec, 0)
		check(t, err)
		if replace {
			body = "echo different"
			_, err = s.PutScript(t.Context(), workspaceHost{}, "verify", ScriptInput{Expected: d.Version, Content: &body})
			check(t, err)
		} else {
			actOnStoredTask(t, s, done, "reopen")
		}
		_, _, r, err := s.claimFor("codex", time.Minute, nil)
		check(t, err)
		if r.ID != "" {
			t.Fatal(r)
		}
		oneWakeReceipt(t, s, w.Key, "withdrawn")
		xpl, err := s.ExplainWakeup(w.Key)
		check(t, err)
		if xpl.Rule.LastError == "" {
			t.Fatal("missing reason for withdrawn Bash delivery")
		}
	}
}
