package core

import (
	"errors"
	"testing"
)

func TestDiscoveryNewEffortsAndModelChanges(t *testing.T) {
	a := AgentInfo{Name: "codex", Model: "old", Effort: "max", Available: true, DynamicEffort: true}
	cfg := RuntimeConfig{Env: map[string]string{}, Skills: map[string]SkillPackage{}, MCP: map[string]MCPServer{}, Active: "dev", Profiles: map[string]Profile{"dev": {Provider: "codex", Model: "other"}}}
	if p, err := cfg.executionPlan("codex", []AgentInfo{a}, Execution{}); err != nil || p.Agent.Effort != "" {
		t.Fatal("profile inherited incompatible effort", p.Agent, err)
	}
	cfg.Profiles["dev"] = Profile{Provider: "codex", Model: "new", Effort: "next_level"}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		x    Execution
		want string
	}{
		{Execution{}, "next_level"},
		{Execution{Model: "new"}, "next_level"},
		{Execution{Model: "unrelated"}, ""},
		{Execution{Model: "unrelated", Effort: "future"}, "future"},
	} {
		p, err := cfg.executionPlan("codex", []AgentInfo{a}, tc.x)
		if err != nil || p.Agent.Effort != tc.want {
			t.Fatal(p.Agent, err)
		}
	}
	for _, raw := range []string{"--evil", "left right", "bad\nnew", "\x1b[0m", "x;rm"} {
		if _, err := cfg.executionPlan("codex", []AgentInfo{a}, Execution{Effort: raw}); !errors.Is(err, ErrInvalid) {
			t.Fatal(raw, err)
		}
	}
}
