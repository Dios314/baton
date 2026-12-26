package core

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func workExecPtr(v int) *int { return &v }

func setupWorkExec(t *testing.T, s *Store) []AgentInfo {
	t.Helper()
	raw := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		check(t, err)
		return b
	}
	for _, p := range []struct{ name, model, effort string }{
		{"base", "model-base", "high"},
		{"fast", "model-fast", "low"},
		{"careful", "model-careful", "high"},
	} {
		_, err := s.ChangeRuntime(RuntimeChange{Op: "profile.put", Name: p.name, Value: raw(Profile{Provider: "codex", Model: p.model, Effort: p.effort})})
		check(t, err)
	}
	_, err := s.ChangeRuntime(RuntimeChange{Op: "profile.use", Name: "base"})
	check(t, err)
	return []AgentInfo{
		{Name: "codex", Available: true, Model: "host-codex", Effort: "low"},
		{Name: "claude", Available: true, Model: "host-claude", Effort: "high"},
		{Name: "qodercli", Available: true, Model: "host-qoder"},
		{Name: "codebuddy", Available: false},
		{Name: "agy", Available: true},
	}
}

func workExecGet(t *testing.T, s *Store, id string) Work {
	t.Helper()
	w, err := get[Work](s.db, "work", id)
	check(t, err)
	return w
}

func workExecEvents(t *testing.T, s *Store, id string) []Entry {
	t.Helper()
	events, err := list[Entry](s.db, "event", "AND data->>'work_id'=? ORDER BY seq", id)
	check(t, err)
	return events
}

func workExecForceState(t *testing.T, s *Store, id, state, failedEvent string) {
	t.Helper()
	check(t, s.transaction(func(tx *sql.Tx) error {
		w, err := get[Work](tx, "work", id)
		if err != nil {
			return err
		}
		w.State = state
		if failedEvent != "" {
			w.FailedEvent = failedEvent
		}
		return put(tx, "work", w.ID, w)
	}))
}

func workExecFreeze(t *testing.T, s *Store) {
	t.Helper()
	check(t, s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		c.Status = "frozen"
		return save(tx, c)
	}))
}

func TestWorkExecutionJSONAndComparability(t *testing.T) {
	a := spec("job")
	if a != spec("job") {
		t.Fatal("WorkSpec should remain comparable")
	}
	raw, err := json.Marshal(a)
	check(t, err)
	if strings.Contains(string(raw), `"execution"`) {
		t.Fatalf("zero execution should be omitted: %s", raw)
	}
	a.Execution = Execution{Profile: "fast", Provider: "codex", Model: "m", Effort: "low"}
	b := a
	if a != b {
		t.Fatal("execution broke comparability")
	}
	raw, err = json.Marshal(a)
	check(t, err)
	if !strings.Contains(string(raw), `"execution":{"profile":"fast"`) {
		t.Fatalf("execution not serialized: %s", raw)
	}
	raw, err = json.Marshal(Work{WorkSpec: a})
	check(t, err)
	if !strings.Contains(string(raw), `"config_version":0`) {
		t.Fatalf("config_version not serialized: %s", raw)
	}
}

func TestWorkExecutionLegacyStartRejectsOverride(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	choices := setupWorkExec(t, s)
	sp := spec("plain")
	sp.Execution = Execution{Profile: "fast"}
	if _, err := s.StartWork(sp); !errors.Is(err, ErrInvalid) {
		t.Fatalf("StartWork with override: %v", err)
	}
	w, err := s.StartWork(spec("plain"))
	check(t, err)
	if w.Execution != (Execution{}) || w.OriginalExecution != nil || w.ConfigVersion != 0 {
		t.Fatalf("unexpected plain work: %+v", w)
	}
	// StartWork remains compatible with creation through the host-aware entry point.
	retry, err := s.StartWorkWithExecution(spec("plain"), "codex", choices)
	check(t, err)
	if retry.ID != "plain" || retry.Version != 0 || retry.State != "ready" || retry.OriginalExecution != nil {
		t.Fatalf("unexpected retry: %+v", retry)
	}
}

func TestWorkExecutionIdempotencyAndConfigChange(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	choices := setupWorkExec(t, s)
	fast := Execution{Profile: "fast"}
	careful := Execution{Profile: "careful"}
	sp := spec("job")
	sp.Execution = fast

	first, err := s.StartWorkWithExecution(sp, "claude", choices)
	check(t, err)
	if first.Execution != fast || first.OriginalExecution == nil || *first.OriginalExecution != fast || first.ConfigVersion != 0 || first.Version != 0 || first.State != "ready" {
		t.Fatalf("unexpected first work: %+v", first)
	}
	again, err := s.StartWorkWithExecution(sp, "claude", choices)
	check(t, err)
	if again.Execution != fast || again.OriginalExecution == nil || *again.OriginalExecution != fast || again.ConfigVersion != 0 || again.Version != 0 {
		t.Fatalf("unexpected idempotent work: %+v", again)
	}
	if events := workExecEvents(t, s, "job"); len(events) != 1 || events[0].State != "pending" {
		t.Fatalf("unexpected events after idempotent retry: %+v", events)
	}

	changed, err := s.SetWorkExecution("job", WorkExecutionChange{Execution: &careful, ConfigVersion: workExecPtr(0)}, "claude", choices)
	check(t, err)
	if changed.Execution != careful || changed.ConfigVersion != 1 || changed.Version != 0 || changed.State != "ready" || changed.OriginalExecution == nil || *changed.OriginalExecution != fast {
		t.Fatalf("unexpected changed work: %+v", changed)
	}

	// Retrying the original creation request returns the current Work, not the old choice.
	retry, err := s.StartWorkWithExecution(sp, "claude", choices)
	check(t, err)
	if retry.Execution != careful || retry.ConfigVersion != 1 || retry.Version != 0 || retry.OriginalExecution == nil || *retry.OriginalExecution != fast {
		t.Fatalf("retry should return current work: %+v", retry)
	}
	// The modified execution is not the original creation identity.
	modified := sp
	modified.Execution = careful
	if _, err = s.StartWorkWithExecution(modified, "claude", choices); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry with modified execution: %v", err)
	}
	different := sp
	different.Goal = "another goal"
	if _, err = s.StartWorkWithExecution(different, "claude", choices); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry with different spec: %v", err)
	}

	// Even after the original profile disappears, the original request stays idempotent.
	_, err = s.ChangeRuntime(RuntimeChange{Op: "profile.remove", Name: "fast"})
	check(t, err)
	retry, err = s.StartWorkWithExecution(sp, "claude", choices)
	check(t, err)
	if retry.Execution != careful || retry.ConfigVersion != 1 || retry.Version != 0 {
		t.Fatalf("idempotent retry revalidated original execution: %+v", retry)
	}
	if events := workExecEvents(t, s, "job"); len(events) != 1 {
		t.Fatalf("idempotent retry queued extra events: %+v", events)
	}
	ws, err := s.Works()
	check(t, err)
	if len(ws) != 1 || ws[0].Execution != careful || ws[0].ConfigVersion != 1 {
		t.Fatalf("unexpected stored works: %+v", ws)
	}
}

func TestWorkExecutionCASClearAndInvalidInput(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	choices := setupWorkExec(t, s)
	fast := Execution{Profile: "fast"}
	careful := Execution{Profile: "careful"}
	sp := spec("job")
	sp.Execution = fast
	_, err := s.StartWorkWithExecution(sp, "codex", choices)
	check(t, err)

	for _, change := range []WorkExecutionChange{
		{ConfigVersion: workExecPtr(0)},
		{Execution: &careful},
		{},
	} {
		if _, err := s.SetWorkExecution("job", change, "codex", choices); !errors.Is(err, ErrInvalid) {
			t.Fatalf("change %+v: %v", change, err)
		}
	}
	if _, err := s.SetWorkExecution("missing", WorkExecutionChange{Execution: &careful, ConfigVersion: workExecPtr(0)}, "codex", choices); !errors.Is(err, ErrMissing) {
		t.Fatalf("missing work: %v", err)
	}
	if _, err := s.SetWorkExecution("job", WorkExecutionChange{Execution: &careful, ConfigVersion: workExecPtr(1)}, "codex", choices); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale config version: %v", err)
	}
	if w := workExecGet(t, s, "job"); w.Execution != fast || w.ConfigVersion != 0 || w.Version != 0 {
		t.Fatalf("conflicting update changed work: %+v", w)
	}

	updated, err := s.SetWorkExecution("job", WorkExecutionChange{Execution: &careful, ConfigVersion: workExecPtr(0)}, "codex", choices)
	check(t, err)
	if updated.Execution != careful || updated.ConfigVersion != 1 || updated.Version != 0 || updated.OriginalExecution == nil || *updated.OriginalExecution != fast {
		t.Fatalf("unexpected update: %+v", updated)
	}
	if _, err := s.SetWorkExecution("job", WorkExecutionChange{Execution: &fast, ConfigVersion: workExecPtr(0)}, "codex", choices); !errors.Is(err, ErrConflict) {
		t.Fatalf("replayed old version: %v", err)
	}
	if w := workExecGet(t, s, "job"); w.Execution != careful || w.ConfigVersion != 1 || w.Version != 0 {
		t.Fatalf("stale replay changed work: %+v", w)
	}

	cleared, err := s.SetWorkExecution("job", WorkExecutionChange{Execution: &Execution{}, ConfigVersion: workExecPtr(1)}, "codex", choices)
	check(t, err)
	if cleared.Execution != (Execution{}) || cleared.ConfigVersion != 2 || cleared.Version != 0 || cleared.State != "ready" || cleared.OriginalExecution == nil || *cleared.OriginalExecution != fast {
		t.Fatalf("unexpected cleared work: %+v", cleared)
	}
	retry, err := s.StartWorkWithExecution(sp, "codex", choices)
	check(t, err)
	if retry.Execution != (Execution{}) || retry.ConfigVersion != 2 || retry.OriginalExecution == nil || *retry.OriginalExecution != fast {
		t.Fatalf("retry after clear returned %+v", retry)
	}
	again, err := s.SetWorkExecution("job", WorkExecutionChange{Execution: &careful, ConfigVersion: workExecPtr(2)}, "codex", choices)
	check(t, err)
	if again.Execution != careful || again.ConfigVersion != 3 || again.Version != 0 {
		t.Fatalf("unexpected second update: %+v", again)
	}
}

func TestWorkExecutionWaitingHuman(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	choices := setupWorkExec(t, s)
	fast := Execution{Profile: "fast"}
	careful := Execution{Profile: "careful"}
	sp := spec("job")
	sp.Execution = fast
	_, err := s.StartWorkWithExecution(sp, "codex", choices)
	check(t, err)
	step(t, s, askAgent)
	w := workExecGet(t, s, "job")
	if w.State != "waiting_human" || w.Version != 0 || w.Question == "" {
		t.Fatalf("unexpected waiting work: %+v", w)
	}
	qs, err := s.Questions()
	check(t, err)
	if len(qs) != 1 || qs[0].State != "open" {
		t.Fatalf("unexpected questions: %+v", qs)
	}

	changed, err := s.SetWorkExecution("job", WorkExecutionChange{Execution: &careful, ConfigVersion: workExecPtr(0)}, "codex", choices)
	check(t, err)
	if changed.State != "waiting_human" || changed.Version != 0 || changed.Question != qs[0].ID || changed.Execution != careful || changed.ConfigVersion != 1 || changed.OriginalExecution == nil || *changed.OriginalExecution != fast {
		t.Fatalf("unexpected waiting change: %+v", changed)
	}
	qs, err = s.Questions()
	check(t, err)
	if len(qs) != 1 || qs[0].ID != w.Question || qs[0].State != "open" {
		t.Fatalf("waiting question changed: %+v", qs)
	}
	_, err = s.Answer(qs[0].ID, reply(qs[0], "goods"))
	check(t, err)
	if w = workExecGet(t, s, "job"); w.Execution != careful || w.ConfigVersion != 1 {
		t.Fatalf("answer lost execution change: %+v", w)
	}
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		if in.Work == nil || in.Work.Version != 0 || in.Work.Execution != careful || in.Work.ConfigVersion != 1 || in.Work.OriginalExecution == nil || *in.Work.OriginalExecution != fast {
			t.Errorf("unexpected next-round work: %+v", in.Work)
		}
		return checkpoint(false), nil
	})
	if w = workExecGet(t, s, "job"); w.Version != 1 || w.Execution != careful || w.ConfigVersion != 1 {
		t.Fatalf("unexpected work after answer round: %+v", w)
	}
}

func TestWorkExecutionFailedAndTerminalStates(t *testing.T) {
	t.Run("failed", func(t *testing.T) {
		s, _ := testStore(t)
		s.EnableWork(true)
		choices := setupWorkExec(t, s)
		fast := Execution{Profile: "fast"}
		careful := Execution{Profile: "careful"}
		sp := spec("job")
		sp.Execution = fast
		_, err := s.StartWorkWithExecution(sp, "codex", choices)
		check(t, err)
		workExecForceState(t, s, "job", "failed", "ev-failed")
		changed, err := s.SetWorkExecution("job", WorkExecutionChange{Execution: &careful, ConfigVersion: workExecPtr(0)}, "codex", choices)
		check(t, err)
		if changed.State != "failed" || changed.FailedEvent != "ev-failed" || changed.Version != 0 || changed.Execution != careful || changed.ConfigVersion != 1 || changed.OriginalExecution == nil || *changed.OriginalExecution != fast {
			t.Fatalf("unexpected failed update: %+v", changed)
		}
	})
	for _, state := range []string{"completed", "budget_exhausted", "stalled", "cancelled", "blocked"} {
		t.Run(state, func(t *testing.T) {
			s, _ := testStore(t)
			s.EnableWork(true)
			choices := setupWorkExec(t, s)
			fast := Execution{Profile: "fast"}
			careful := Execution{Profile: "careful"}
			sp := spec("job")
			sp.Execution = fast
			_, err := s.StartWorkWithExecution(sp, "codex", choices)
			check(t, err)
			workExecForceState(t, s, "job", state, "")
			if _, err := s.SetWorkExecution("job", WorkExecutionChange{Execution: &careful, ConfigVersion: workExecPtr(0)}, "codex", choices); !errors.Is(err, ErrConflict) {
				t.Fatalf("state %s: %v", state, err)
			}
			if w := workExecGet(t, s, "job"); w.State != state || w.Execution != fast || w.ConfigVersion != 0 || w.Version != 0 {
				t.Fatalf("rejected update changed work: %+v", w)
			}
		})
	}
}

func TestWorkExecutionFrozen(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	choices := setupWorkExec(t, s)
	fast := Execution{Profile: "fast"}
	careful := Execution{Profile: "careful"}
	sp := spec("job")
	sp.Execution = fast
	_, err := s.StartWorkWithExecution(sp, "codex", choices)
	check(t, err)
	workExecFreeze(t, s)
	if _, err := s.SetWorkExecution("job", WorkExecutionChange{Execution: &careful, ConfigVersion: workExecPtr(0)}, "codex", choices); !errors.Is(err, ErrPaused) {
		t.Fatalf("set on frozen project: %v", err)
	}
	if w := workExecGet(t, s, "job"); w.Execution != fast || w.ConfigVersion != 0 {
		t.Fatalf("frozen update changed work: %+v", w)
	}
	fresh := spec("fresh")
	fresh.Execution = careful
	if _, err := s.StartWorkWithExecution(fresh, "codex", choices); !errors.Is(err, ErrPaused) {
		t.Fatalf("start on frozen project: %v", err)
	}
	if _, err := get[Work](s.db, "work", "fresh"); !errors.Is(err, ErrMissing) {
		t.Fatalf("frozen start created work: %v", err)
	}
}

func TestWorkExecutionDuringRunAppliesNextRound(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	choices := setupWorkExec(t, s)
	fast := Execution{Profile: "fast"}
	careful := Execution{Profile: "careful"}
	sp := spec("job")
	sp.Execution = fast
	_, err := s.StartWorkWithExecution(sp, "codex", choices)
	check(t, err)

	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		if in.Work == nil || in.Work.Version != 0 || in.Work.Execution != fast || in.Work.ConfigVersion != 0 {
			return Output{}, fmt.Errorf("unexpected running work: %+v", in.Work)
		}
		ctrl, err := s.Info()
		if err != nil {
			return Output{}, err
		}
		if ctrl.Owner == "" {
			return Output{}, errors.New("expected a claimed run")
		}
		w, err := s.SetWorkExecution("job", WorkExecutionChange{Execution: &careful, ConfigVersion: workExecPtr(0)}, "claude", choices)
		if err != nil {
			return Output{}, err
		}
		if w.Version != 0 || w.State != "ready" || w.Execution != careful || w.ConfigVersion != 1 || w.OriginalExecution == nil || *w.OriginalExecution != fast {
			return Output{}, fmt.Errorf("unexpected in-run change: %+v", w)
		}
		after, err := s.Info()
		if err != nil {
			return Output{}, err
		}
		if after.Owner != ctrl.Owner {
			return Output{}, errors.New("in-run change interrupted the claimed run")
		}
		return checkpoint(false), nil
	})

	w := workExecGet(t, s, "job")
	if w.State != "ready" || w.Version != 1 || w.ConfigVersion != 1 || w.Execution != careful || w.OriginalExecution == nil || *w.OriginalExecution != fast {
		t.Fatalf("unexpected work after running round: %+v", w)
	}
	events := workExecEvents(t, s, "job")
	if len(events) != 2 {
		t.Fatalf("expected consumed event and next-round event: %+v", events)
	}
	if events[0].State != "consumed" || events[1].State != "pending" || fmt.Sprint(events[1].Payload["version"]) != "1" {
		t.Fatalf("unexpected work events: %+v", events)
	}

	seen := false
	step(t, s, func(in Turn, tools *Tools) (Output, error) {
		if in.Work == nil || in.Work.Version != 1 || in.Work.Execution != careful || in.Work.ConfigVersion != 1 || in.Work.OriginalExecution == nil || *in.Work.OriginalExecution != fast {
			return Output{}, fmt.Errorf("unexpected next-round work: %+v", in.Work)
		}
		seen = true
		return checkpoint(false), nil
	})
	if !seen {
		t.Fatal("next round not executed")
	}
}
