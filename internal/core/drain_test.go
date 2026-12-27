package core

import (
	"context"
	"testing"
	"time"
)

func TestDrainCountsSubmitThroughCLIExit(t *testing.T) {
	s, _ := testStore(t)
	other, _ := testStore(t)
	gate := new(DrainGate)
	s.UseDrainGate(gate)
	other.UseDrainGate(gate)
	push(t, s, "main", "run")
	next := push(t, other, "main", "queued")
	var id string
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		id = in.RunID
		check(t, tools.BeginExternal())
		unbind := tools.BindSession(t.Context(), in, func(*Tools) error { return nil })
		defer unbind()
		busy := DrainStatus{Draining: true, Active: 1}
		if got := gate.SetDraining(true); got != busy {
			t.Fatal(got)
		}
		if _, err := s.Context("main", id); err != nil {
			t.Fatal(err)
		}
		_, err := s.Submit(id, RunAction{Action: "send", Message: "saved"})
		check(t, err)
		info, err := s.Info()
		check(t, err)
		if info.Owner != "" || gate.Status() != busy {
			t.Fatalf("lease released early must not finish drain: %+v %+v", info, gate.Status())
		}
		if ok, err := other.Step(t.Context(), agentFunc(send), nil); err != nil || ok {
			t.Fatal("claimed during drain", ok, err)
		}
		return Output{Tokens: 13}, nil
	})
	if got := gate.Status(); got != (DrainStatus{Draining: true, Drained: true}) {
		t.Fatal(got)
	}
	run, err := s.Run(id)
	check(t, err)
	if run.State != "completed" || run.Tokens != 13 {
		t.Fatal(run)
	}
	ev, err := other.Event(next.ID)
	check(t, err)
	if ev.State != "pending" || ev.Attempts != 0 {
		t.Fatal(ev)
	}
	if got := gate.SetDraining(false); got != (DrainStatus{}) {
		t.Fatal(got)
	}
	step(t, other, send)
}

func TestDrainIncludesWakeCheck(t *testing.T) {
	s, _, rule := newWakeProbe(t, 10, 5)
	gate := new(DrainGate)
	s.UseDrainGate(gate)
	gate.SetDraining(true)
	runner := wakeProbeFunc(func(ctx context.Context, _ Script, _ []Document, _ func(Document) (string, error)) (string, error) {
		if st := gate.SetDraining(true); st.Active != 1 || st.Drained {
			t.Fatal(st)
		}
		return `{"state":"false"}`, ctx.Err()
	})
	if worked, err := s.Step(t.Context(), runner, nil); err != nil || worked {
		t.Fatal("started check during drain", worked, err)
	}
	gate.SetDraining(false)
	if worked, err := s.Step(t.Context(), runner, nil); err != nil || !worked {
		t.Fatal(worked, err)
	}
	got, err := s.Wakeup(rule.Key)
	check(t, err)
	if got.CheckState != "false" || !gate.Status().Drained {
		t.Fatal(got, gate.Status())
	}
}

func TestDrainWaitsForDeliveryAndPreservesOutbox(t *testing.T) {
	s, _ := testStore(t)
	for _, key := range []string{"first", "second"} {
		push(t, s, "main", key)
		step(t, s, send)
	}
	gate := new(DrainGate)
	s.UseDrainGate(gate)
	started, release := make(chan struct{}), make(chan struct{})
	sink := func(ctx context.Context, m Message) (string, error) {
		if m.Text == "first" {
			close(started)
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-release:
			}
		}
		return "received", nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Serve(ctx, agentFunc(send), nil, sink)
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("delivery did not start")
	}
	if st := gate.SetDraining(true); st.Drained || st.Active < 1 {
		t.Fatal(st)
	}
	close(release)
	for until := time.Now().Add(3 * time.Second); !gate.Status().Drained; time.Sleep(time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("delivery never finished")
		}
	}
	ms, err := s.Messages()
	check(t, err)
	if len(ms) != 2 || ms[0].State != "pending" || ms[0].Attempts != 0 || ms[1].Receipt != "received" {
		t.Fatal(ms)
	}
	gate.SetDraining(false)
	for until := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		ms, err = s.Messages()
		check(t, err)
		if ms[0].Receipt == "received" && ms[0].Attempts == 1 {
			break
		}
		if time.Now().After(until) {
			t.Fatal(ms)
		}
	}
}
