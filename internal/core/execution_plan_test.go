package core

import (
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"
)

func execChoices() []AgentInfo {
	return []AgentInfo{
		{Name: "codex", Available: true, Model: "host-codex", Effort: "low"},
		{Name: "claude", Available: true, Model: "host-claude", Effort: "high"},
		{Name: "codebuddy", Available: true, Model: "host-cb", Effort: "low"},
		{Name: "agy", Available: true, Model: "host-agy", Effort: "medium"},
		{Name: "qodercli", Available: false, Model: "host-qoder", Effort: "low"},
	}
}

func execConfig() RuntimeConfig {
	return RuntimeConfig{
		Env: map[string]string{"PROJECT": "on", "SHARED": "project"},
		Skills: map[string]SkillPackage{
			"base-skill": {Version: "1", Files: map[string]string{"SKILL.md": "# base"}},
			"alt-skill":  {Version: "2", Files: map[string]string{"SKILL.md": "# alt", "extra.txt": "extra"}},
		},
		MCP: map[string]MCPServer{
			"base-mcp": {Type: "http", URL: "https://example.test/base"},
			"alt-mcp": {
				Type:    "stdio",
				Command: "alt-server",
				Args:    []string{"--stdio"},
				Env:     map[string]string{"MCP_FLAG": "alt"},
				Headers: map[string]string{"X-Test": "alt"},
			},
		},
		Profiles: map[string]Profile{
			"active": {
				Provider: "codex", Model: "active-model", Effort: "high",
				Env:    map[string]string{"PROFILE": "active", "SHARED": "active"},
				Skills: []string{"base-skill"}, MCP: []string{"base-mcp"}, Instructions: []string{"AGENTS.md"},
			},
			"alt": {
				Provider: "claude", Model: "alt-model", Effort: "max",
				Env:    map[string]string{"PROFILE": "alt"},
				Skills: []string{"alt-skill"}, MCP: []string{"alt-mcp"}, Instructions: []string{"goal.md"},
			},
			"cb": {
				Provider: "codebuddy", Model: "old-cb", Effort: "low",
				Env: map[string]string{"CB": "1"},
			},
			"cb-deep": {
				Provider: "codebuddy", Model: "deepseek-v4.1-flash", Effort: "high",
			},
			"inherit": {
				Model: "inherit-model", Skills: []string{"alt-skill"}, MCP: []string{"alt-mcp"}, Instructions: []string{"goal.md"},
			},
			"unavailable": {Provider: "qodercli", Model: "qoder-model"},
		},
		Active: "active",
	}
}

func TestExecutionPlanDefaultPathAndProjectAgent(t *testing.T) {
	cfg, choices := execConfig(), execChoices()
	want := cfg.plan(cfg.Active, "codex", choices)
	want.projectAgent = want.Agent.Name
	got, err := cfg.executionPlan("codex", choices, Execution{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("default execution plan = %+v, want %+v", got, want)
	}
	if got.projectAgent != "codex" || got.Profile != "active" || got.Agent.Model != "active-model" || got.Agent.Effort != "high" {
		t.Fatalf("unexpected default plan %+v", got)
	}
	if got.Env["SHARED"] != "active" || got.Env["PROFILE"] != "active" || len(got.Skills) != 1 || len(got.MCP) != 1 || !reflect.DeepEqual(got.Instructions, []string{"AGENTS.md"}) {
		t.Fatalf("default plan lost active bindings %+v", got)
	}

	// With no active profile the old default path resolves the project agent.
	plain := RuntimeConfig{
		Env: map[string]string{"PROJECT": "on"}, Skills: map[string]SkillPackage{},
		MCP: map[string]MCPServer{}, Profiles: map[string]Profile{},
	}
	got, err = plain.executionPlan("codex", choices, Execution{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Profile != "" || got.projectAgent != "codex" || got.Agent.Name != "codex" || got.Agent.Model != "host-codex" || got.Agent.Effort != "low" {
		t.Fatalf("unexpected plain default plan %+v", got)
	}
	if !reflect.DeepEqual(got.Env, plain.Env) || len(got.Skills) != 0 || len(got.MCP) != 0 {
		t.Fatalf("plain default plan bindings %+v", got)
	}
}

func TestExecutionPlanProfileReplaceBindingsAndProjectAgent(t *testing.T) {
	cfg, choices := execConfig(), execChoices()
	got, err := cfg.executionPlan("agy", choices, Execution{Profile: "alt"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Profile != "alt" || got.Agent.Name != "claude" || got.Agent.Model != "alt-model" || got.Agent.Effort != "max" || !got.Agent.Available {
		t.Fatalf("profile override agent %+v profile %q", got.Agent, got.Profile)
	}
	// projectAgent stays the original project default developer, not the selected profile's agent.
	if got.projectAgent != "codex" {
		t.Fatalf("projectAgent = %q, want original codex", got.projectAgent)
	}
	wantEnv := map[string]string{"PROJECT": "on", "SHARED": "project", "PROFILE": "alt"}
	if !reflect.DeepEqual(got.Env, wantEnv) {
		t.Fatalf("profile env = %v, want %v", got.Env, wantEnv)
	}
	if len(got.Skills) != 1 || got.Skills["alt-skill"].Files["extra.txt"] != "extra" {
		t.Fatalf("profile skills = %+v", got.Skills)
	}
	if len(got.MCP) != 1 || got.MCP["alt-mcp"].Command != "alt-server" {
		t.Fatalf("profile MCP = %+v", got.MCP)
	}
	if !reflect.DeepEqual(got.Instructions, []string{"goal.md"}) {
		t.Fatalf("profile instructions = %v", got.Instructions)
	}

	// Without an active profile the project developer is the fallback agent.
	noActive := RuntimeConfig{
		Env: map[string]string{"PROJECT": "on"}, Skills: cfg.Skills, MCP: cfg.MCP,
		Profiles: cfg.Profiles,
	}
	got, err = noActive.executionPlan("agy", choices, Execution{Profile: "alt"})
	if err != nil {
		t.Fatal(err)
	}
	if got.projectAgent != "agy" || got.Agent.Name != "claude" {
		t.Fatalf("fallback projectAgent = %q, agent = %q", got.projectAgent, got.Agent.Name)
	}

	// A profile without provider inherits the fallback provider and host defaults.
	got, err = noActive.executionPlan("codex", choices, Execution{Profile: "inherit"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Name != "codex" || got.Agent.Model != "inherit-model" || got.Agent.Effort != "low" || got.Profile != "inherit" || got.projectAgent != "codex" {
		t.Fatalf("inherited provider plan %+v", got)
	}
	if len(got.Skills) != 1 || got.Skills["alt-skill"].Files["SKILL.md"] != "# alt" || len(got.MCP) != 1 {
		t.Fatalf("inherited provider bindings %+v", got)
	}
}

func TestExecutionPlanProviderPriorityAndBindings(t *testing.T) {
	cfg, choices := execConfig(), execChoices()

	// Same provider inherits the selected profile's model and effort.
	got, err := cfg.executionPlan("claude", choices, Execution{Profile: "alt", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Name != "claude" || got.Agent.Model != "alt-model" || got.Agent.Effort != "max" || got.Profile != "alt" {
		t.Fatalf("same provider did not inherit profile model/effort: %+v", got)
	}
	if got.Env["PROFILE"] != "alt" || got.Skills["alt-skill"].Files["SKILL.md"] != "# alt" || got.MCP["alt-mcp"].Command != "alt-server" {
		t.Fatalf("same provider lost profile bindings: %+v", got)
	}

	// A different provider uses host defaults while keeping profile bindings.
	got, err = cfg.executionPlan("claude", choices, Execution{Profile: "alt", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Name != "codex" || got.Agent.Model != "host-codex" || got.Agent.Effort != "low" || got.Profile != "alt" {
		t.Fatalf("different provider agent = %+v profile %q", got.Agent, got.Profile)
	}
	if got.projectAgent != "codex" || got.Env["PROFILE"] != "alt" || got.Skills["alt-skill"].Files["extra.txt"] != "extra" || got.MCP["alt-mcp"].Command != "alt-server" || !reflect.DeepEqual(got.Instructions, []string{"goal.md"}) {
		t.Fatalf("different provider lost profile bindings: %+v", got)
	}

	// Empty provider inherits the active profile; switching away keeps active bindings.
	got, err = cfg.executionPlan("codex", choices, Execution{Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Name != "claude" || got.Agent.Model != "host-claude" || got.Agent.Effort != "high" || got.Profile != "active" || got.Env["PROFILE"] != "active" || got.Skills["base-skill"].Files["SKILL.md"] != "# base" || got.MCP["base-mcp"].URL != "https://example.test/base" {
		t.Fatalf("active profile provider switch = %+v", got)
	}
	if _, ok := got.Skills["alt-skill"]; ok {
		t.Fatal("active plan leaked alt skill")
	}
	if _, ok := got.MCP["alt-mcp"]; ok {
		t.Fatal("active plan leaked alt MCP")
	}
	got, err = cfg.executionPlan("codex", choices, Execution{Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Model != "active-model" || got.Agent.Effort != "high" {
		t.Fatalf("same active provider did not inherit active model/effort: %+v", got.Agent)
	}
}

func TestExecutionPlanModelAndEffortOverrides(t *testing.T) {
	cfg, choices := execConfig(), execChoices()

	// Model and effort overrides are last and keep non-CodeBuddy effort unless overridden.
	got, err := cfg.executionPlan("codex", choices, Execution{Model: "override-model"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Name != "codex" || got.Agent.Model != "override-model" || got.Agent.Effort != "high" || got.Profile != "active" {
		t.Fatalf("model override = %+v", got.Agent)
	}
	got, err = cfg.executionPlan("codex", choices, Execution{Model: "override-model", Effort: "medium"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Model != "override-model" || got.Agent.Effort != "medium" {
		t.Fatalf("model+effort override = %+v", got.Agent)
	}
	got, err = cfg.executionPlan("codex", choices, Execution{Provider: "claude", Model: "claude-model", Effort: "low"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Name != "claude" || got.Agent.Model != "claude-model" || got.Agent.Effort != "low" {
		t.Fatalf("provider+model+effort override = %+v", got.Agent)
	}

	// CodeBuddy model switches clear the previous model's effort.
	got, err = cfg.executionPlan("codex", choices, Execution{Profile: "cb", Model: "other-cb"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Model != "other-cb" || got.Agent.Effort != "" {
		t.Fatalf("codebuddy switch did not clear effort: %+v", got.Agent)
	}
	// deepseek-v4.1-flash gets default max, but explicit effort still wins.
	got, err = cfg.executionPlan("codex", choices, Execution{Profile: "cb", Model: "deepseek-v4.1-flash"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Model != "deepseek-v4.1-flash" || got.Agent.Effort != "max" {
		t.Fatalf("codebuddy deepseek default = %+v", got.Agent)
	}
	got, err = cfg.executionPlan("codex", choices, Execution{Profile: "cb", Model: "deepseek-v4.1-flash", Effort: "low"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Model != "deepseek-v4.1-flash" || got.Agent.Effort != "low" {
		t.Fatalf("explicit effort did not beat deepseek default: %+v", got.Agent)
	}
	// Same CodeBuddy model is not a switch.
	got, err = cfg.executionPlan("codex", choices, Execution{Profile: "cb", Model: "old-cb"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Model != "old-cb" || got.Agent.Effort != "low" {
		t.Fatalf("same codebuddy model cleared effort: %+v", got.Agent)
	}
	got, err = cfg.executionPlan("codex", choices, Execution{Profile: "cb-deep", Model: "deepseek-v4.1-flash"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Effort != "high" {
		t.Fatalf("same deepseek model replaced explicit profile effort: %+v", got.Agent)
	}
	got, err = cfg.executionPlan("codex", choices, Execution{Profile: "cb-deep", Model: "other-cb"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Effort != "" {
		t.Fatalf("leaving deepseek did not clear effort: %+v", got.Agent)
	}
	// Switching provider to CodeBuddy then overriding its model uses the same rule.
	got, err = cfg.executionPlan("codex", choices, Execution{Provider: "codebuddy", Model: "deepseek-v4.1-flash"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Name != "codebuddy" || got.Agent.Model != "deepseek-v4.1-flash" || got.Agent.Effort != "max" || got.Env["PROFILE"] != "active" {
		t.Fatalf("provider+codebuddy model switch = %+v", got)
	}
	got, err = cfg.executionPlan("codex", choices, Execution{Provider: "codebuddy"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Model != "host-cb" || got.Agent.Effort != "low" {
		t.Fatalf("codebuddy provider should keep host defaults: %+v", got.Agent)
	}
}

func TestExecutionPlanIsolation(t *testing.T) {
	cfg, choices := execConfig(), execChoices()
	before := fingerprint(cfg)
	first, err := cfg.executionPlan("codex", choices, Execution{Profile: "alt"})
	if err != nil {
		t.Fatal(err)
	}
	first.Env["PROJECT"] = "mutated"
	first.Env["NEW"] = "mutated"
	first.Skills["alt-skill"].Files["SKILL.md"] = "mutated"
	first.MCP["alt-mcp"].Args[0] = "mutated"
	first.MCP["alt-mcp"].Env["MCP_FLAG"] = "mutated"
	first.MCP["alt-mcp"].Headers["X-Test"] = "mutated"
	first.Instructions[0] = "mutated"
	if fingerprint(cfg) != before {
		t.Fatal("executionPlan result shares mutable state with configuration")
	}
	second, err := cfg.executionPlan("codex", choices, Execution{Profile: "alt"})
	if err != nil {
		t.Fatal(err)
	}
	if second.Env["PROJECT"] != "on" || second.Env["PROFILE"] != "alt" || second.Skills["alt-skill"].Files["SKILL.md"] != "# alt" ||
		second.MCP["alt-mcp"].Args[0] != "--stdio" || second.MCP["alt-mcp"].Env["MCP_FLAG"] != "alt" ||
		second.MCP["alt-mcp"].Headers["X-Test"] != "alt" || second.Instructions[0] != "goal.md" {
		t.Fatalf("later plan observed mutation: %+v", second)
	}
	active, err := cfg.executionPlan("codex", choices, Execution{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Active != "active" || cfg.Profiles["alt"].Model != "alt-model" || !maps.Equal(cfg.Profiles["alt"].Env, map[string]string{"PROFILE": "alt"}) {
		t.Fatalf("config mutated: %+v", cfg)
	}
	if active.Env["SHARED"] != "active" || !reflect.DeepEqual(active.Instructions, []string{"AGENTS.md"}) {
		t.Fatalf("active plan changed after alt plan: %+v", active)
	}
}

func TestExecutionPlanValidationErrors(t *testing.T) {
	cfg, choices := execConfig(), execChoices()

	// Missing profile never silently falls back to the default.
	for _, c := range []struct {
		name     string
		cfg      RuntimeConfig
		fallback string
		x        Execution
		is       error
	}{
		{"missing override profile", cfg, "codex", Execution{Profile: "missing"}, ErrInvalid},
		{"missing active profile", RuntimeConfig{Profiles: map[string]Profile{}, Active: "gone"}, "codex", Execution{}, ErrInvalid},
		{"default literal provider", cfg, "codex", Execution{Provider: "default"}, ErrInvalid},
		{"unknown provider", cfg, "codex", Execution{Provider: "missing"}, ErrInvalid},
		{"unavailable provider", cfg, "codex", Execution{Provider: "qodercli"}, ErrUnavailable},
		{"explicit profile unavailable provider", cfg, "codex", Execution{Profile: "unavailable"}, ErrUnavailable},
		{"other invalid effort codex", cfg, "codex", Execution{Effort: "extreme"}, ErrInvalid},
		{"invalid effort after provider switch", cfg, "codex", Execution{Provider: "claude", Effort: "xhigh"}, ErrInvalid},
		{"invalid codebuddy effort", cfg, "codex", Execution{Provider: "codebuddy", Effort: "none"}, ErrInvalid},
		{"invalid effort with no provider", RuntimeConfig{}, "", Execution{Effort: "high"}, ErrInvalid},
	} {
		_, err := c.cfg.executionPlan(c.fallback, choices, c.x)
		if !errors.Is(err, c.is) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.is)
		}
	}

	// Explicit "default" is not an inherit alias even if a provider has that name.
	withDefault := append(execChoices(), AgentInfo{Name: "default", Available: true, Model: "d", Effort: "low"})
	if _, err := cfg.executionPlan("codex", withDefault, Execution{Provider: "default"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("literal default provider accepted: %v", err)
	}
	if _, err := cfg.executionPlan("codex", choices, Execution{Provider: ""}); err != nil {
		t.Fatalf("empty provider should inherit: %v", err)
	}

	// Model names: no leading hyphen, whitespace, control characters, or >200 bytes.
	valid := []string{"", "m", "deepseek-v4.1-flash", "a-b.c_d:9", "gpt-6.3-astra", strings.Repeat("a", 200)}
	for _, model := range valid {
		if !ValidModelID(model) {
			t.Errorf("model %q should be valid", model)
		}
	}
	if _, err := cfg.executionPlan("codex", choices, Execution{Model: strings.Repeat("a", 200)}); err != nil {
		t.Fatalf("200-byte model rejected: %v", err)
	}
	invalidModels := []string{
		"-model", "-", "--double", "has space", " leading", "trailing ", "tab\tmodel",
		"line\nmodel", "carriage\rmodel", "null\x00model", "control\x1fmodel", "del\x7fmodel",
		"nbsp\u00a0model", "unicode\u0085model", strings.Repeat("a", 201),
	}
	for _, model := range invalidModels {
		if ValidModelID(model) {
			t.Errorf("model %q should be invalid", model)
		}
		_, err := cfg.executionPlan("codex", choices, Execution{Model: model})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("model %q: err = %v, want ErrInvalid", model, err)
		}
	}

	// Effort is checked against the final provider, not the profile's original one.
	if _, err := cfg.executionPlan("codex", choices, Execution{Profile: "alt", Provider: "codex", Effort: "ultra"}); err != nil {
		t.Fatalf("codex ultra should be valid: %v", err)
	}
	if _, err := cfg.executionPlan("codex", choices, Execution{Profile: "alt", Provider: "codex", Effort: "xhigh"}); err != nil {
		t.Fatalf("codex xhigh should be valid: %v", err)
	}
	if _, err := cfg.executionPlan("codex", choices, Execution{Profile: "alt", Provider: "codex"}); err != nil {
		t.Fatalf("switching to codex should keep valid host effort: %v", err)
	}
	// Invalid profile declarations constructed directly are rejected by final validation.
	badModel := execConfig()
	badModel.Profiles["active"] = Profile{Provider: "codex", Model: "bad model", Effort: "high"}
	if _, err := badModel.executionPlan("codex", choices, Execution{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid final model accepted: %v", err)
	}
	badEffort := execConfig()
	badEffort.Profiles["active"] = Profile{Provider: "claude", Model: "m", Effort: "xhigh"}
	if _, err := badEffort.executionPlan("codex", choices, Execution{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid final effort accepted: %v", err)
	}
}
