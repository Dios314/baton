package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"alwayson/internal/core"
)

func wakeCheckHost(t *testing.T) *Host {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	return &Host{bash: bash}
}

func TestWakeCheckIsolatedBash(t *testing.T) {
	h := wakeCheckHost(t)
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	t.Setenv("BASH_ENV", "/missing")
	t.Setenv("BATON_API", "must-not-inherit")
	body := `set -eu
[[ $PWD == "$BATON_ROOT" && $AO_WORKSPACE == "$PWD" && $HOME == "$PWD" ]]
[[ -z ${BATON_API-} && -z ${BASH_ENV-} && $BATON_SCRIPT_ID == probe ]]
read -r payload
[[ "$payload" == '{}' && $(<inputs/data) == original ]]
echo changed >inputs/data
echo ignored >work/result
echo private >&2
printf '%s' '{"state":"true","fingerprint":"v1"}'`
	d := core.Script{ID: "probe", Version: 1, SHA: hash(body), ScriptSpec: core.ScriptSpec{Path: "artifacts/probe.sh", Timeout: 3}}
	files := []core.Document{{Path: d.Path, SHA: d.SHA}, {Path: "inputs/data", SHA: hash("original")}}
	read := func(doc core.Document) (string, error) {
		if doc.Path == d.Path {
			return body, nil
		}
		return "original", nil
	}
	for range 2 {
		out, err := h.RunWakeCheck(t.Context(), d, files, read)
		if err != nil || out != `{"state":"true","fingerprint":"v1"}` {
			t.Fatalf("out = %q, err = %v", out, err)
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("temporary files left behind: %v, %v", entries, err)
	}
	d.SHA = hash("other")
	if _, err := h.RunWakeCheck(t.Context(), d, files, read); !errors.Is(err, core.ErrConflict) {
		t.Fatal("unexpected script accepted", err)
	}
	d.SHA = files[0].SHA
	files[1].Path = filepath.Join("..", "outside")
	if _, err := h.RunWakeCheck(t.Context(), d, files, read); !errors.Is(err, core.ErrInvalid) {
		t.Fatal("unsafe path accepted", err)
	}
}

func TestWakeCheckBashFailureLimits(t *testing.T) {
	h := wakeCheckHost(t)
	for _, tc := range []struct {
		name, body string
		err        error
	}{
		{"exit", `echo '{"state":"true"}'; echo private >&2; exit 1`, nil},
		{"overflow", `printf '%65536s' ' '`, core.ErrInvalidResult},
		{"timeout", `sleep 10`, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := core.Script{ID: "x", Version: 1, SHA: hash(tc.body), ScriptSpec: core.ScriptSpec{Path: "artifacts/x.sh", Timeout: 1}}
			docs := []core.Document{{Path: d.Path, SHA: d.SHA}}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			out, err := h.RunWakeCheck(ctx, d, docs, func(core.Document) (string, error) { return tc.body, nil })
			if out != "" || err == nil || tc.err != nil && !errors.Is(err, tc.err) || ctx.Err() != nil {
				t.Fatalf("out = %q, err = %v, parent = %v", out, err, ctx.Err())
			}
		})
	}
}
