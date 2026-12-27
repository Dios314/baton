package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type agentFunc func(Turn, *Tools) (Output, error)

func (a agentFunc) Name() string                                             { return "fixture" }
func (a agentFunc) Run(_ context.Context, in Turn, t *Tools) (Output, error) { return a(in, t) }
func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func testStore(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	s, e := New(t.TempDir(), "sample", "Testing", "goals", "Asia/Shanghai")
	check(t, e)
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	t.Cleanup(func() { s.Close() })
	return s, &now
}
func input(thread, key string) Event {
	return Event{Thread: thread, Source: "web", Key: key, Type: "user.message", Payload: map[string]any{"text": key}}
}
func push(t *testing.T, s *Store, thread, key string) Entry {
	t.Helper()
	v, err := s.Enqueue(input(thread, key))
	check(t, err)
	return v
}
func step(t *testing.T, s *Store, a agentFunc) {
	t.Helper()
	ok, e := s.Step(t.Context(), a, nil)
	check(t, e)
	if !ok {
		t.Fatal("expected event")
	}
}
func send(in Turn, tools *Tools) (Output, error) {
	return Output{Outcome: "send", Message: in.Event.Key}, nil
}
func askCard() Ask {
	return Ask{
		Key: "amount", Context: "请选择口径", Resume: Resume{Work: "work/quote.json", Step: "compare"},
		Items: []Item{{ID: "basis", Title: "对比口径", Type: "single", Required: true, Options: []Option{{ID: "landed", Label: "含运费", Recommended: true}, {ID: "goods", Label: "只计货款"}}}},
	}
}
func askAgent(_ Turn, t *Tools) (Output, error) {
	a := askCard()
	return Output{Outcome: "ask", Request: &a}, nil
}
func reply(q Question, id string) Answer {
	return Answer{QuestionID: q.ID, Rev: 1, Choices: []Choice{{ID: "basis", Selected: []string{id}}}}
}

func TestA01A02IdleDedupeAndColdScan(t *testing.T) {
	s, now := testStore(t)
	_, e := s.SetTimer("a", Schedule{Key: "future", Due: now.Add(time.Hour), Instruction: "check"})
	check(t, e)
	calls := 0
	a := agentFunc(func(in Turn, t *Tools) (Output, error) { calls++; return send(in, t) })
	ok, e := s.Step(t.Context(), a, nil)
	check(t, e)
	if ok || calls != 0 {
		t.Fatal("idle model call")
	}
	for range 100 {
		push(t, s, "a", "key")
	}
	dupe := input("a", "key")
	dupe.Payload["text"] = "changed"
	if _, err := s.Enqueue(dupe); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	check(t, s.Close())
	s, e = Open(s.dir)
	check(t, e)
	defer s.Close()
	s.now = func() time.Time { return *now }
	step(t, s, a)
	ev, e := s.Events()
	check(t, e)
	if len(ev) != 1 || ev[0].State != "consumed" || calls != 1 {
		t.Fatal(ev)
	}
}

func TestA03A04ThreadOrderLeaseFencingAndPause(t *testing.T) {
	s, now := testStore(t)
	push(t, s, "a", "first")
	push(t, s, "a", "second")
	push(t, s, "b", "last")
	_, entry, old, e := s.claimFor("stale", Lease, nil)
	check(t, e)
	ok, e := s.Step(t.Context(), agentFunc(send), nil)
	check(t, e)
	if ok {
		t.Fatal("two writers")
	}
	*now = now.Add(Lease)
	step(t, s, send)
	e = s.finish(&Tools{s: s, token: old}, entry, Output{Outcome: "send", Message: "wrong"})
	if !errors.Is(e, ErrFenced) {
		t.Fatal(e)
	}
	check(t, s.Control("pause"))
	push(t, s, "b", "paused")
	ok, e = s.Step(t.Context(), agentFunc(send), nil)
	check(t, e)
	if ok {
		t.Fatal("paused")
	}
	check(t, s.Control("resume"))
	for range 3 {
		step(t, s, send)
	}
	msgs, e := s.Messages()
	check(t, e)
	if len(msgs) != 4 || msgs[0].Text != "paused" || msgs[1].Thread != "b" || msgs[2].Text != "second" || msgs[3].Text != "first" {
		t.Fatal(msgs)
	}
}
func TestA05A06Timers(t *testing.T) {
	s, now := testStore(t)
	for i, period := range []int64{0, 3600} {
		_, e := s.SetTimer("a", Schedule{Key: fmt.Sprintf("tm-%d", i), Due: *now, Every: period, Instruction: "check"})
		check(t, e)
	}
	*now = now.Add(5 * time.Hour)
	_, _, _, e := s.claimFor("crash", Lease, nil)
	check(t, e)
	check(t, s.Close())
	s, e = Open(s.dir)
	check(t, e)
	defer s.Close()
	s.now = func() time.Time { return *now }
	check(t, s.Cancel("tm-0", 1))
	step(t, s, send)
	timers, e := s.Timers()
	check(t, e)
	if len(timers) != 2 || timers[1].State != "armed" || !timers[1].Due.Equal(now.Add(time.Hour)) {
		t.Fatal(timers)
	}
	check(t, s.Cancel("tm-1", 1))
	_, e = s.Deliver(t.Context(), nil)
	check(t, e)
	msgs, e := s.Messages()
	check(t, e)
	ev, e := s.Events()
	check(t, e)
	if len(msgs) != 1 || msgs[0].State != "suppressed" || len(ev) != 2 || ev[1].State != "suppressed" {
		t.Fatal(msgs, ev)
	}
	_, e = s.SetTimer("a", Schedule{Key: "conditional", Due: *now, Instruction: "if no reply", CancelOn: "mail.received"})
	check(t, e)
	m := input("a", "mail")
	m.Type = "mail.received"
	_, e = s.Enqueue(m)
	check(t, e)
	step(t, s, send)
	timers, e = s.Timers()
	check(t, e)
	for _, tm := range timers {
		if tm.State != "cancelled" {
			t.Fatal(tm)
		}
	}
}
func TestCalendarDST(t *testing.T) {
	for _, c := range []struct{ at, hhmm, want string }{
		{"2026-03-08T01:00:00Z", "02:30", "2026-03-08T07:00:00Z"},
		{"2026-11-01T00:00:00Z", "01:30", "2026-11-01T05:30:00Z"},
		{"2026-11-01T05:31:00Z", "01:30", "2026-11-02T06:30:00Z"},
	} {
		at, e := time.Parse(time.RFC3339, c.at)
		check(t, e)
		if got := nextDay(at, c.hhmm, "America/New_York").Format(time.RFC3339); got != c.want {
			t.Fatal(got)
		}
	}
}
func TestA07A09A10AskAcrossRestart(t *testing.T) {
	s, _ := testStore(t)
	note := "remember"
	check(t, s.Edit("memory/cost.md", &note, 1))
	push(t, s, "a", "quote")
	step(t, s, askAgent)
	push(t, s, "b", "independent")
	step(t, s, send)
	thread, e := s.Thread("a")
	check(t, e)
	if thread.State != "waiting_human" || len(thread.Questions) != 1 {
		t.Fatal(thread)
	}
	q := thread.Questions[0]
	check(t, s.Close())
	s, e = Open(s.dir)
	check(t, e)
	defer s.Close()
	var wg sync.WaitGroup
	results := make(chan string, 15)
	for range 15 {
		wg.Go(func() {
			r, e := s.Answer(q.ID, reply(q, "goods"))
			if e != nil {
				t.Error(e)
			}
			results <- r.ID
		})
	}
	wg.Wait()
	close(results)
	first := <-results
	for id := range results {
		if id != first {
			t.Fatal("different receipts")
		}
	}
	if _, e = s.Answer(q.ID, reply(q, "landed")); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		if in.Event.Type != "question.answered" || in.Context["memory/cost.md"] != "remember" || in.Context["goal.md"] != "goals" || in.Context[q.Request.Resume.Work] == "" || in.Thread.Questions[0].Reply.Choices[0].Selected[0] != "goods" {
			t.Fatal(in)
		}
		return Output{Outcome: "send", Message: "8800"}, tools.Write("artifacts/comparison.csv", "8800")
	})
	runs, e := s.Runs()
	check(t, e)
	if len(runs) != 3 {
		t.Fatal(runs)
	}
	_, b, e := s.File("artifacts/comparison.csv")
	check(t, e)
	if b != "8800" {
		t.Fatal(b)
	}
}
func TestA11InvalidAndSuperseded(t *testing.T) {
	s, _ := testStore(t)
	push(t, s, "a", "quote")
	step(t, s, askAgent)
	qs, e := s.Questions()
	check(t, e)
	q := qs[0]
	for _, a := range []Answer{{q.ID, 1, []Choice{}}, reply(q, "bad"), {q.ID, 2, reply(q, "goods").Choices}, {q.ID, 1, []Choice{{ID: "basis", Text: "  "}}}} {
		if _, e = s.Answer(q.ID, a); e == nil {
			t.Fatal(a)
		}
	}
	info, e := s.Info()
	check(t, e)
	value := "changed"
	check(t, s.Edit(q.Request.Resume.Work, &value, info.Revision))
	if _, e = s.Answer(q.ID, reply(q, "goods")); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	push(t, s, "b", "new")
	step(t, s, askAgent)
	qs, e = s.Questions()
	check(t, e)
	check(t, s.Dismiss(qs[0].ID, "close"))
	if _, e = s.Answer(qs[0].ID, reply(qs[0], "goods")); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	a := Ask{Items: []Item{{ID: "free", Type: "text", Required: true}, {ID: "many", Type: "multiple", Required: true, Options: []Option{{ID: "1"}, {ID: "2"}}}}}
	check(t, a.check(Answer{Choices: []Choice{{ID: "free", Text: "OK"}, {ID: "many", Selected: []string{"1", "2"}}}}))
}
func TestA08A12Operations(t *testing.T) {
	s, _ := testStore(t)
	calls := 0
	conn := func(_ context.Context, op Operation) (string, error) {
		calls++
		if op.Key == "unclear" {
			return "", errors.New("connection lost")
		}
		return "receipt", nil
	}
	a := agentFunc(func(in Turn, tools *Tools) (Output, error) {
		key := "once"
		if strings.HasPrefix(in.Event.Key, "unknown") {
			key = "unclear"
		}
		r, err := tools.Execute(t.Context(), key, map[string]any{"text": "ok"})
		return Output{Outcome: "send", Message: r}, err
	})
	for _, k := range []string{"one", "two", "unknown1", "unknown2"} {
		push(t, s, "a", k)
		_, err := s.Step(t.Context(), a, conn)
		if strings.HasPrefix(k, "unknown") {
			if !errors.Is(err, ErrUnknown) {
				t.Fatal(err)
			}
		} else {
			check(t, err)
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
	ops, e := s.Operations()
	check(t, e)
	if ops[0].State != "unknown" {
		t.Fatal(ops)
	}
	check(t, s.transaction(func(tx *sql.Tx) error { op := ops[0]; op.State = "started"; return put(tx, "operation", op.ID, op) }))
	check(t, s.Close())
	s, e = Open(s.dir)
	check(t, e)
	defer s.Close()
	ops, e = s.Operations()
	check(t, e)
	if ops[0].State != "unknown" {
		t.Fatal(ops)
	}
	check(t, s.Reconcile(ops[0].ID, "observed"))
}
func TestA13DeliveryIndependent(t *testing.T) {
	s, now := testStore(t)
	push(t, s, "a", "message")
	step(t, s, send)
	calls := 0
	sink := func(context.Context, Message) (string, error) {
		calls++
		if calls == 1 {
			return "", errors.New("offline")
		}
		return "ok", nil
	}
	for range 3 {
		_, e := s.Deliver(t.Context(), sink)
		check(t, e)
		*now = now.Add(time.Minute)
	}
	runs, e := s.Runs()
	check(t, e)
	msgs, e := s.Messages()
	check(t, e)
	if calls != 2 || len(runs) != 1 || msgs[0].Receipt != "ok" {
		t.Fatal(calls, runs, msgs)
	}
}
func TestVersionAndPath(t *testing.T) {
	s, _ := testStore(t)
	text := "test"
	if err := s.Edit("memory/../secrets", &text, 1); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := s.Edit("memory/t.md", &text, 3); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	check(t, s.Edit("memory/t.md", &text, 1))
	check(t, s.Edit("memory/t.md", nil, 2))
	if _, err := os.Stat(filepath.Join(s.dir, "memory", "t.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := Open(s.dir); err == nil {
		t.Fatal("second writer accepted")
	}
}

func TestReplyDuringModelAndLatestProjectRevision(t *testing.T) {
	s, now := testStore(t)
	push(t, s, "a", "start")
	step(t, s, func(_ Turn, tools *Tools) (Output, error) {
		mail := input("a", "reply")
		mail.Type = "mail.received"
		_, err := s.Enqueue(mail)
		check(t, err)
		return Output{Outcome: "silent"}, tools.Follow(Schedule{Key: "watch", Due: now.Add(time.Hour), Instruction: "check", CancelOn: "mail.received"})
	})
	ts, err := s.Timers()
	check(t, err)
	if len(ts) != 0 {
		t.Fatal("stale follow-up", ts)
	}
	data, err := os.ReadFile(filepath.Join(s.dir, "project.json"))
	check(t, err)
	if !strings.Contains(string(data), `"revision": 2`) {
		t.Fatal("stale project.json")
	}
}
func TestQuestionExpiryAndReminder(t *testing.T) {
	s, now := testStore(t)
	push(t, s, "q", "x")
	step(t, s, func(_ Turn, tools *Tools) (Output, error) {
		a := askCard()
		exp := now.Add(2 * time.Minute)
		due := now.Add(time.Minute)
		a.RemindAt = &due
		a.Expires = &exp
		return Output{Outcome: "ask", Request: &a}, nil
	})
	for range 2 {
		*now = now.Add(time.Minute)
		ok, e := s.Step(t.Context(), agentFunc(send), nil)
		check(t, e)
		if ok {
			t.Fatal("unexpected run")
		}
	}
	qs, e := s.Questions()
	check(t, e)
	if qs[0].State != "expired" {
		t.Fatal(qs)
	}
	if _, e = s.Answer(qs[0].ID, reply(qs[0], "goods")); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	for range 2 {
		_, e = s.Deliver(t.Context(), nil)
		check(t, e)
	}
	msgs, e := s.Messages()
	check(t, e)
	if len(msgs) != 2 || msgs[0].Kind != "reminder" || msgs[0].State != "suppressed" || msgs[1].State != "suppressed" {
		t.Fatal(msgs)
	}
}
