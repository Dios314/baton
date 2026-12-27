package core

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestSessionScriptTaskPublishAndComplete(t *testing.T) {
	s, _ := taskFixture(t)
	r, closeSession := leaseTask(t, s)
	h := workspaceHost{}
	body := `echo '{"state":"true"}'`
	in := ScriptInput{RunID: r.ID, Content: &body}
	before, err := s.Context(r.Thread, r.ID)
	check(t, err)
	d, err := s.PutScript(t.Context(), h, "check", in)
	check(t, err)
	again, err := s.PutScript(t.Context(), h, "check", in)
	check(t, err)
	if d != again || d.Version != 1 || d.SHA != digest([]byte(body)) || d.AutoRepair {
		t.Fatal(d, again)
	}

	other := "echo changed"
	for _, tc := range []struct {
		id string
		in ScriptInput
	}{
		{"check", ScriptInput{RunID: r.ID, Content: &other}},
		{"check", ScriptInput{RunID: r.ID, Content: &body, ScriptSpec: ScriptSpec{Timeout: 5}}},
		{"other", ScriptInput{RunID: r.ID, Content: &body, ScriptSpec: ScriptSpec{Path: d.Path}}},
		{"other", ScriptInput{Content: &body}},
		{"check", ScriptInput{RunID: "someone-else", Content: &body}},
	} {
		if _, err := s.PutScript(t.Context(), h, tc.id, tc.in); !errors.Is(err, ErrConflict) {
			t.Fatalf("expected conflict for %+v: %v", tc, err)
		}
	}
	doc, got, err := s.File(d.Path)
	check(t, err)
	turn, err := s.Context(r.Thread, r.ID)
	check(t, err)
	run, err := s.Run(r.ID)
	check(t, err)
	c, err := s.Info()
	check(t, err)
	if got != body || doc.SHA != d.SHA || doc.Source != r.ID || doc.Revision != r.Revision+1 ||
		c.Revision != doc.Revision || run.Revision != c.Revision || c.Owner != r.ID || run.State != "running" ||
		turn.Project.Revision != c.Revision || !slices.Contains(turn.Files, doc) || slices.Contains(before.Files, doc) {
		t.Fatal(doc, c, run, turn.Files)
	}
	next, err := s.PutScript(t.Context(), h, d.ID, ScriptInput{RunID: r.ID, Content: &other, Expected: d.Version})
	check(t, err)
	prior, oldBody, err := s.ScriptSource(d.ID, d.Version)
	check(t, err)
	if next.Version != 2 || next.SHA == d.SHA || prior != d || oldBody != body || !slices.Contains(turn.Files, doc) {
		t.Fatal(next, prior, oldBody, turn.Files)
	}
	w, err := s.SaveWakeup(WakeupSpec{
		Key: "follow", SourceRunID: r.ID, Target: WakeupTarget{Kind: "script", ScriptID: d.ID},
		Trigger: WakeupTrigger{Kind: "at", After: 60}, Instruction: "check",
	}, 0)
	check(t, err)
	if w.ScriptVersion != next.Version || w.ScriptSHA != next.SHA || w.SourceEventID != r.EventID || w.Thread != r.Thread {
		t.Fatal(w)
	}
	done, err := s.ActTask(r.TaskID, "complete", TaskAction{RunID: r.ID, Result: "published"})
	check(t, err)
	if _, err = s.PutScript(t.Context(), h, "late", in); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted submitted session", err)
	}
	if !closeSession() || done.Status != "done" {
		t.Fatal(done)
	}
	_, result, err := s.File("artifacts/t")
	check(t, err)
	c, err = s.Info()
	check(t, err)
	if c.Owner != "" || c.Revision != r.Revision+3 || result != "result" {
		t.Fatal(c, result)
	}
}

func TestSessionScriptChatExit(t *testing.T) {
	for _, state := range []string{"completed", "failed"} {
		t.Run(state, func(t *testing.T) {
			s, _ := testStore(t)
			_, err := s.Chat(ChatInput{Key: "one", Text: "publish"}, chatInfos())
			check(t, err)
			body := "echo ok"
			var runID string
			cliError := errors.New("CLI failed")
			host := &chatHost{infos: chatInfos(), fn: func(in Turn, tools *Tools) (Output, error) {
				runID = in.RunID
				check(t, tools.BeginExternal())
				check(t, tools.Write("artifacts/check.sh", "echo old-draft"))
				defer tools.BindSession(t.Context(), in, nil)()
				_, err := s.PutScript(t.Context(), workspaceHost{}, "check", ScriptInput{RunID: runID, Content: &body})
				check(t, err)
				if state == "failed" {
					return Output{}, cliError
				}
				return Output{Outcome: "send", Message: "published"}, nil
			}}
			ok, err := stepHostErr(t, s, host)
			if !ok || state == "completed" && err != nil || state == "failed" && !errors.Is(err, cliError) {
				t.Fatal(ok, err)
			}
			r, err := s.Run(runID)
			check(t, err)
			c, err := s.Info()
			check(t, err)
			doc, got, err := s.File("artifacts/check.sh")
			check(t, err)
			if got != body || c.Owner != "" || !r.External || r.State != state || r.Revision != doc.Revision {
				t.Fatal(got, r, c, doc)
			}
		})
	}
}

func TestSessionScriptRejectsUnauthorizedOrExpired(t *testing.T) {
	s, now := taskFixture(t)
	_, e, r, err := s.claimFor("codex", time.Minute, taskHost{}.Agents())
	check(t, err)
	task := currentTask(t, s, "todo")
	tools := &Tools{s: s, token: r}
	check(t, tools.BeginExternal())
	defer tools.BindSession(t.Context(), Turn{RunID: r.ID, Event: e.Event, Task: &task}, nil)()
	body := "echo ok"
	in := ScriptInput{RunID: r.ID, Content: &body}
	if _, err := s.PutScript(t.Context(), workspaceHost{}, "check", in); !errors.Is(err, ErrConflict) {
		t.Fatal("unclaimed task", err)
	}
	_, err = s.ClaimTask(TaskClaim{RunID: r.ID})
	check(t, err)
	for _, bad := range []ScriptInput{
		{RunID: r.ID},
		{RunID: r.ID, ScriptSpec: ScriptSpec{Goal: "develop later"}},
		{RunID: r.ID, Content: &body, ScriptSpec: ScriptSpec{AutoRepair: true}},
	} {
		if _, err := s.PutScript(t.Context(), workspaceHost{}, "check", bad); !errors.Is(err, ErrInvalid) {
			t.Fatal(bad, err)
		}
	}
	*now = now.Add(time.Minute)
	if _, err := s.PutScript(t.Context(), workspaceHost{}, "check", in); !errors.Is(err, ErrFenced) {
		t.Fatal("expired lease", err)
	}
	if _, err := s.Script("check"); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
}

func TestSessionScriptRejectsOrdinaryEvent(t *testing.T) {
	s, _ := testStore(t)
	push(t, s, "main", "a")
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		defer tools.BindSession(t.Context(), in, nil)()
		body := "echo ok"
		if _, err := s.PutScript(t.Context(), workspaceHost{}, "check", ScriptInput{RunID: in.RunID, Content: &body}); !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
		return Output{Outcome: "silent"}, nil
	})
}

type blockingScriptHost struct {
	workspaceHost
	started chan struct{}
	resume  chan struct{}
}

func (h blockingScriptHost) CheckBash(context.Context, string) error {
	close(h.started)
	<-h.resume
	return nil
}

func TestSessionScriptSubmitDuringBashCheck(t *testing.T) {
	s, _ := taskFixture(t)
	r, closeSession := leaseTask(t, s)
	h := blockingScriptHost{started: make(chan struct{}), resume: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		body := "echo ok"
		_, err := s.PutScript(t.Context(), h, "check", ScriptInput{RunID: r.ID, Content: &body})
		done <- err
	}()
	<-h.started
	_, err := s.ActTask(r.TaskID, "complete", TaskAction{RunID: r.ID})
	closed := closeSession()
	close(h.resume)
	check(t, err)
	if err := <-done; !closed || !errors.Is(err, ErrConflict) {
		t.Fatal(closed, err)
	}
	if _, _, err := s.File("artifacts/check.sh"); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
}

func TestSessionScriptRollbackAndRevisionConflict(t *testing.T) {
	s, _ := taskFixture(t)
	r, closeSession := leaseTask(t, s)
	defer closeSession()
	body := "echo ok"
	in := ScriptInput{RunID: r.ID, Content: &body}
	before, err := s.Context(r.Thread, r.ID)
	check(t, err)
	_, err = s.db.Exec(`CREATE TEMP TRIGGER reject_revision BEFORE UPDATE ON records
		WHEN new.kind='run' BEGIN SELECT RAISE(ABORT, 'reject revision'); END`)
	check(t, err)
	if _, err = s.PutScript(t.Context(), workspaceHost{}, "check", in); err == nil {
		t.Fatal("expected rollback")
	}
	_, err = s.db.Exec("DROP TRIGGER reject_revision")
	check(t, err)
	turn, err := s.Context(r.Thread, r.ID)
	check(t, err)
	if turn.Project.Revision != before.Project.Revision || !slices.Equal(turn.Files, before.Files) {
		t.Fatal(turn.Project)
	}
	check(t, s.Edit("memory/edit", &body, r.Revision))
	if _, err = s.PutScript(t.Context(), workspaceHost{}, "check", in); !errors.Is(err, ErrConflict) {
		t.Fatal("stale revision", err)
	}
	if _, err = s.Script("check"); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	if _, _, err := s.File("artifacts/check.sh"); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
}

func TestSessionScriptStandaloneVersioning(t *testing.T) {
	s, _ := testStore(t)
	h := workspaceHost{}
	body := "echo ok"
	in := ScriptInput{Content: &body}
	d, err := s.PutScript(t.Context(), h, "check", in)
	check(t, err)
	if _, err = s.PutScript(t.Context(), h, d.ID, in); !errors.Is(err, ErrConflict) {
		t.Fatal("standalone retry ignored expected_version", err)
	}
	if _, err = s.PutScript(t.Context(), h, d.ID, ScriptInput{Expected: 1, Content: &body, RunID: "absent"}); !errors.Is(err, ErrConflict) {
		t.Fatal("inactive run used standalone publication", err)
	}
	next, err := s.PutScript(t.Context(), h, d.ID, ScriptInput{Expected: 1})
	check(t, err)
	if next.SHA != d.SHA || next.Version != 2 {
		t.Fatal(next)
	}
	lazy, err := s.PutScript(t.Context(), h, "lazy", ScriptInput{ScriptSpec: ScriptSpec{Goal: "develop later", AutoRepair: true}})
	check(t, err)
	if !lazy.AutoRepair || lazy.SHA != "" {
		t.Fatal(lazy)
	}
}

func TestSessionScriptPreservesAnswerReferences(t *testing.T) {
	s, _ := testStore(t)
	body := "echo original"
	d, err := s.PutScript(t.Context(), workspaceHost{}, "original", ScriptInput{Content: &body})
	check(t, err)
	_, err = s.Chat(ChatInput{Key: "ask", Text: "review"}, chatInfos())
	check(t, err)
	host := &chatHost{infos: chatInfos(), fn: func(in Turn, tools *Tools) (Output, error) {
		a := askCard()
		a.Attachments = []string{d.Path}
		return Output{Outcome: "ask", Request: &a}, nil
	}}
	stepHost(t, s, host)
	cards, err := s.Questions()
	check(t, err)
	if len(cards) != 1 {
		t.Fatal(cards)
	}
	_, err = s.Answer(cards[0].ID, reply(cards[0], "goods"))
	check(t, err)
	host.fn = func(in Turn, tools *Tools) (Output, error) {
		check(t, tools.BeginExternal())
		defer tools.BindSession(t.Context(), in, func(*Tools) error { return nil })()
		next := "echo updated"
		if _, err := s.PutScript(t.Context(), workspaceHost{}, d.ID, ScriptInput{
			RunID: in.RunID, Content: &next, Expected: d.Version,
		}); !errors.Is(err, ErrConflict) {
			t.Fatal("replaced an active answer attachment", err)
		}
		_, err := s.PutScript(t.Context(), workspaceHost{}, "separate", ScriptInput{RunID: in.RunID, Content: &next})
		check(t, err)
		_, err = s.Submit(in.RunID, RunAction{Action: "silent"})
		check(t, err)
		return Output{}, nil
	}
	if !stepHost(t, s, host) {
		t.Fatal("missing answer delivery")
	}
	current, err := s.Script(d.ID)
	check(t, err)
	if current != d {
		t.Fatal(current)
	}
}
