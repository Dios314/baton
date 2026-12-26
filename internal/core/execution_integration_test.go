package core

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestExecutionAdjustWhileRunning(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	configureProjectProfile(t, s)
	infos := chatInfos()
	job := spec("rolling")
	job.Execution = Execution{Provider: "claude", Model: "first", Effort: "medium"}
	_, err := s.StartWorkWithExecution(job, "codex", infos)
	check(t, err)
	host := &chatHost{infos: infos}
	calls := 0
	host.fn = func(in Turn, tools *Tools) (Output, error) {
		calls++
		a := in.Plan.Agent
		if in.Management != nil || in.Work == nil {
			t.Fatal("task routed as chat")
		}
		if calls == 1 {
			x := Execution{Provider: "codex", Model: "later", Effort: "low"}
			version := 0
			w, err := s.SetWorkExecution(job.ID, WorkExecutionChange{Execution: &x, ConfigVersion: &version}, "codex", infos)
			check(t, err)
			if w.Version != 0 || w.ConfigVersion != 1 || in.Plan.Agent.Name != "claude" || a.Model != "first" || a.Effort != "medium" {
				t.Fatal(w, a)
			}
			return checkpoint(false), tools.Write(job.Output, "draft")
		}
		if in.Work.Version != 1 || in.Work.ConfigVersion != 1 || a.Model != "later" || a.Effort != "low" || a.Name != "codex" {
			t.Fatal(in.Work, a)
		}
		return checkpoint(true), tools.Write(job.Output, "approved")
	}
	stepHost(t, s, host)
	stepHost(t, s, host)
	ws, err := s.Works()
	check(t, err)
	if ws[0].State != "completed" || ws[0].Version != 2 || calls != 2 {
		t.Fatal(ws)
	}
}
func TestExecutionChatResumeAndQuestion(t *testing.T) {
	s, _ := testStore(t)
	configureProjectProfile(t, s)
	infos := chatInfos()
	x := Execution{Profile: "team", Model: "custom", Effort: "medium"}
	input := ChatInput{Text: "ask me", Key: "e1", Thread: "a", Agent: "claude", Execution: x}
	_, err := s.Chat(input, infos)
	check(t, err)
	input.Execution.Effort = "low"
	if _, err = s.Chat(input, infos); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err = s.Enqueue(Event{Thread: "normal", Type: "user.message", Source: "other", Key: "e2", Execution: x, Payload: map[string]any{}}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	h := &chatHost{infos: infos, fn: func(in Turn, _ *Tools) (Output, error) {
		if in.Management == nil || in.Management.Developer != "codex" || in.Agent != "claude" || in.Plan.Agent.Model != "custom" || in.Plan.Agent.Effort != "medium" {
			t.Fatal(in.Plan)
		}
		if in.Event.Type == "user.message" {
			q := askCard()
			return Output{Outcome: "ask", Request: &q}, nil
		}
		return Output{Outcome: "send", Message: "ok"}, nil
	}}
	stepHost(t, s, h)
	qs, err := s.Questions()
	check(t, err)
	if len(qs) != 1 || qs[0].Execution != x {
		t.Fatal(qs)
	}
	_, err = s.Answer(qs[0].ID, reply(qs[0], "goods"))
	check(t, err)
	stepHost(t, s, h)
	item, err := s.ChatSession("a")
	check(t, err)
	if item.Execution != x || item.LastAgent != "claude" || item.Agent != "claude" || item.Model != "custom" || item.Effort != "medium" {
		t.Fatal(item)
	}
}
func TestExecutionTuneKeepsBindings(t *testing.T) {
	s, _ := testStore(t)
	configureProjectProfile(t, s)
	infos := chatInfos()
	view, err := s.RuntimeView("executions", "", "codex", infos)
	check(t, err)
	if p := view.Items.(map[string]Profile)["team"]; p.MCP != nil || p.Env != nil || p.Skills != nil || p.Instructions != nil {
		t.Fatal("bindings exposed")
	}
	body, err := json.Marshal(Execution{Provider: "claude", Model: "b", Effort: "low"})
	check(t, err)
	change := RuntimeChange{Op: "profile.tune", Name: "team", Revision: &view.Revision, Value: body}
	_, err = s.ChangeRuntime(change)
	check(t, err)
	if _, err = s.ChangeRuntime(change); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	cfg, err := loadRuntime(s.db)
	check(t, err)
	p := cfg.Profiles["team"]
	if p.Provider != "claude" || p.Effort != "low" || p.Model != "b" || p.Env["PROFILE_FLAG"] != "root" || len(p.Skills) != 1 || len(p.MCP) != 1 || len(p.Instructions) != 1 {
		t.Fatal(p)
	}
}
