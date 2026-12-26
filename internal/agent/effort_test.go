package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
)

func effortFixture(t *testing.T, provider, model, effort string) (*Host, *core.Store, string) {
	t.Helper()
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	bin := filepath.Join(dir, provider)
	script := "#!/bin/sh\nset -eu\n" +
		"printf '%s' \"$*\" > \"$EFFORT_ARGS_FILE\"\n" +
		"cat >/dev/null\n" +
		"echo output > artifacts/final.txt\n" +
		"cat <<'RESULT'\n" +
		`[{"type":"result","subtype":"success","session_id":"sid","result":"done","usage":{"total_tokens":5}}]` + "\n" +
		"RESULT\n"
	if provider == "codex" {
		script = "#!/bin/sh\nset -eu\n" +
			"printf '%s' \"$*\" > \"$EFFORT_ARGS_FILE\"\n" +
			"cat >/dev/null\n" +
			"echo output > artifacts/final.txt\n" +
			"cat <<'RESULT'\n" +
			"{\"type\":\"thread.started\",\"thread_id\":\"sid\"}\n" +
			"{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"done\"}}\n" +
			"{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":2,\"output_tokens\":3}}\n" +
			"RESULT\n"
	}
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EFFORT_ARGS_FILE", argsFile)
	t.Setenv("ALWAYSON_CODEX_EFFORT", "")
	t.Setenv("ALWAYSON_CODEBUDDY_EFFORT", "")
	t.Setenv("ALWAYSON_CODEX_MODEL", "")
	t.Setenv("ALWAYSON_CODEBUDDY_MODEL", "")
	if provider == "codex" {
		t.Setenv("ALWAYSON_CODEX_EFFORT", effort)
	} else if provider == "codebuddy" {
		t.Setenv("ALWAYSON_CODEBUDDY_EFFORT", effort)
	}
	t.Setenv("ALWAYSON_"+strings.ToUpper(provider)+"_BIN", bin)
	t.Setenv("ALWAYSON_"+strings.ToUpper(provider)+"_MODEL", model)
	h, err := NewHost(provider, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s, err := core.New(t.TempDir(), "p", "test", "demo", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.Enqueue(core.Event{Thread: "main", Key: "once", Type: "user.message", Source: "test", Payload: map[string]any{"text": "hello"}}); err != nil {
		t.Fatal(err)
	}
	return h, s, argsFile
}

func agentEffort(h *Host, name string) (string, string, bool) {
	for _, info := range h.Agents() {
		if info.Name == name {
			return info.Model, info.Effort, info.Available
		}
	}
	return "", "", false
}

func TestCodeBuddyEffortValidation(t *testing.T) {
	for _, bad := range []string{"none", "ultra", "persistent", "MAX", "invalid"} {
		t.Run("bad_"+bad, func(t *testing.T) {
			t.Setenv("ALWAYSON_CODEBUDDY_EFFORT", bad)
			if _, err := NewHost("codebuddy", time.Second); err == nil || !strings.Contains(err.Error(), "ALWAYSON_CODEBUDDY_EFFORT") {
				t.Fatalf("expected invalid ALWAYSON_CODEBUDDY_EFFORT, got %v", err)
			}
			t.Setenv("ALWAYSON_CODEX_EFFORT", "")
			if _, err := NewHost("codex", time.Second); err == nil {
				t.Fatal("invalid CodeBuddy effort must fail startup even for another provider")
			}
		})
	}
	for _, ok := range []string{"minimal", "low", "medium", "high", "xhigh", "max"} {
		t.Run("ok_"+ok, func(t *testing.T) {
			t.Setenv("ALWAYSON_CODEBUDDY_EFFORT", ok)
			t.Setenv("ALWAYSON_CODEBUDDY_MODEL", "deepseek-v4.1-flash")
			h, err := NewHost("codebuddy", time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if got := h.Agents(); len(got) != 5 {
				t.Fatalf("agents: %+v", got)
			}
			if _, effort, _ := agentEffort(h, "codebuddy"); effort != ok {
				t.Fatalf("effort = %q, want %q", effort, ok)
			}
		})
	}
}

func TestCodeBuddyFlashDefaultsToMax(t *testing.T) {
	h, s, argsFile := effortFixture(t, "codebuddy", "deepseek-v4.1-flash", "")
	if model, effort, available := agentEffort(h, "codebuddy"); model != "deepseek-v4.1-flash" || effort != "max" || !available {
		t.Fatalf("agent info = model %q effort %q available %v", model, effort, available)
	}
	if _, err := s.Step(t.Context(), h, nil); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "--model deepseek-v4.1-flash") || !strings.Contains(string(args), "--effort max") {
		t.Fatalf("launch args = %q", args)
	}
	if strings.Count(string(args), "--effort") != 1 {
		t.Fatalf("duplicate effort in launch args = %q", args)
	}
	runs, err := s.Runs()
	if err != nil || len(runs) != 1 {
		t.Fatal(runs, err)
	}
	run := runs[0]
	if run.Agent != "codebuddy" || run.Model != "deepseek-v4.1-flash" || run.Effort != "max" ||
		run.Session != "sid" || run.Tokens != 5 || !run.UsageReported {
		t.Fatalf("run receipt = %+v", run)
	}
	doc, content, err := s.File("artifacts/final.txt")
	if err != nil || content != "output\n" || doc.Source != run.ID {
		t.Fatalf("artifact receipt = %+v, %q, %v", doc, content, err)
	}
}

func TestCodeBuddyExplicitEffortOverridesDefault(t *testing.T) {
	h, s, argsFile := effortFixture(t, "codebuddy", "deepseek-v4.1-flash", "low")
	if _, effort, _ := agentEffort(h, "codebuddy"); effort != "low" {
		t.Fatalf("effort = %q", effort)
	}
	if _, err := s.Step(t.Context(), h, nil); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "--effort low") || strings.Contains(string(args), "--effort max") {
		t.Fatalf("launch args = %q", args)
	}
	runs, err := s.Runs()
	if err != nil || len(runs) != 1 || runs[0].Effort != "low" {
		t.Fatal(runs, err)
	}
}

func TestOtherCodeBuddyModelDoesNotForceMax(t *testing.T) {
	h, s, argsFile := effortFixture(t, "codebuddy", "glm-5", "")
	if _, effort, _ := agentEffort(h, "codebuddy"); effort != "" {
		t.Fatalf("unexpected default effort %q", effort)
	}
	if _, err := s.Step(t.Context(), h, nil); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(args), "--effort") {
		t.Fatalf("unexpected effort arg in %q", args)
	}
	runs, err := s.Runs()
	if err != nil || len(runs) != 1 || runs[0].Effort != "" {
		t.Fatal(runs, err)
	}
}

func TestOtherCodeBuddyModelExplicitEffort(t *testing.T) {
	h, s, argsFile := effortFixture(t, "codebuddy", "glm-5", "high")
	if _, effort, _ := agentEffort(h, "codebuddy"); effort != "high" {
		t.Fatalf("effort = %q", effort)
	}
	if _, err := s.Step(t.Context(), h, nil); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "--effort high") {
		t.Fatalf("launch args = %q", args)
	}
	runs, err := s.Runs()
	if err != nil || len(runs) != 1 || runs[0].Effort != "high" {
		t.Fatal(runs, err)
	}
}

func TestCodexEffortBehaviorPreserved(t *testing.T) {
	h, s, argsFile := effortFixture(t, "codex", "gpt-6.3-astra", "max")
	if model, effort, _ := agentEffort(h, "codex"); model != "gpt-6.3-astra" || effort != "max" {
		t.Fatalf("codex info = model %q effort %q", model, effort)
	}
	if _, err := s.Step(t.Context(), h, nil); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "--model gpt-6.3-astra --effort max -") {
		t.Fatalf("codex launch args = %q", args)
	}
	runs, err := s.Runs()
	if err != nil || len(runs) != 1 || runs[0].Agent != "codex" || runs[0].Effort != "max" {
		t.Fatal(runs, err)
	}
}
