package core

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

type chatHost struct {
	mu      sync.Mutex
	infos   []AgentInfo
	fn      func(Turn, *Tools) (Output, error)
	turns   []Turn
	timeout time.Duration
}

func (h *chatHost) Name() string { return "codex" }
func (h *chatHost) Timeout() time.Duration {
	if h.timeout <= 0 {
		return time.Minute
	}
	return h.timeout
}
func (h *chatHost) setAgent(name string, available bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.infos {
		if h.infos[i].Name == name {
			h.infos[i].Available = available
		}
	}
}
func (h *chatHost) Agents() []AgentInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]AgentInfo(nil), h.infos...)
}
func (h *chatHost) Run(_ context.Context, in Turn, t *Tools) (Output, error) {
	h.mu.Lock()
	h.turns = append(h.turns, in)
	h.mu.Unlock()
	return h.fn(in, t)
}
func (h *chatHost) lastTurn() Turn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.turns[len(h.turns)-1]
}
func chatInfos() []AgentInfo {
	return []AgentInfo{
		{Name: "codex", Available: true, Model: "host-codex", Effort: "low"},
		{Name: "claude", Available: true, Model: "host-claude", Effort: "high"},
		{Name: "qodercli", Available: true, Model: "host-qoder"},
		{Name: "codebuddy", Available: false},
		{Name: "agy", Available: true},
	}
}
func configureProjectProfile(t *testing.T, s *Store) {
	t.Helper()
	raw := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		check(t, err)
		return b
	}
	_, err := s.ChangeRuntime(RuntimeChange{Op: "env.set", Name: "PROJECT_FLAG", Value: raw("on")})
	check(t, err)
	_, err = s.ChangeRuntime(RuntimeChange{Op: "skill.install", Name: "notes", Value: raw(SkillPackage{Files: map[string]string{"SKILL.md": "# notes"}})})
	check(t, err)
	_, err = s.ChangeRuntime(RuntimeChange{Op: "mcp.add", Name: "docs", Value: raw(MCPServer{Type: "http", URL: "https://example.test/mcp"})})
	check(t, err)
	_, err = s.ChangeRuntime(RuntimeChange{Op: "profile.put", Name: "team", Value: raw(Profile{
		Provider: "codex", Model: "profile-model", Effort: "high",
		Env: map[string]string{"PROFILE_FLAG": "root"}, Skills: []string{"notes"}, MCP: []string{"docs"}, Instructions: []string{"AGENTS.md"},
	})})
	check(t, err)
	_, err = s.ChangeRuntime(RuntimeChange{Op: "profile.use", Name: "team"})
	check(t, err)
	check(t, s.SetAgent("codex"))
}

func stepHost(t *testing.T, s *Store, a Agent) bool {
	t.Helper()
	ok, err := stepHostErr(t, s, a)
	check(t, err)
	return ok
}
func stepHostErr(t *testing.T, s *Store, a Agent) (bool, error) {
	t.Helper()
	return s.Step(t.Context(), a, nil)
}

func TestChatValidationAndIdempotency(t *testing.T) {
	s, _ := testStore(t)
	infos := chatInfos()
	for _, in := range []ChatInput{
		{Key: "k", Text: "   "},
		{Key: "  ", Text: "hello"},
		{Key: "k", Text: "hello", Agent: "/usr/bin/codex"},
		{Key: "k", Text: "hello", Agent: "unknown"},
	} {
		if _, err := s.Chat(in, infos); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Chat(%+v) = %v, want invalid", in, err)
		}
	}
	if _, err := s.Chat(ChatInput{Key: "k", Text: "hello", Agent: "codebuddy"}, infos); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unavailable agent: %v", err)
	}
	first, err := s.Chat(ChatInput{Key: "k", Text: "hello"}, infos)
	check(t, err)
	if first.Thread != "chat" || first.Type != "user.message" || first.Source != "chat" || first.ChatAgent != "default" || first.Payload["text"] != "hello" {
		t.Fatalf("unexpected chat entry %+v", first)
	}
	again, err := s.Chat(ChatInput{Thread: "chat", Key: "k", Text: "hello"}, infos)
	check(t, err)
	if again.ID != first.ID {
		t.Fatalf("retry created a new event: %s vs %s", again.ID, first.ID)
	}
	if _, err = s.Chat(ChatInput{Key: "k", Text: "hello", Agent: "claude"}, infos); !errors.Is(err, ErrConflict) {
		t.Fatalf("agent change replayed: %v", err)
	}
	if _, err = s.Chat(ChatInput{Key: "k", Text: "changed"}, infos); !errors.Is(err, ErrConflict) {
		t.Fatalf("text change replayed: %v", err)
	}
	other, err := s.Chat(ChatInput{Thread: "solo", Key: "k2", Text: "hi", Agent: "claude"}, infos)
	check(t, err)
	if other.Thread != "solo" || other.ChatAgent != "claude" {
		t.Fatalf("unexpected explicit chat %+v", other)
	}
	for _, e := range []Event{
		{Thread: "chat", Source: "web", Key: "forge1", Type: "user.message", Payload: map[string]any{"text": "x"}, ChatAgent: "claude"},
		{Thread: "chat", Source: "chat", Key: "forge2", Type: "user.message", Payload: map[string]any{"text": "x"}},
	} {
		if _, err = s.Enqueue(e); !errors.Is(err, ErrInvalid) {
			t.Fatalf("reserved event accepted: %+v %v", e, err)
		}
	}
}

func TestChatProfileSelectionAndIsolation(t *testing.T) {
	s, _ := testStore(t)
	configureProjectProfile(t, s)
	before, err := s.Info()
	check(t, err)
	cfgBefore, err := loadRuntime(s.db)
	check(t, err)
	host := &chatHost{infos: chatInfos(), fn: func(in Turn, _ *Tools) (Output, error) {
		return Output{Outcome: "send", Message: in.Agent}, nil
	}}
	run := func(in ChatInput) Run {
		t.Helper()
		_, err := s.Chat(in, host.Agents())
		check(t, err)
		stepHost(t, s, host)
		runs, e := s.Runs()
		check(t, e)
		return runs[0]
	}
	// Follow project and explicit same provider keep the profile model/effort.
	for _, in := range []ChatInput{
		{Key: "follow", Text: "a"},
		{Key: "same", Text: "b", Agent: "codex"},
	} {
		r := run(in)
		if r.Agent != "codex" || r.Model != "profile-model" || r.Effort != "high" {
			t.Fatalf("%s: unexpected runtime %s %s %s", in.Key, r.Agent, r.Model, r.Effort)
		}
		if r.Runtime == nil || r.Runtime.Profile != "team" || len(r.Runtime.Skills) != 2 || r.Runtime.MCP["docs"] == "" || len(r.Runtime.Env) != 2 || len(r.Runtime.Instructions) != 1 {
			t.Fatalf("%s: profile bindings missing %+v", in.Key, r.Runtime)
		}
	}
	// A different provider uses that host CLI's model/effort but keeps project bindings.
	r := run(ChatInput{Key: "other", Text: "c", Agent: "claude"})
	if r.Agent != "claude" || r.Model != "host-claude" || r.Effort != "high" {
		t.Fatalf("override runtime %s %s %s", r.Agent, r.Model, r.Effort)
	}
	if r.Runtime == nil || r.Runtime.Profile != "team" || len(r.Runtime.Env) != 2 || len(r.Runtime.Skills) != 2 || r.Runtime.MCP["docs"] == "" || len(r.Runtime.Instructions) != 1 {
		t.Fatalf("override lost bindings %+v", r.Runtime)
	}
	turn := host.lastTurn()
	if turn.Agent != "claude" || turn.Plan == nil || turn.Plan.Agent.Model != "host-claude" || turn.Plan.Env["PROJECT_FLAG"] != "on" || turn.Plan.Env["PROFILE_FLAG"] != "root" || turn.Plan.Skills["notes"].Files["SKILL.md"] == "" || turn.Plan.MCP["docs"].URL == "" {
		t.Fatalf("unexpected assembled turn %+v", turn.Plan)
	}
	// No global configuration was changed; ordinary work still follows the profile.
	after, err := s.Info()
	check(t, err)
	cfgAfter, err := loadRuntime(s.db)
	check(t, err)
	if after.Agent != before.Agent || after.Status != before.Status || cfgAfter.Active != "team" ||
		fingerprint(cfgAfter) != fingerprint(cfgBefore) || cfgAfter.Profiles["team"].Model != "profile-model" || cfgAfter.Profiles["team"].Provider != "codex" {
		t.Fatal("chat selection mutated project configuration")
	}
	plain, err := s.Enqueue(input("chat", "plain"))
	check(t, err)
	stepHost(t, s, host)
	if host.lastTurn().Event.ID != plain.ID || host.lastTurn().Agent != "codex" {
		t.Fatalf("plain event affected by chat: %s", host.lastTurn().Agent)
	}
	// Work continuation never applies a chat selection.
	s.EnableWork(true)
	if _, err = s.StartWork(WorkSpec{ID: "job", Thread: "chat", Goal: "deliver", Output: "artifacts/w.md", Contains: "DONE", MaxSteps: 1}); err != nil {
		t.Fatal(err)
	}
	host.fn = func(in Turn, tools *Tools) (Output, error) {
		if in.Work == nil {
			return Output{Outcome: "send", Message: "ok"}, nil
		}
		if err := tools.Write(in.Work.Output, "DONE"); err != nil {
			return Output{}, err
		}
		return Output{Outcome: "silent", Point: &Checkpoint{Summary: "done", Done: true}}, nil
	}
	stepHost(t, s, host)
	if in := host.lastTurn(); in.Work == nil || in.Agent != "codex" || in.Plan.Agent.Model != "profile-model" {
		t.Fatalf("work.continue got chat override: %+v", in)
	}
	// A known provider that is not installed fails instead of falling back.
	host.setAgent("qodercli", true)
	bad, err := s.Chat(ChatInput{Key: "missing", Text: "d", Agent: "qodercli"}, host.Agents())
	check(t, err)
	host.setAgent("qodercli", false)
	ok, err := stepHostErr(t, s, host)
	check(t, err)
	if ok {
		t.Fatal("run proceeded with an uninstalled provider")
	}
	ev, err := s.Event(bad.ID)
	check(t, err)
	if ev.State != "failed" || ev.Error == "" {
		t.Fatalf("missing provider event %+v", ev)
	}
	runs, err := s.Runs()
	check(t, err)
	if len(runs) == 1 || runs[0].Agent == "qodercli" {
		t.Fatalf("unexpected fallback run for missing provider: %+v", runs[0])
	}
	// Once installed, an explicit retry succeeds on the selected provider.
	host.setAgent("qodercli", true)
	check(t, s.Retry(bad.ID))
	stepHost(t, s, host)
	runs, err = s.Runs()
	check(t, err)
	if runs[0].Agent != "qodercli" || host.lastTurn().Agent != "qodercli" {
		t.Fatalf("retry used %s, want qodercli", runs[0].Agent)
	}
}

func TestChatQuestionRouting(t *testing.T) {
	s, _ := testStore(t)
	configureProjectProfile(t, s)
	host := &chatHost{infos: chatInfos(), fn: func(in Turn, _ *Tools) (Output, error) {
		if in.Event.Key == "ask" {
			a := askCard()
			return Output{Outcome: "ask", Request: &a}, nil
		}
		return Output{Outcome: "send", Message: "ok"}, nil
	}}
	_, err := s.Chat(ChatInput{Key: "ask", Text: "please ask", Agent: "claude"}, host.Agents())
	check(t, err)
	stepHost(t, s, host)
	qs, err := s.Questions()
	check(t, err)
	if len(qs) != 1 || qs[0].State != "open" || qs[0].ChatAgent != "claude" {
		t.Fatalf("question chat agent missing: %+v", qs)
	}
	q := qs[0]
	// The user switches the chat selection to codex while the old card is open.
	_, err = s.Chat(ChatInput{Key: "switch", Text: "use codex", Agent: "codex"}, host.Agents())
	check(t, err)
	stepHost(t, s, host)
	if host.lastTurn().Agent != "codex" {
		t.Fatalf("new chat selection did not switch: %s", host.lastTurn().Agent)
	}
	if _, err = s.Answer(q.ID, reply(q, "goods")); err != nil {
		t.Fatal(err)
	}
	stepHost(t, s, host)
	in := host.lastTurn()
	if in.Event.Type != "question.answered" || in.Agent != "claude" || in.Event.ChatAgent != "claude" {
		t.Fatalf("answer routed to %q event %+v", in.Agent, in.Event)
	}
	runs, err := s.Runs()
	check(t, err)
	if runs[0].Agent != "claude" || runs[0].Model != "host-claude" || runs[0].Runtime == nil || runs[0].Runtime.Profile != "team" {
		t.Fatalf("answer run %+v", runs[0])
	}
	// An ordinary question keeps an empty ChatAgent and uses the project agent.
	host.fn = func(in Turn, _ *Tools) (Output, error) {
		if in.Event.Source == "web" && in.Event.Key == "normal-ask" {
			a := askCard()
			a.Key = "normal-card"
			return Output{Outcome: "ask", Request: &a}, nil
		}
		return Output{Outcome: "send", Message: "ok"}, nil
	}
	push(t, s, "normal", "normal-ask")
	stepHost(t, s, host)
	if host.lastTurn().Agent != "codex" {
		t.Fatalf("ordinary ask used %s", host.lastTurn().Agent)
	}
	qs, err = s.Questions()
	check(t, err)
	var found bool
	for _, item := range qs {
		if item.Request.Key == "normal-card" {
			found = true
			if item.State != "open" || item.ChatAgent != "" {
				t.Fatalf("ordinary question got chat state/agent %+v", item)
			}
		}
	}
	if !found {
		t.Fatal("ordinary question not created")
	}
}
