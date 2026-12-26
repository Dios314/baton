package core

import (
	"errors"
	"testing"
)

func spec(id string) WorkSpec {
	return WorkSpec{ID: id, Thread: "long", Goal: "deliver", Output: "artifacts/result.md", Contains: "approved", MaxSteps: 4}
}
func checkpoint(done bool) Output {
	return Output{Outcome: "silent", Point: &Checkpoint{Summary: "claimed progress", Done: done}}
}
func TestA15WorkOptionalPriorityRecoveryAndAcceptance(t *testing.T) {
	s, _ := testStore(t)
	if _, e := s.StartWork(spec("job")); !errors.Is(e, ErrPaused) {
		t.Fatal(e)
	}
	s.EnableWork(true)
	for range 2 {
		_, e := s.StartWork(spec("job"))
		check(t, e)
	}
	push(t, s, "short", "first")
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		if in.Work != nil || in.Event.Thread != "short" {
			t.Fatal(in)
		}
		return send(in, tools)
	})
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		if in.Work == nil || in.Work.Version != 0 {
			t.Fatal(in)
		}
		return checkpoint(true), tools.Write(in.Work.Output, "draft")
	})
	ws, e := s.Works()
	check(t, e)
	if len(ws) != 1 || ws[0].State != "ready" || ws[0].Version != 1 {
		t.Fatal(ws)
	}
	check(t, s.Close())
	s, e = Open(s.dir)
	check(t, e)
	defer s.Close()
	ok, e := s.Step(t.Context(), agentFunc(send), nil)
	check(t, e)
	if ok {
		t.Fatal("ran while disabled")
	}
	push(t, s, "short", "another")
	step(t, s, send)
	s.EnableWork(true)
	step(t, s, askAgent)
	ws, e = s.Works()
	check(t, e)
	if ws[0].State != "waiting_human" {
		t.Fatal(ws)
	}
	qs, e := s.Questions()
	check(t, e)
	_, e = s.Answer(qs[0].ID, reply(qs[0], "goods"))
	check(t, e)
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		if in.Work == nil || in.Event.Type != "question.answered" || in.Work.Version != 1 {
			t.Fatal(in)
		}
		return checkpoint(true), tools.Write(in.Work.Output, "approved")
	})
	ws, e = s.Works()
	check(t, e)
	if ws[0].State != "completed" || ws[0].Evidence != digest([]byte("approved")) {
		t.Fatal(ws)
	}
	ok, e = s.Step(t.Context(), agentFunc(send), nil)
	check(t, e)
	if ok {
		t.Fatal("unexpected work")
	}
}
func TestWorkStops(t *testing.T) {
	for _, state := range []string{"budget_exhausted", "stalled", "cancelled", "blocked"} {
		t.Run(state, func(t *testing.T) {
			s, _ := testStore(t)
			s.EnableWork(true)
			sp := spec("job")
			if state == "budget_exhausted" {
				sp.MaxSteps = 1
			}
			w, e := s.StartWork(sp)
			check(t, e)
			switch state {
			case "cancelled":
				check(t, s.CancelWork(w.ID))
			case "blocked":
				step(t, s, askAgent)
				qs, e := s.Questions()
				check(t, e)
				check(t, s.Dismiss(qs[0].ID, "missing"))
			default:
				for range min(2, sp.MaxSteps) {
					step(t, s, func(in Turn, tools *Tools) (Output, error) { return checkpoint(false), nil })
				}
			}
			if ok, e := s.Step(t.Context(), agentFunc(send), nil); ok || e != nil {
				t.Fatalf("expected idle, got %t %v", ok, e)
			}
			ws, e := s.Works()
			check(t, e)
			if ws[0].State != state {
				t.Fatal(ws)
			}
		})
	}
}
