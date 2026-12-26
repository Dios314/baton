package agent

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"alwayson/internal/core"
)

// Inject the binding at the same boundary as the daemon while exercising the
// real store, launch fence, material collection and receipts.
type workspaceTestHost struct {
	*Host
	dir string
	img *core.Image
}

func (h workspaceTestHost) Run(ctx context.Context, in core.Turn, tools *core.Tools) (core.Output, error) {
	in.Workspace = h.dir
	if h.img != nil {
		in.Event.Images = []core.Image{*h.img}
		in.Plan.MCP = map[string]core.MCPServer{"example": {Type: "stdio", Command: "true"}}
	}
	return h.Host.Run(ctx, in, tools)
}

func testProjectDir(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "项目 repo")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func checkProjectDir(t *testing.T, dir string, s *core.Store) {
	t.Helper()
	for path, want := range map[string]string{"AGENTS.md": "original", "source.txt": "edited"} {
		got, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q, %v", path, got, err)
		}
	}
	for _, name := range []string{".alwayson", ".agents", ".claude", "CLAUDE.md", "goal.md", "images", "artifacts/result.txt"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected workspace file %s: %v", name, err)
		}
	}
	if _, got, err := s.File("artifacts/result.txt"); err != nil || got != "managed" {
		t.Fatal(got, err)
	}
}

func TestBoundWorkspaceCLI(t *testing.T) {
	for _, provider := range []string{"codex", "agy"} {
		t.Run(provider, func(t *testing.T) {
			dir := testProjectDir(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("CODEX_HOME", t.TempDir())
			t.Setenv("BATON_WORKSPACE", "stale")
			t.Setenv("AO_ROOT", "stale")
			h, s := fixture(t, provider, `
test "$PWD" = "$(pwd -P)"
test "$PWD" = "$BATON_WORKSPACE"
test "$PWD" = "$AO_WORKSPACE"
test "$PWD" != "$BATON_ROOT"
test "$BATON_ROOT" = "$AO_ROOT"
test "$(cat AGENTS.md)" = original
test -s "$BATON_NATIVE_SKILL_PATH"
test -s "$BATON_SKILL_PATH"
test -s "$BATON_NATIVE_INSTRUCTION_PATH"
grep -q private-prompt-42 "$BATON_ROOT/.alwayson/turn.json"
grep -Fq "$BATON_ROOT/$IMAGE" "$BATON_NATIVE_INSTRUCTION_PATH"
test -s "$BATON_ROOT/$IMAGE"
if test -n "${BATON_CLI_PATH-}"; then
  test -s "$BATON_ROOT/.alwayson/agy/.agents/mcp_config.json"
  while test "$1" != -p; do shift; done
  prompt=$2
  result='{"conversation_id":"sid","status":"SUCCESS","response":"done"}'
else
  test "$CODEX_HOME" = "$BATON_ROOT/.alwayson/codex"
  test -s "$CODEX_HOME/config.toml"
  while test "$1" != -i; do shift; done
  test "$2" = "$BATON_ROOT/$IMAGE"
  test "$3" = "-"
  prompt=$(cat)
  printf '{"alwayson":"silent"}' > "$BATON_ROOT/.alwayson/result.json"
  result='{"type":"item.completed","item":{"type":"agent_message","text":"done"}}
{"type":"turn.completed","usage":{"total_tokens":2}}'
fi
case "$prompt" in *"$PWD"*|*"$BATON_ROOT"*|*private-prompt-42*|*"$IMAGE"*|*private.png*) exit 20;; esac
for key in '$BATON_ROOT/.alwayson/turn.json' '$BATON_NATIVE_INSTRUCTION_PATH' '$BATON_NATIVE_SKILL_PATH' '$BATON_WORKSPACE'; do
  case "$prompt" in *"$key"*) ;; *) exit 21;; esac
done
printf edited >source.txt
printf managed >"$BATON_ROOT/artifacts/result.txt"
printf '%s\n' "$result"`)
			if provider == "agy" {
				h.api, h.client = "fixture", filepath.Join(t.TempDir(), "baton")
			}
			var buf bytes.Buffer
			if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
				t.Fatal(err)
			}
			img, err := s.PutImage("private.png", buf.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("IMAGE", img.Path)
			if ok, err := s.Step(t.Context(), workspaceTestHost{h, dir, &img}, nil); err != nil || !ok {
				t.Fatal(ok, err)
			}
			checkProjectDir(t, dir, s)
			if msgs, err := s.Messages(); err != nil || (len(msgs) == 0) != (provider == "codex") {
				t.Fatal(msgs, err)
			}
		})
	}
}

func TestWorkspaceBash(t *testing.T) {
	for _, bound := range []bool{true, false} {
		dir := ""
		if bound {
			dir = testProjectDir(t)
			if err := os.Mkdir(filepath.Join(dir, "artifacts"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "artifacts/report.sh"), []byte("exit 59"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		h, err := NewHost("codex", 10*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		s, err := core.New(t.TempDir(), "p", "test", "demo", "UTC")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		body := `set -eu
test "$PWD" = "$(pwd -P)"
test "$BATON_WORKSPACE" = "$PWD"
test "$AO_WORKSPACE" = "$PWD"
test "$BATON_ROOT" = "$AO_ROOT"
test "$BATON_ROOT" != "$PWD"
test "$0" = "$BATON_ROOT/artifacts/report.sh"
test -s "$BATON_ROOT/.alwayson/turn.json"
test "$(cat AGENTS.md)" = original
printf edited >source.txt
printf managed >"$BATON_ROOT/artifacts/result.txt"`
		if !bound {
			body = `set -eu
test "$BATON_WORKSPACE" = "$PWD"
test "$AO_WORKSPACE" = "$PWD"
test "$BATON_ROOT" = "$PWD"
test "$AO_ROOT" = "$PWD"
test -s .alwayson/turn.json
printf managed >artifacts/result.txt`
		}
		if _, err := s.PutScript(t.Context(), h, "report", core.ScriptInput{Content: &body}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Enqueue(core.Event{Source: "test", Key: "one", Type: "script.run", Thread: "main", ScriptID: "report", Payload: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Step(t.Context(), workspaceTestHost{Host: h, dir: dir}, nil); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if bound {
			checkProjectDir(t, dir, s)
		} else if _, got, err := s.File("artifacts/result.txt"); err != nil || got != "managed" {
			t.Fatal(got, err)
		}
	}
}

func TestWorkspaceInvalidBinding(t *testing.T) {
	dir := testProjectDir(t)
	link := dir + "-link"
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{".", dir + "/.", dir + "/", link, filepath.Join(dir, "missing"), filepath.Join(dir, "AGENTS.md")} {
		if root, _, err := executionDirs("test-", path); err == nil {
			os.RemoveAll(root)
			t.Errorf("accepted invalid workspace %q", path)
		}
	}
}
