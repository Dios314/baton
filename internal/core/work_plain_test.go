package core

import (
	"errors"
	"testing"
)

func TestWorkPlainSubmitReplay(t *testing.T) {
	for _, a := range []RunAction{{Action: "send", Message: "delivered"}, {Action: "silent"}} {
		t.Run(a.Action, func(t *testing.T) {
			s, _ := testStore(t)
			s.EnableWork(true)
			w, err := s.StartWork(spec("legacy"))
			check(t, err)
			var run Run
			scans := 0
			step(t, s, func(in Turn, tools *Tools) (Output, error) {
				check(t, tools.BeginExternal())
				defer tools.BindSession(t.Context(), in, func(tmp *Tools) error {
					scans++
					return tmp.Write(w.Output, "report approved")
				})()
				for range 2 {
					run, err = s.Submit(in.RunID, a)
					check(t, err)
					if run.ID != in.RunID || run.State != "completed" || run.Outcome != a.Action || run.ActionHash != fingerprint(a) {
						t.Fatal(run)
					}
				}
				return Output{Outcome: "send", Message: "late"}, errors.New("late provider failure")
			})
			check(t, s.Close())
			reopened, err := Open(s.dir)
			check(t, err)
			defer reopened.Close()
			again, err := reopened.Submit(run.ID, a)
			check(t, err)
			if again.ID != run.ID || again.ActionHash != run.ActionHash || scans != 1 {
				t.Fatal(again, scans)
			}
			if _, err := reopened.Submit(run.ID, RunAction{Action: "send", Message: "changed"}); !errors.Is(err, ErrConflict) {
				t.Fatal(err)
			}
			doc, body, err := reopened.File(w.Output)
			check(t, err)
			got := workExecGet(t, reopened, w.ID)
			events := workExecEvents(t, reopened, w.ID)
			if body != "report approved" || doc.Source != run.ID || got.Evidence != doc.SHA || got.State != "completed" || got.Version != 1 ||
				len(events) != 1 || events[0].State != "consumed" || events[0].LastRun != run.ID {
				t.Fatal(doc, got, events)
			}
			msgs, err := reopened.Messages()
			check(t, err)
			want := 1 // work acceptance notice
			if a.Action == "send" {
				want++
				msg, err := get[Message](reopened.db, "message", "msg-"+run.EventID)
				check(t, err)
				if msg.Text != a.Message {
					t.Fatal(msg)
				}
			}
			if len(msgs) != want || msgs[0].ID != "work-"+w.ID {
				t.Fatal(msgs)
			}
		})
	}
}

func TestWorkPlainRequiresCurrentOutput(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	sp := spec("legacy")
	sp.MaxSteps = 5
	w, err := s.StartWork(sp)
	check(t, err)
	for i, tc := range []struct {
		action      RunAction
		body, state string
	}{
		{RunAction{Action: "send", Message: "approved"}, "", "ready"},
		{RunAction{Action: "silent"}, "draft", "ready"},
		{RunAction{Action: "checkpoint", Summary: "review"}, "approved", "ready"},
		{RunAction{Action: "send", Message: "approved"}, "", "ready"},
		{RunAction{Action: "complete", Summary: "confirmed"}, "", "completed"},
	} {
		step(t, s, func(in Turn, tools *Tools) (Output, error) {
			check(t, tools.BeginExternal())
			defer tools.BindSession(t.Context(), in, func(tmp *Tools) error {
				if tc.body == "" {
					return nil
				}
				return tmp.Write(w.Output, tc.body)
			})()
			_, err := s.Submit(in.RunID, tc.action)
			return Output{}, err
		})
		got := workExecGet(t, s, w.ID)
		if got.State != tc.state || got.Version != i+1 {
			t.Fatalf("step %d: %+v", i+1, got)
		}
	}
}

func TestWorkPlainActionValidation(t *testing.T) {
	card := askCard()
	work := Turn{Work: &Work{}}
	for _, a := range []RunAction{
		{}, {Action: "unknown"}, {Action: "send"}, {Action: "send", Message: " \t"},
		{Action: "send", Message: "ok", Summary: "extra"},
		{Action: "silent", Message: " "}, {Action: "silent", Summary: "extra"},
		{Action: "silent", Request: &card}, {Action: "send", Message: "ok", TaskID: "other"},
		{Action: "checkpoint"}, {Action: "complete", Summary: " "}, {Action: "ask"},
	} {
		if _, err := a.output(work); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: %v", a, err)
		}
	}
	for _, a := range []RunAction{{Action: "send", Message: "ok"}, {Action: "silent"}} {
		for _, in := range []Turn{{}, work} {
			out, err := a.output(in)
			check(t, err)
			if out.Outcome != a.Action || out.Message != a.Message || out.Point != nil {
				t.Fatal(out)
			}
		}
		for _, in := range []Turn{{Task: &Task{Status: "running"}}, {Script: &ScriptTurn{}}} {
			if _, err := a.output(in); !errors.Is(err, ErrInvalid) {
				t.Fatalf("%+v: %v", a, err)
			}
		}
	}
}

func TestWorkPlainFailedCollectionThenAsk(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	w, err := s.StartWork(spec("legacy"))
	check(t, err)
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		check(t, tools.BeginExternal())
		first := true
		defer tools.BindSession(t.Context(), in, func(tmp *Tools) error {
			if first {
				first = false
				check(t, tmp.Write(w.Output, "approved"))
				return ErrInvalid
			}
			return nil
		})()
		if _, err := s.Submit(in.RunID, RunAction{Action: "send", Message: "done"}); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		msgs, err := s.Messages()
		check(t, err)
		run, err := s.Run(in.RunID)
		check(t, err)
		if first || len(msgs) != 0 || run.State != "running" || run.ActionHash != "" {
			t.Fatal(first, msgs, run)
		}
		card := askCard()
		_, err = s.Submit(in.RunID, RunAction{Action: "ask", Request: &card})
		return Output{}, err
	})
	got := workExecGet(t, s, w.ID)
	if got.State != "waiting_human" || got.Question == "" || got.Version != 0 || got.Evidence != "" {
		t.Fatal(got)
	}
	if _, _, err := s.File(w.Output); !errors.Is(err, ErrMissing) {
		t.Fatal("failed submission leaked output", err)
	}
}

func TestWorkPlainDoesNotResumeFailedRun(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	w, err := s.StartWork(spec("legacy"))
	check(t, err)
	var id string
	_, err = s.Step(t.Context(), agentFunc(func(in Turn, tools *Tools) (Output, error) {
		id = in.RunID
		check(t, tools.BeginExternal())
		return Output{}, invalid("work needs a checkpoint, completion or question")
	}), nil)
	if !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	check(t, s.Close())
	reopened, err := Open(s.dir)
	check(t, err)
	defer reopened.Close()
	reopened.EnableWork(true)
	if _, err = reopened.Submit(id, RunAction{Action: "silent"}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if ok, err := reopened.Step(t.Context(), agentFunc(send), nil); err != nil || ok {
		t.Fatalf("unexpected replay: %v, %v", ok, err)
	}
	if got := workExecGet(t, reopened, w.ID); got.State != "failed" || got.Version != 0 || got.FailedEvent == "" {
		t.Fatal(got)
	}
}
