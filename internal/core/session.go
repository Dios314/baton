package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"alwayson/internal/logbook"
)

// A session is reachable only while the selected provider is running. The
// server supplies the workspace reader, never a path from an HTTP caller.
type session struct {
	ctx     context.Context
	active  context.Context
	turn    Turn
	tools   *Tools
	collect func(*Tools) error
}

// BindSession serializes tool commands with subprocess exit and workspace
// removal. A terminal command may finish the event before the provider exits.
func (t *Tools) BindSession(ctx context.Context, turn Turn, collect func(*Tools) error) func() bool {
	s := t.s
	active, stop := context.WithCancel(ctx)
	current := &session{ctx: ctx, active: active, turn: turn, tools: t, collect: collect}
	s.sessionMu.Lock()
	if s.session == nil || s.session.tools.token.Epoch < t.token.Epoch {
		s.session = current
	}
	s.sessionMu.Unlock()
	return func() bool {
		// Stop admission and cancel an outstanding connector before waiting
		// for the lock. A submission already collecting files may finish.
		stop()
		s.sessionMu.Lock()
		defer s.sessionMu.Unlock()
		if s.session == current {
			s.session = nil
		}
		return t.submitted
	}
}

func (s *Store) live(run string) (*session, error) {
	v := s.session
	if run == "" || v == nil || v.tools.token.ID != run || v.tools.submitted || v.active.Err() != nil {
		return nil, fmt.Errorf("%w: inactive run", ErrConflict)
	}
	return v, nil
}

// Context gives an agent its actual input, including restored drafts. Outside
// a session it assembles the selected project's context without claiming work.
func (s *Store) Context(thread, run string) (Turn, error) {
	if run != "" {
		s.sessionMu.Lock()
		defer s.sessionMu.Unlock()
		v, err := s.live(run)
		if err != nil {
			return Turn{}, err
		}
		if thread != "" && v.turn.Event.Thread != thread {
			return Turn{}, ErrConflict
		}
		if err := s.transaction(func(tx *sql.Tx) error {
			_, err := s.guard(tx, v.tools.token)
			return err
		}); err != nil {
			return Turn{}, err
		}
		return v.turn, nil
	}
	if thread == "" {
		thread = "main"
	}
	if !identifier.MatchString(thread) {
		return Turn{}, ErrInvalid
	}
	c, err := s.Info()
	if err != nil {
		return Turn{}, err
	}
	turn, err := s.hydrate(c.Project, Event{Thread: thread, ProjectID: c.ID})
	if err != nil {
		return turn, err
	}
	cfg, err := loadRuntime(s.db)
	if err != nil {
		return turn, err
	}
	plan := cfg.plan(cfg.Active, c.Agent, nil)
	turn.Agent = plan.Agent.Name
	if cfg.Active != "" || len(cfg.Env) > 0 {
		turn.Runtime = plan.receipt()
	}
	return turn, nil
}

type RunAction struct {
	TaskID  string    `json:"task_id,omitempty"`
	Action  string    `json:"action"`
	Message string    `json:"message,omitempty"`
	Summary string    `json:"summary,omitempty"`
	Request *Ask      `json:"request,omitempty"`
	Thread  string    `json:"thread_id,omitempty"`
	Wait    *TaskWait `json:"wait,omitempty"`
}

func (a RunAction) output(in Turn) (Output, error) {
	if a.Thread != "" && a.Thread != in.Event.Thread {
		return Output{}, ErrConflict
	}
	if (a.Action == "task.wait") != (a.Wait != nil) {
		return Output{}, ErrInvalid
	}
	if a.Action == "task.complete" || a.Action == "task.release" || a.Action == "task.wait" {
		if in.Task == nil || a.TaskID != in.Task.ID || in.Task.Status != "running" {
			return Output{}, ErrConflict
		}
		if a.Message != "" || a.Request != nil || len(a.Summary) > 8192 || a.Action != "task.complete" && a.Summary != "" {
			return Output{}, ErrInvalid
		}
		if a.Wait != nil {
			if a.Wait.RunID != in.Task.RunID || a.Wait.RunID != in.RunID {
				return Output{}, ErrConflict
			}
			if err := a.Wait.validate(); err != nil {
				return Output{}, err
			}
		}
		return Output{Outcome: "silent", taskAction: a.Action, taskResult: a.Summary, wait: a.Wait}, nil
	}
	if a.TaskID != "" || in.Task != nil && a.Action != "ask" {
		return Output{}, ErrInvalid
	}
	if a.Action == "ask" && a.Request != nil && a.Message == "" && a.Summary == "" {
		return Output{Outcome: "ask", Request: a.Request}, a.Request.Validate()
	}
	if a.Request != nil {
		return Output{}, ErrInvalid
	}
	if in.Script != nil {
		return Output{}, invalid("only questions can interrupt script development")
	}
	if in.Work != nil && (a.Action == "checkpoint" || a.Action == "complete") && strings.TrimSpace(a.Summary) != "" && a.Message == "" {
		return Output{Outcome: "silent", Point: &Checkpoint{Summary: a.Summary, Done: a.Action == "complete"}}, nil
	}
	if a.Summary == "" && (a.Action == "silent" && a.Message == "" || a.Action == "send" && strings.TrimSpace(a.Message) != "") {
		return Output{Outcome: a.Action, Message: a.Message}, nil
	}
	return Output{}, invalid("invalid session action")
}

// Submit commits once under the same lease, material validation, question and
// checkpoint rules as an ordinary successful CLI exit. Replays read the saved
// receipt, even after restart. Only the exact same request is idempotent.
func (s *Store) Submit(runID string, a RunAction) (Run, error) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	hash := fingerprint(a)
	prior, err := s.Run(runID)
	if err != nil {
		return Run{}, err
	}
	if prior.ActionHash != "" {
		if prior.State != "completed" || prior.ActionHash != hash {
			return Run{}, ErrConflict
		}
		return prior, nil
	}
	v, err := s.live(runID)
	if err != nil {
		return Run{}, err
	}
	out, err := a.output(v.turn)
	if err != nil {
		return Run{}, err
	}
	// Only a launched CLI can substitute a terminal command for its normal
	// exit. Keep the checkpoint protocol for other bound work sessions.
	if v.turn.Work != nil && !prior.External && out.plainWorkExit() {
		return Run{}, invalid("work needs a checkpoint, completion or question")
	}
	e, err := s.Event(prior.EventID)
	if err != nil {
		return Run{}, err
	}
	// Discard a failed validation attempt entirely, so the CLI can fix its
	// working files and issue the command again without stale staged files.
	tmp := *v.tools
	tmp.docs = maps.Clone(v.tools.docs)
	tmp.token.ActionHash = hash
	if err = v.collect(&tmp); err != nil {
		return Run{}, fmt.Errorf("%w: invalid workspace: %v", ErrInvalid, err)
	}
	if v.ctx.Err() != nil {
		return Run{}, ErrConflict
	}
	if err = s.finish(&tmp, e, out); err != nil {
		return Run{}, err
	}
	v.tools.submitted = true
	s.signal()
	if len(tmp.docs) > 0 {
		err = s.render()
	} else {
		s.renderMu.Lock()
		err = s.renderProject()
		s.renderMu.Unlock()
	}
	if err != nil {
		// The durable commit already succeeded. A stale materialized view
		// must not tell the client to resubmit or cause a second reply.
		_ = s.RecordLog(logbook.Entry{Kind: "run", Action: "refresh", Level: "error", Reason: "render_failed", RunID: runID})
	}
	return s.Run(runID)
}

// CaptureMaterials stages a complete, valid set of files after a task
// process exits, even on a non-zero exit. Partial scans are never published.
func (t *Tools) CaptureMaterials(collect func(*Tools) error) error {
	if t.token.TaskID != "" && !t.taskClaimed {
		return nil
	}
	tmp := *t
	tmp.docs = maps.Clone(t.docs)
	if err := collect(&tmp); err != nil {
		return err
	}
	t.docs = tmp.docs
	return nil
}

func (s *Store) observeSubmitted(id string, out Output) error {
	return s.transaction(func(tx *sql.Tx) error {
		r, err := get[Run](tx, "run", id)
		if err != nil {
			return err
		}
		if r.ActionHash == "" || r.State != "completed" {
			return ErrConflict
		}
		r.observe(out)
		return put(tx, "run", id, r)
	})
}

func (s *Store) Invoke(runID, key string, args map[string]any) (string, error) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	v, err := s.live(runID)
	if err != nil {
		return "", err
	}
	if v.turn.Script != nil || v.turn.Task != nil && v.turn.Task.Status != "running" {
		return "", ErrConflict
	}
	return v.tools.Execute(v.active, key, args)
}

type QuestionInput struct {
	Ask
	Thread string `json:"thread_id,omitempty"`
	RunID  string `json:"run_id,omitempty"`
}

func (s *Store) Question(id string) (Question, error) {
	return get[Question](s.db, "question", id)
}

// PostQuestion also accepts an explicit standalone request from an automation
// client. In a session it must use Submit, so work and scripts resume correctly.
func (s *Store) PostQuestion(in QuestionInput) (Question, error) {
	if in.Thread == "" && in.RunID == "" {
		in.Thread = "main"
	}
	if in.Thread != "" && !identifier.MatchString(in.Thread) {
		return Question{}, invalid("thread_id")
	}
	if in.Key == "" {
		in.Key = in.RunID
		if in.Key == "" {
			return Question{}, invalid("question key required outside a run")
		}
	}
	if in.Context == "" && len(in.Items) > 0 {
		in.Context = in.Items[0].Title
	}
	if in.Resume.Work == "" {
		in.Resume.Work = "work/ask-" + fingerprint([]string{in.Thread, in.Key})[:24] + ".json"
	}
	if in.Resume.Step == "" {
		in.Resume.Step = "continue"
	}
	if err := in.Validate(); err != nil {
		return Question{}, err
	}
	if in.RunID != "" {
		r, err := s.Submit(in.RunID, RunAction{Action: "ask", Request: &in.Ask, Thread: in.Thread})
		if err != nil {
			return Question{}, err
		}
		return s.Question(r.QuestionID)
	}
	// Standalone questions have no temporary workspace. Create the resume
	// document only if it doesn't already exist, preserving user progress.
	body, err := json.Marshal(in.Ask)
	if err != nil {
		return Question{}, err
	}
	doc, err := s.stage(in.Resume.Work, string(body), "user")
	if err != nil {
		return Question{}, err
	}
	var q Question
	err = s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		// A retry can arrive after another run has claimed the project.
		q, err = priorQuestion(tx, in.Thread, in.Ask)
		if err != nil || q.ID != "" {
			return err
		}
		if c.Owner != "" {
			return fmt.Errorf("%w: pass the active run_id", ErrConflict)
		}
		_, err = get[Document](tx, "doc", in.Resume.Work)
		if errors.Is(err, ErrMissing) {
			c.Revision++
			if err = s.install(tx, doc, c.Revision); err != nil {
				return err
			}
			if err = save(tx, c); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		q, err = createQuestion(tx, in.Thread, in.Ask, s.clock(), "")
		return err
	})
	if err == nil {
		s.signal()
		if e := s.render(); e != nil {
			_ = s.RecordLog(logbook.Entry{Kind: "question", Action: "refresh", Level: "error", Reason: "render_failed", QuestionID: q.ID})
		}
	}
	return q, err
}
