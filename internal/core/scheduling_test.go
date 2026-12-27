package core

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"
)

type schedulingHost struct {
	calls []string
}

func (a *schedulingHost) Name() string { return "fixture" }
func (a *schedulingHost) Run(_ context.Context, turn Turn, tools *Tools) (Output, error) {
	a.calls = append(a.calls, turn.Event.Key)
	return send(turn, tools)
}
func (a *schedulingHost) RunWakeCheck(context.Context, Script, []Document, func(Document) (string, error)) (string, error) {
	a.calls = append(a.calls, "probe")
	return "{\"state\":\"false\"}", nil
}

func TestSchedulingBothQueuesStayBusy(t *testing.T) {
	s, now, w := newWakeProbe(t, 10, 5)
	for _, k := range []string{"first", "second", "third", "fourth"} {
		push(t, s, "thread", k)
	}
	host := &schedulingHost{}
	// Even if a check is due again at every scheduling boundary, the event
	// queue must keep moving. Conversely, it cannot starve checks.
	for range 6 {
		worked, err := s.Step(t.Context(), host, nil)
		check(t, err)
		if !worked {
			t.Fatal("idle with backlog")
		}
		*now = now.Add(6 * time.Second)
	}
	if !slices.Equal(host.calls, []string{"probe", "first", "probe", "second", "probe", "third"}) {
		t.Fatal(host.calls)
	}
	rule, err := s.Wakeup(w.Key)
	check(t, err)
	if rule.CheckState != "false" || rule.Fires != 0 {
		t.Fatal(rule)
	}
}

func TestSchedulingSingleQueueAndPause(t *testing.T) {
	s, now, w := newWakeProbe(t, 10, 5)
	// The earliest due check wins. If the other queue is empty, more due
	// checks should start immediately, without waiting for a timer tick.
	w.Key = "oldest"
	w.CheckDueMS = now.Add(-time.Minute).UnixMilli()
	check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "wakeup", w.Key, w) }))
	host := &schedulingHost{}
	run := func(want bool) {
		t.Helper()
		worked, err := s.Step(t.Context(), host, nil)
		check(t, err)
		if worked != want {
			t.Fatalf("worked %v want %v", worked, want)
		}
	}
	check(t, s.Control("pause"))
	run(false)
	check(t, s.Control("resume"))
	run(true)
	first, err := s.Wakeup("oldest")
	check(t, err)
	if first.CheckedAt == nil {
		t.Fatal(first)
	}
	run(true)
	run(false)
	push(t, s, "a", "one")
	push(t, s, "b", "two")
	run(true)
	run(true)
	run(false)
	if !slices.Equal(host.calls, []string{"probe", "probe", "one", "two"}) {
		t.Fatal(host.calls)
	}
}
