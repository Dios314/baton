package core

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// A real Serve loop, clock advanced via atomic rather than sleeping on
// wall-clock deadlines. Both the model and channel can block on network I/O.
func TestServeIndependentSchedulingAndDelivery(t *testing.T) {
	s, _ := testStore(t)
	var seconds atomic.Int64
	base := time.Now().UTC()
	s.now = func() time.Time { return base.Add(time.Duration(seconds.Load()) * time.Second) }
	ctx, cancel := context.WithCancel(t.Context())
	started, release := make(chan struct{}), make(chan struct{})
	blocked, finish := make(chan struct{}), make(chan struct{})
	reminder, handled := make(chan struct{}, 1), make(chan struct{}, 1)
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	push(t, s, "qa", "ask")
	step(t, s, func(_ Turn, _ *Tools) (Output, error) {
		q := askCard()
		due, expires := base.Add(10*time.Second), base.Add(30*time.Second)
		q.RemindAt, q.Expires = &due, &expires
		return Output{Outcome: "ask", Request: &q}, nil
	})
	_, err := s.SetTimer("other", Schedule{Key: "later", Due: base.Add(5 * time.Second), Instruction: "follow up"})
	check(t, err)
	push(t, s, "slow", "model")
	a := agentFunc(func(in Turn, _ *Tools) (Output, error) {
		switch in.Event.Thread {
		case "slow":
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
		case "other":
			handled <- struct{}{}
		}
		return Output{Outcome: "send", Message: in.Event.Thread}, nil
	})
	sink := func(ctx context.Context, m Message) (string, error) {
		if m.Kind == "reminder" {
			reminder <- struct{}{}
		}
		if m.Thread == "slow" {
			close(blocked)
			select {
			case <-finish:
			case <-ctx.Done():
			}
		}
		return "receipt", nil
	}
	go func() { defer close(done); s.Serve(ctx, a, nil, sink) }()
	wait := func(c <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-c:
		case <-time.After(3 * time.Second):
			t.Fatal(what)
		}
	}
	wait(started, "model did not start")
	seconds.Store(12)
	wait(reminder, "reminder delivery blocked by slow model")
	st, err := s.Status()
	check(t, err)
	if st.Pending != 1 || st.Owner == "" {
		t.Fatalf("expected one due event queued behind the active lease, got %+v", st)
	}
	seconds.Store(35)
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		qs, err := s.Questions()
		check(t, err)
		if qs[0].State == "expired" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("busy inference prevented expiry")
		}
	}
	close(release)
	wait(blocked, "delivery did not start")
	wait(handled, "due event blocked by slow delivery")
	push(t, s, "fresh", "input")
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		tr, err := s.Thread("fresh")
		check(t, err)
		if len(tr.Events) == 1 && tr.Events[0].State == "consumed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("new event blocked by sink")
		}
	}
	close(finish)
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		ms, err := s.Messages()
		check(t, err)
		n := 0
		for _, m := range ms {
			if m.State == "delivered" {
				n++
			}
		}
		if n == 5 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("delivery did not drain once per message: %v", ms)
		}
	}
}

func TestOutboxRechecksExpirationAndRequiresReceipt(t *testing.T) {
	s, now := testStore(t)
	push(t, s, "a", "ask")
	step(t, s, func(_ Turn, _ *Tools) (Output, error) {
		q := askCard()
		expires := now.Add(time.Minute)
		q.Expires = &expires
		return Output{Outcome: "ask", Request: &q}, nil
	})
	// No intervening worker scan. The question is still stored as open.
	*now = now.Add(time.Minute)
	called := 0
	sink := func(context.Context, Message) (string, error) { called++; return "", nil }
	_, err := s.Deliver(t.Context(), sink)
	check(t, err)
	if called != 0 {
		t.Fatal("expired question sent")
	}
	push(t, s, "b", "send")
	step(t, s, send)
	for range 2 {
		_, err = s.Deliver(t.Context(), sink)
		check(t, err)
		*now = now.Add(time.Minute)
	}
	ms, err := s.Messages()
	check(t, err)
	if called != 1 || len(ms) != 2 || ms[0].State != "unknown" || ms[1].State != "suppressed" {
		t.Fatalf("unexpected deliveries %d: %v", called, ms)
	}
}

// Simulate a process stopping between the remote commit and local receipt.
func TestCrashQuarantinesUnconfirmedWriteBeforeModelRetry(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	_, err := s.StartWork(spec("order"))
	check(t, err)
	_, e, run, err := s.claimFor("before-crash", Lease, nil)
	check(t, err)
	op := Operation{ID: "lost-receipt", Thread: e.Thread, Key: "place-order", RunID: run.ID, State: "started"}
	check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "operation", op.ID, op) }))
	check(t, s.Close())
	recovered, err := Open(s.dir)
	check(t, err)
	defer recovered.Close()
	recovered.EnableWork(true)
	calls := 0
	worked, err := recovered.Step(t.Context(), agentFunc(func(in Turn, t *Tools) (Output, error) { calls++; return send(in, t) }), nil)
	check(t, err)
	if worked || calls != 0 {
		t.Fatal("restarted an event before checking its external write")
	}
	items, err := recovered.Works()
	check(t, err)
	if len(items) != 1 || items[0].State != "failed" {
		t.Fatalf("work incorrectly marked ready: %+v", items)
	}
	if !errors.Is(recovered.Retry(e.ID), ErrConflict) {
		t.Fatal("manual retry should require reconciliation")
	}
	push(t, recovered, "unrelated", "safe")
	step(t, recovered, send)
	check(t, recovered.Reconcile(op.ID, "observed-success"))
	check(t, recovered.Retry(e.ID))
	step(t, recovered, func(in Turn, tools *Tools) (Output, error) {
		if in.Work == nil || in.Work.ID != "order" || len(in.Thread.Operations) != 1 || in.Thread.Operations[0].Receipt != "observed-success" {
			t.Fatal("lost receipt or work context")
		}
		return checkpoint(true), tools.Write(in.Work.Output, "approved")
	})
	items, err = recovered.Works()
	check(t, err)
	if items[0].State != "completed" {
		t.Fatalf("work did not resume: %+v", items)
	}
}

func TestInterruptedExternalRunRequiresExplicitRetry(t *testing.T) {
	s, _ := testStore(t)
	entry := push(t, s, "main", "native-tools")
	_, _, run, err := s.claimFor("codex", Lease, nil)
	check(t, err)
	check(t, (&Tools{s: s, token: run}).BeginExternal())
	// Simulate a process crash after launch, before storing any output.
	check(t, s.Close())
	restarted, err := Open(s.dir)
	check(t, err)
	defer restarted.Close()
	if ok, err := restarted.Step(t.Context(), agentFunc(send), nil); err != nil || ok {
		t.Fatalf("unexpected replay: %v, %v", ok, err)
	}
	st, err := restarted.Status()
	check(t, err)
	interrupted, err := restarted.Run(run.ID)
	check(t, err)
	if st.Failed != 1 || st.Owner != "" || st.Pending != 0 || !interrupted.External || interrupted.State != "interrupted" {
		t.Fatalf("lost interruption state: %+v %+v", st, interrupted)
	}
	check(t, restarted.Retry(entry.ID))
	step(t, restarted, send)
	if !errors.Is(restarted.Retry(entry.ID), ErrConflict) {
		t.Fatal("replayed a completed event")
	}
}

func TestUnconfirmedToolBlocksOnlyItsEvent(t *testing.T) {
	s, _ := testStore(t)
	entry := push(t, s, "orders", "write")
	calls := 0
	conn := func(context.Context, Operation) (string, error) { calls++; return " ", nil }
	a := agentFunc(func(in Turn, tools *Tools) (Output, error) {
		receipt, err := tools.Execute(t.Context(), "send", map[string]any{"item": "T42"})
		return Output{Outcome: "send", Message: receipt}, err
	})
	_, err := s.Step(t.Context(), a, conn)
	if !errors.Is(err, ErrUnknown) {
		t.Fatalf("missing receipt treated as success: %v", err)
	}
	if err = s.Retry(entry.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("unsafe retry allowed: %v", err)
	}
	ops, err := s.Operations()
	check(t, err)
	check(t, s.Reconcile(ops[0].ID, "observed"))
	check(t, s.Retry(entry.ID))
	_, err = s.Step(t.Context(), a, conn)
	check(t, err)
	if calls != 1 {
		t.Fatal("repeated external operation")
	}
}
