package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
)

func TestDiscoverInstallationAndAccountChanges(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root)
	t.Setenv("ALWAYSON_AGY_BIN", "")
	for _, k := range []string{"CODEX", "CLAUDE", "CODEBUDDY", "QODERCLI"} {
		t.Setenv("ALWAYSON_"+k+"_BIN", filepath.Join(root, "missing"))
	}
	t.Setenv("ALWAYSON_CODEBUDDY_EFFORT", "")
	t.Setenv("ALWAYSON_CODEX_EFFORT", "")
	h, err := NewHost("agy", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "agy")
	read := func(kind string) core.Capability {
		t.Helper()
		c, err := h.Discover(t.Context(), kind, "agy")
		if err != nil || len(c) != 1 || c[0].CheckedAt.IsZero() {
			t.Fatal(err, c)
		}
		return c[0]
	}
	if read("models").Available {
		t.Fatal("phantom install")
	}
	install := func(id string) {
		script := `#!/bin/sh
case "$1" in
 models) printf '%s\tModel\n' '` + id + `' ;;
 --help) echo '  --effort  level (low|new_level)' >&2 ;;
 usage) echo '{"status":"SUCCESS","email":"user@example.invalid","command":{"data":{"groups":[{"description":"Models within this group: Example","buckets":[{"window":"5h","remaining_fraction":0},{"window":"weekly","remaining_fraction":0.65}]}]}}}' ;;
 *) exit 8;;
esac
`
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, model := range []string{"first", "second"} {
		install(model)
		c := read("models")
		if c.Status != "ok" || len(c.Models) != 1 || c.Models[0].ID != model || !slices.Equal(c.Efforts, []string{"low", "new_level"}) || len(c.Quotas) > 0 {
			t.Fatalf("stale or static discovery: %+v", c)
		}
	}
	q := read("quota")
	raw, _ := json.Marshal(q)
	if q.Status != "ok" || len(q.Models) != 0 || len(q.Quotas) != 2 || q.Quotas[0].Remaining != 0 || q.Quotas[1].Remaining != 65 || strings.Contains(string(raw), "example.invalid") {
		t.Fatal(string(raw))
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if a := read("models"); a.Status != "missing" || a.Available || len(a.Models) > 0 {
		t.Fatal(a)
	}
	if _, err := h.Discover(t.Context(), "models", "../agy"); !errors.Is(err, core.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := h.Run(t.Context(), core.Turn{Agent: "agy"}, nil); !errors.Is(err, core.ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestDiscoverCodexSeparateQueries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "codex")
	const script = `#!/bin/sh
[ "$1" = app-server ] || exit 1
while IFS= read -r line; do
 case "$line" in
 *'"method":"initialize"'*) echo '{"id":1,"result":{}}' ;;
 *'"method":"initialized"'*) : ;;
 *'"method":"model/list"'*) echo '{"id":2,"result":{"data":[{"id":"test-next","supportedReasoningEfforts":[{"reasoningEffort":"future"}]}]}}' ;;
 *'"method":"account/rateLimits/read"'*) echo '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":11,"windowDurationMins":10080}}}}' ;;
 *) exit 2;;
 esac
done
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALWAYSON_CODEX_BIN", path)
	h, err := NewHost("codex", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	models, err := h.Discover(t.Context(), "models", "codex")
	if err != nil || len(models) != 1 || len(models[0].Models) != 1 || !slices.Equal(models[0].Models[0].Efforts, []string{"future"}) || models[0].Source != "app-server" {
		t.Fatal(err, models)
	}
	quota, err := h.Discover(t.Context(), "quota", "codex")
	if err != nil || len(quota) != 1 || quota[0].Status != "partial" || len(quota[0].Quotas) != 1 || quota[0].Quotas[0].Window != "weekly" || quota[0].Quotas[0].Remaining != 89 {
		t.Fatal(err, quota)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if rows, _ := h.Discover(ctx, "models", "codex"); rows[0].Status != "timeout" || len(rows[0].Models) > 0 {
		t.Fatal(rows)
	}
}

func TestDiscoverSanitizesCapability(t *testing.T) {
	c := core.Capability{Models: []core.ModelOption{
		{ID: "ok", Label: "\x1b[1A", Efforts: []string{"new", "-invalid", "arg\nno", "new"}},
		{ID: "ok"}, {ID: "--force"}, {ID: "bad\x1b[0m"}, {ID: "a b"}, {ID: "other", Efforts: []string{}},
	}}
	normalizeCatalog(&c)
	if len(c.Models) != 2 || c.Models[0].Label != "" || !slices.Equal(c.Models[0].Efforts, []string{"new"}) || c.Models[1].Efforts == nil {
		t.Fatal(c)
	}
}
