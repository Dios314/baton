package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSubmitConcurrentExitAndColdReplay(t *testing.T) {
	s, _ := testStore(t)
	push(t, s, "main", "first")
	action := RunAction{Action: "send", Message: "once"}
	var id string
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		id = in.RunID
		check(t, tools.BeginExternal())
		entered, release := make(chan struct{}), make(chan struct{})
		closeSession := tools.BindSession(t.Context(), in, func(tmp *Tools) error {
			close(entered)
			<-release
			return tmp.Write("artifacts/one", "saved")
		})
		active := s.session.active
		done := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := s.Submit(id, action)
				done <- err
			}()
		}
		<-entered
		closed := make(chan bool, 1)
		go func() { closed <- closeSession() }()
		<-active.Done()
		close(release)
		check(t, <-done)
		check(t, <-done)
		if !<-closed {
			t.Fatal("exit lost the committed action")
		}
		return Output{Session: "late", Tokens: 7, Message: "ignore"}, errors.New("provider failed after submit")
	})
	check(t, s.Close())
	reopened, err := Open(s.dir)
	check(t, err)
	defer reopened.Close()
	r, err := reopened.Submit(id, action)
	check(t, err)
	if r.State != "completed" || r.Session != "late" || r.Tokens != 7 || r.Error != "" {
		t.Fatal(r)
	}
	if _, err = reopened.Submit(id, RunAction{Action: "silent"}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err = reopened.Invoke(id, "late", map[string]any{}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	msgs, err := reopened.Messages()
	check(t, err)
	st, err := reopened.Status()
	check(t, err)
	if len(msgs) != 1 || msgs[0].Text != "once" || st.Revision != 2 {
		t.Fatal(msgs, st)
	}
}

func TestSessionExitCancelsConnectorAndRejectsLateActions(t *testing.T) {
	s, _ := testStore(t)
	push(t, s, "main", "call")
	started := make(chan struct{})
	conn := func(ctx context.Context, _ Operation) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, err := s.Step(ctx, agentFunc(func(in Turn, tools *Tools) (Output, error) {
		closeSession := tools.BindSession(ctx, in, nil)
		done := make(chan error, 1)
		go func() {
			_, err := s.Invoke(in.RunID, "call", map[string]any{})
			done <- err
		}()
		<-started
		if closeSession() || ctx.Err() != nil || !errors.Is(<-done, ErrUnknown) {
			t.Fatal("exit blocked on the connector or lost its failure")
		}
		if _, err := s.Submit(in.RunID, RunAction{Action: "silent"}); !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
		return Output{}, ErrUnknown
	}), conn)
	if !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	ops, err := s.Operations()
	check(t, err)
	if len(ops) != 1 || ops[0].State != "unknown" {
		t.Fatal(ops)
	}
}

func TestSessionWorkCardAndAcceptance(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	w, err := s.StartWork(spec("review"))
	check(t, err)
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		defer tools.BindSession(t.Context(), in, func(tmp *Tools) error {
			return tmp.Write(w.Output, "draft")
		})()
		for range 2 {
			_, err := s.Submit(in.RunID, RunAction{Action: "checkpoint", Summary: "draft"})
			check(t, err)
		}
		return Output{}, nil
	})
	var card Question
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		defer tools.BindSession(t.Context(), in, func(tmp *Tools) error {
			return tmp.Write(w.Output, "approved")
		})()
		if _, err := s.Submit(in.RunID, RunAction{Action: "silent"}); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		req := QuestionInput{Ask: askCard(), RunID: in.RunID, Thread: w.Thread}
		req.Attachments = []string{w.Output}
		card, err = s.PostQuestion(req)
		check(t, err)
		again, err := s.PostQuestion(req)
		check(t, err)
		if again.ID != card.ID || card.WorkID != w.ID || card.Refs[w.Output] == 0 {
			t.Fatal(again, card)
		}
		return Output{}, nil
	})
	_, err = s.Answer(card.ID, reply(card, "goods"))
	check(t, err)
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		if in.Event.Type != "question.answered" || in.Work.Question != card.ID || in.Work.Version != 1 {
			t.Fatal(in)
		}
		defer tools.BindSession(t.Context(), in, func(*Tools) error { return nil })()
		_, err := s.Submit(in.RunID, RunAction{Action: "complete", Summary: "approved unchanged"})
		return Output{}, err
	})
	ws, err := s.Works()
	check(t, err)
	if ws[0].State != "completed" || ws[0].Version != 2 {
		t.Fatal(ws)
	}
}

func TestSessionRetryAfterInvalidFilesAndViewConflict(t *testing.T) {
	s, _ := testStore(t)
	push(t, s, "thread", "one")
	check(t, os.WriteFile(filepath.Join(s.dir, "goal.md"), []byte("untracked"), 0600))
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		first := true
		defer tools.BindSession(t.Context(), in, func(tmp *Tools) error {
			if first {
				first = false
				check(t, tmp.Write("artifacts/stale", "bad"))
				return ErrInvalid
			}
			return tmp.Write("artifacts/final", "ok")
		})()
		a := RunAction{Action: "silent"}
		if _, err := s.Submit(in.RunID, a); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		r, err := s.Submit(in.RunID, a)
		check(t, err)
		if r.State != "completed" || r.ActionHash == "" {
			t.Fatal(r)
		}
		return Output{}, nil
	})
	if _, _, err := s.File("artifacts/stale"); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	if _, got, err := s.File("artifacts/final"); err != nil || got != "ok" {
		t.Fatal(got, err)
	}
}

func TestStandaloneCardReplayDuringAnotherRun(t *testing.T) {
	s, _ := testStore(t)
	req := QuestionInput{Ask: askCard(), Thread: "long"}
	q, err := s.PostQuestion(req)
	check(t, err)
	s.EnableWork(true)
	_, err = s.StartWork(spec("other"))
	check(t, err)
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		defer tools.BindSession(t.Context(), in, func(*Tools) error { return nil })()
		got, err := s.PostQuestion(req)
		check(t, err)
		if got.ID != q.ID {
			t.Fatal(got)
		}
		req.RunID = in.RunID
		if _, err = s.PostQuestion(req); !errors.Is(err, ErrConflict) {
			t.Fatal("adopted standalone card", err)
		}
		req.Key = "new-card"
		_, err = s.PostQuestion(req)
		check(t, err)
		return Output{}, nil
	})
	got, err := s.Question(q.ID)
	check(t, err)
	if got.WorkID != "" {
		t.Fatal(got)
	}
}
