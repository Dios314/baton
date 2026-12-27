package core

import (
	"context"
	"errors"
	"testing"
	"time"
)

type taskHost struct{ agentFunc }

func (taskHost) Name() string           { return "codex" }
func (taskHost) Agents() []AgentInfo    { return []AgentInfo{{Name: "codex", Available: true}} }
func (taskHost) Timeout() time.Duration { return time.Minute }
func taskFixture(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	s, now := testStore(t)
	s.EnableWork(true)
	_, err := s.AddTask(TaskSpec{ID: "one", Title: "first"})
	check(t, err)
	return s, now
}
func currentTask(t *testing.T, s *Store, status string) Task {
	t.Helper()
	v, err := s.Task("one")
	check(t, err)
	if v.Status != status {
		t.Fatalf("want %s got %+v", status, v)
	}
	return v
}
func leaseTask(t *testing.T, s *Store) (Run, func() bool) {
	t.Helper()
	_, e, r, err := s.claimFor("codex", time.Minute, taskHost{}.Agents())
	check(t, err)
	if r.TaskID != "one" || e.TaskID != "one" {
		t.Fatal(r)
	}
	tools := &Tools{s: s, token: r, docs: map[string]Document{}}
	check(t, tools.BeginExternal())
	task := currentTask(t, s, "todo")
	if _, err = s.ActTask("one", "complete", TaskAction{Version: task.Version}); err == nil {
		t.Fatal("manual action on reserved task")
	}
	close := tools.BindSession(t.Context(), Turn{RunID: r.ID, Event: e.Event, Task: &task}, func(tmp *Tools) error { return tmp.Write("artifacts/t", "result") })
	if _, err = s.ActTask("one", "complete", TaskAction{RunID: r.ID}); err == nil {
		t.Fatal("finished without a claim")
	}
	if _, err = s.ClaimTask(TaskClaim{RunID: r.ID, ID: "other"}); err == nil {
		t.Fatal("claimed wrong task")
	}
	for range 2 {
		v, err := s.ClaimTask(TaskClaim{RunID: r.ID})
		check(t, err)
		if v.Status != "running" || v.RunID != r.ID {
			t.Fatal(v)
		}
	}
	return r, close
}
func TestTaskFencingRestartSnapshot(t *testing.T) {
	s, _ := taskFixture(t)
	old, close := leaseTask(t, s)
	close()
	check(t, s.Close())
	s, err := Open(s.dir)
	check(t, err)
	defer s.Close()
	s.EnableWork(true)
	v := currentTask(t, s, "todo")
	if v.Misses != 1 || v.RunID != "" {
		t.Fatal(v)
	}
	s.now = func() time.Time { return time.UnixMilli(v.ReadyMS + 1) }
	run, close := leaseTask(t, s)
	if _, err := s.ActTask("one", "complete", TaskAction{RunID: old.ID}); err == nil {
		t.Fatal("accepted old lease")
	}
	act := TaskAction{RunID: run.ID, Result: "verified"}
	done, err := s.ActTask("one", "complete", act)
	check(t, err)
	if !close() || done.Attempts != 2 || done.Misses != 0 || done.Status != "done" {
		t.Fatal(done)
	}
	_, text, err := s.File("artifacts/t")
	check(t, err)
	if text != "result" {
		t.Fatal(text)
	}
	check(t, s.Control("pause"))
	data, err := s.Export()
	check(t, err)
	dst, err := Import(t.TempDir(), data)
	check(t, err)
	defer dst.Close()
	dst.EnableWork(true)
	check(t, dst.Control("activate"))
	v, err = dst.ActTask("one", "reopen", TaskAction{Version: done.Version})
	check(t, err)
	receipt, err := dst.ActTask("one", "complete", act)
	check(t, err)
	if receipt.Version != done.Version || receipt.Result != "verified" || currentTask(t, dst, "todo").Version != v.Version {
		t.Fatal(receipt, v)
	}
	act.Result = "other"
	if _, err := dst.ActTask("one", "complete", act); err == nil {
		t.Fatal("changed receipt")
	}
}
func TestTaskLeaseTimeoutAndBudget(t *testing.T) {
	s, now := taskFixture(t)
	r, close := leaseTask(t, s)
	*now = now.Add(2 * time.Minute)
	if _, err := s.ActTask("one", "complete", TaskAction{RunID: r.ID}); !errors.Is(err, ErrFenced) {
		t.Fatalf("expired run %v", err)
	}
	close()
	for i := 1; i <= taskMissLimit; i++ {
		_, _, next, err := s.claimFor("codex", time.Minute, taskHost{}.Agents())
		check(t, err)
		if next.ID != "" {
			t.Fatal("unexpected immediate retry", next)
		}
		if i == taskMissLimit {
			break
		}
		v := currentTask(t, s, "todo")
		*now = time.UnixMilli(v.ReadyMS)
		r, close = leaseTask(t, s)
		close()
		*now = now.Add(2 * time.Minute)
	}
	v := currentTask(t, s, "blocked")
	if v.Attempts != taskMissLimit || v.RunID != "" {
		t.Fatal(v)
	}
}
func TestTaskUnknownOperationBlocks(t *testing.T) {
	s, _ := taskFixture(t)
	host := taskHost{func(in Turn, tools *Tools) (Output, error) {
		check(t, tools.BeginExternal())
		defer tools.BindSession(t.Context(), in, func(*Tools) error { return nil })()
		_, err := s.ClaimTask(TaskClaim{RunID: in.RunID})
		check(t, err)
		_, err = tools.Execute(t.Context(), "invoice", map[string]any{"id": 1})
		return Output{}, err
	}}
	ok, err := s.Step(t.Context(), host, func(context.Context, Operation) (string, error) { return "", errors.New("lost receipt") })
	if !ok || !errors.Is(err, ErrUnknown) {
		t.Fatal(ok, err)
	}
	v := currentTask(t, s, "blocked")
	if _, err = s.ActTask(v.ID, "reopen", TaskAction{Version: v.Version}); err == nil {
		t.Fatal("repeat before reconciliation")
	}
	ops, err := s.Operations()
	check(t, err)
	check(t, s.Reconcile(ops[0].ID, "verified"))
	_, err = s.ActTask(v.ID, "reopen", TaskAction{Version: v.Version})
	check(t, err)
	currentTask(t, s, "todo")
}
func TestTaskAnswerSnapshotAndDismiss(t *testing.T) {
	s, _ := taskFixture(t)
	r, close := leaseTask(t, s)
	card, err := s.PostQuestion(QuestionInput{Ask: askCard(), RunID: r.ID})
	check(t, err)
	close()
	if card.TaskID != currentTask(t, s, "waiting").ID {
		t.Fatal(card)
	}
	check(t, s.Control("pause"))
	data, err := s.Export()
	check(t, err)
	dest, err := Import(t.TempDir(), data)
	check(t, err)
	defer dest.Close()
	dest.EnableWork(true)
	check(t, dest.Control("activate"))
	for range 2 {
		_, err = dest.Answer(card.ID, reply(card, "goods"))
		check(t, err)
	}
	currentTask(t, dest, "todo")
	check(t, dest.Control("resume"))
	_, e, _, err := dest.claimFor("codex", time.Minute, taskHost{}.Agents())
	check(t, err)
	if e.Type != "task.pick" || e.Payload["answers"] == nil || e.Payload["question_id"] != card.ID {
		t.Fatal(e)
	}
	check(t, s.Dismiss(card.ID, "manual"))
	currentTask(t, s, "blocked")
}
func TestImplicitLegacyWorkProgress(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	_, err := s.StartWork(spec("legacy"))
	check(t, err)
	step(t, s, send)
	if workExecGet(t, s, "legacy").State != "ready" {
		t.Fatal("plain reply completed work")
	}
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		return Output{Outcome: "silent"}, tools.Write(in.Work.Output, "approved")
	})
	if workExecGet(t, s, "legacy").State != "completed" {
		t.Fatal("missing implicit acceptance")
	}
}
