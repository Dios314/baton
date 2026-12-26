package agent

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"alwayson/internal/core"
)

func TestDiscoverCodeBuddyACPRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "codebuddy")
	t.Setenv("PATH", dir)
	t.Setenv("ALWAYSON_CODEBUDDY_BIN", path)
	t.Setenv("ALWAYSON_CODEBUDDY_MODEL", "")
	t.Setenv("ALWAYSON_CODEBUDDY_EFFORT", "")
	t.Setenv("ALWAYSON_CODEX_EFFORT", "")
	h, err := NewHost("codebuddy", time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	install := func(levels, models string) {
		t.Helper()
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(models)); err != nil {
			t.Fatal(err)
		}
		script := `#!/bin/sh
case "$1" in
--help)
  echo '--model <model> Currently supported: (help-only)'
  echo '--effort <level> Reasoning effort level (` + levels + `)'
  ;;
--acp)
  IFS= read -r request || exit 1
  case "$request" in *'"method":"initialize"'*) ;; *) exit 2 ;; esac
  echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
  IFS= read -r request || exit 1
  case "$request" in *'"method":"session/new"'*) ;; *) exit 3 ;; esac
  echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"test","models":` + compact.String() + `}}'
  ;;
*) exit 4 ;;
esac
`
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	check := func(efforts []string, models []core.ModelOption) {
		t.Helper()
		rows, err := h.Discover(t.Context(), "models", "codebuddy")
		if err != nil || len(rows) != 1 {
			t.Fatalf("Discover = %+v, %v", rows, err)
		}
		got := rows[0]
		if got.Name != "codebuddy" || !got.Available || got.Status != "ok" || got.Source != "acp" {
			t.Fatalf("expected CodeBuddy ACP discovery, got %+v", got)
		}
		if !slices.Equal(got.Efforts, efforts) || !reflect.DeepEqual(got.Models, models) {
			t.Fatalf("got efforts %v, models %+v; want efforts %v, models %+v", got.Efforts, got.Models, efforts, models)
		}
	}

	install("low, high, max, enabled", `{
		"currentModelId":"stable",
		"availableModels":[
			{"modelId":"stable","name":"Stable","_meta":{"supportsReasoning":true,
				"effortOptions":[{"value":"enabled"},{"value":"low"},{"value":"ultra"},{"value":"high"}]}},
			{"modelId":"retired","_meta":{"effortOptions":[{"value":"max"}]}}
		]}`)
	check([]string{"low", "high", "max"}, []core.ModelOption{
		{ID: "stable", Label: "Stable", Default: true, Efforts: []string{"low", "high"}},
		{ID: "retired", Efforts: []string{"max"}},
	})

	// Keep the host and binary path. Both the CLI levels and the ACP catalog change.
	install("medium, future, enabled", `{
		"currentModelId":"added",
		"availableModels":[
			{"modelId":"stable","name":"Stable","_meta":{"supportsReasoning":true,
				"effortOptions":[{"value":"high"},{"value":"medium"},{"value":"enabled"}]}},
			{"modelId":"added","_meta":{"effortOptions":[{"value":"future"}]}}
		]}`)
	check([]string{"medium", "future"}, []core.ModelOption{
		{ID: "stable", Label: "Stable", Efforts: []string{"medium"}},
		{ID: "added", Default: true, Efforts: []string{"future"}},
	})
}
