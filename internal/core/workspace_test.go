package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func expectWorkspace(t *testing.T, s *Store, want string) {
	t.Helper()
	got, err := s.Workspace()
	check(t, err)
	if got != want {
		t.Fatalf("Workspace() = %q, want %q", got, want)
	}
}

func TestWorkspaceBindingLifecycle(t *testing.T) {
	s, _ := testStore(t)
	expectWorkspace(t, s, "")
	root := t.TempDir()
	dir := filepath.Join(root, "repo with spaces")
	check(t, os.Mkdir(dir, 0700))
	alias := filepath.Join(root, "alias")
	check(t, os.Symlink(dir, alias))
	managed := filepath.Join(root, "managed")
	check(t, os.Symlink(s.dir, managed))
	bad := filepath.Join(root, "line\nbreak")
	check(t, os.Mkdir(bad, 0700))
	file := filepath.Join(root, "file")
	check(t, os.WriteFile(file, nil, 0600))
	for _, path := range []string{".", "relative", "/", file, bad, filepath.Join(root, "missing"), s.dir,
		filepath.Join(s.dir, ".runtime"), filepath.Join(managed, "memory")} {
		if err := s.BindWorkspace(path); !errors.Is(err, ErrInvalid) {
			t.Fatalf("BindWorkspace(%q) = %v", path, err)
		}
	}
	check(t, s.BindWorkspace(alias))
	check(t, s.BindWorkspace(dir+"/."))
	canonical, err := filepath.EvalSymlinks(dir)
	check(t, err)
	expectWorkspace(t, s, canonical)
	if err = s.BindWorkspace(t.TempDir()); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	check(t, s.Close())
	reopened, err := Open(s.dir)
	check(t, err)
	defer reopened.Close()
	expectWorkspace(t, reopened, canonical)
	check(t, reopened.BindWorkspace(""))
	check(t, reopened.BindWorkspace(""))
	expectWorkspace(t, reopened, "")
	_, err = os.Stat(dir)
	check(t, err)
}

func TestWorkspaceInvalidatedBeforeStep(t *testing.T) {
	for _, kind := range []string{"missing", "replaced", "symlink", "parent-link"} {
		t.Run(kind, func(t *testing.T) {
			s, _ := testStore(t)
			root := t.TempDir()
			parent := filepath.Join(root, "parent")
			dir := filepath.Join(parent, "repo")
			check(t, os.MkdirAll(dir, 0700))
			check(t, s.BindWorkspace(dir))
			original, err := s.Workspace()
			check(t, err)
			event := push(t, s, "main", "run")
			check(t, s.Close())
			target := dir
			if kind == "parent-link" {
				target = parent
			}
			check(t, os.Rename(target, target+".old"))
			switch kind {
			case "replaced":
				check(t, os.Mkdir(dir, 0700))
			case "symlink", "parent-link":
				check(t, os.Symlink(target+".old", target))
			}
			reopened, err := Open(s.dir)
			check(t, err)
			defer reopened.Close()
			expectWorkspace(t, reopened, original)
			ok, err := reopened.Step(t.Context(), agentFunc(func(Turn, *Tools) (Output, error) {
				t.Fatal("agent started with stale workspace")
				return Output{}, nil
			}), nil)
			if !ok || !errors.Is(err, ErrUnavailable) {
				t.Fatalf("Step = %t, %v", ok, err)
			}
			c, err := reopened.Info()
			check(t, err)
			e, err := reopened.Event(event.ID)
			check(t, err)
			run, err := reopened.Run(e.LastRun)
			check(t, err)
			if c.Owner != "" || e.State != "failed" || run.State != "failed" || run.End == nil {
				t.Fatal(c, e, run)
			}
			if kind == "replaced" && !errors.Is(reopened.BindWorkspace(dir), ErrConflict) {
				t.Fatal("refreshed stale inode without explicit unbind")
			}
			assertWorkspaceNotExported(t, reopened, original)
			check(t, reopened.BindWorkspace(""))
			expectWorkspace(t, reopened, "")
		})
	}
}

func assertWorkspaceNotExported(t *testing.T, s *Store, path string) []byte {
	t.Helper()
	archive, err := s.Export()
	check(t, err)
	files, _, err := unpack(archive)
	check(t, err)
	for name, data := range files {
		if bytes.Contains(data, []byte(path)) || bytes.Contains(data, []byte("local_workspace")) {
			t.Fatalf("local binding leaked into %s", name)
		}
	}
	return archive
}

func TestWorkspaceTransfer(t *testing.T) {
	s, _ := testStore(t)
	check(t, s.Control("pause"))
	before, err := s.Export()
	check(t, err)
	check(t, s.BindWorkspace(t.TempDir()))
	path, err := s.Workspace()
	check(t, err)
	archive := assertWorkspaceNotExported(t, s, path)
	if !bytes.Equal(before, archive) {
		t.Fatal("local binding changed snapshot")
	}
	dest, err := Import(t.TempDir(), archive)
	check(t, err)
	defer dest.Close()
	expectWorkspace(t, dest, "")
	if err = dest.BindWorkspace(path); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	check(t, dest.Control("activate"))
	check(t, dest.BindWorkspace(path))
	expectWorkspace(t, s, path)
}

func TestWorkspaceSerializesWithClaim(t *testing.T) {
	s, _ := testStore(t)
	dir := t.TempDir()
	check(t, s.BindWorkspace(dir))
	push(t, s, "main", "pending")
	if err := s.BindWorkspace(""); !errors.Is(err, ErrConflict) {
		t.Fatalf("pending unbind: %v", err)
	}
	result := make(chan error, 1)
	claimed := make(chan struct{})
	go func() {
		<-claimed
		result <- s.BindWorkspace("")
	}()
	step(t, s, func(in Turn, _ *Tools) (Output, error) {
		close(claimed)
		if err := <-result; !errors.Is(err, ErrConflict) {
			t.Fatalf("claimed unbind: %v", err)
		}
		if in.Workspace == "" {
			t.Fatal("no workspace on claimed turn")
		}
		return Output{Outcome: "silent"}, nil
	})
	check(t, s.BindWorkspace(""))
	push(t, s, "main", "next")
	if err := s.BindWorkspace(dir); !errors.Is(err, ErrConflict) {
		t.Fatalf("pending bind: %v", err)
	}
	step(t, s, send)
}

type workspaceHost struct{ *chatHost }

func (workspaceHost) BashAvailable() bool                     { return true }
func (workspaceHost) CheckBash(context.Context, string) error { return nil }

func TestWorkspaceStepChatAndBash(t *testing.T) {
	s, _ := testStore(t)
	check(t, s.BindWorkspace(t.TempDir()))
	path, err := s.Workspace()
	check(t, err)
	host := workspaceHost{&chatHost{infos: chatInfos(), fn: send}}
	body := "echo ok"
	_, err = s.PutScript(t.Context(), host, "hello", ScriptInput{Content: &body})
	check(t, err)
	_, err = s.Chat(ChatInput{Key: "chat", Text: "hello"}, host.Agents())
	check(t, err)
	_, err = s.Enqueue(Event{Thread: "main", Key: "shell", Source: "cli", Type: "script.run",
		ScriptID: "hello", Payload: map[string]any{"workspace": "/ignored"}})
	check(t, err)
	for _, agent := range []string{"codex", "bash"} {
		if !stepHost(t, s, host) {
			t.Fatal("missing turn", agent)
		}
		turn := host.lastTurn()
		if turn.Workspace != path || path == "" || turn.Agent != agent {
			t.Fatalf("%s received %q, want %s %q", turn.Agent, turn.Workspace, agent, path)
		}
		b, err := json.Marshal(turn)
		check(t, err)
		if bytes.Contains(b, []byte(path)) {
			t.Fatal("workspace present in serialized turn")
		}
	}
	var forged Turn
	check(t, json.Unmarshal([]byte(`{"workspace":"/ignored"}`), &forged))
	if forged.Workspace != "" {
		t.Fatal("workspace accepted from JSON")
	}
}

func TestWorkspaceStoreCopy(t *testing.T) {
	s, _ := testStore(t)
	check(t, s.BindWorkspace(t.TempDir()))
	check(t, s.Close())
	dir := t.TempDir()
	check(t, os.CopyFS(dir, os.DirFS(s.dir)))
	other, err := Open(dir)
	check(t, err)
	defer other.Close()
	expectWorkspace(t, other, "")
	e := input("main", "copy")
	e.Payload["workspace"] = "/ignored"
	_, err = other.Enqueue(e)
	check(t, err)
	step(t, other, func(in Turn, _ *Tools) (Output, error) {
		if in.Workspace != "" {
			t.Fatal("copy inherited a workspace")
		}
		return Output{Outcome: "silent"}, nil
	})
	check(t, other.BindWorkspace(t.TempDir()))
}

func TestWorkspaceConcurrentBind(t *testing.T) {
	s, _ := testStore(t)
	a, b := t.TempDir(), t.TempDir()
	start := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		<-start
		result <- s.BindWorkspace(a)
	}()
	close(start)
	errB, errA := s.BindWorkspace(b), <-result
	var winner string
	switch {
	case errA == nil && errors.Is(errB, ErrConflict):
		winner = a
	case errB == nil && errors.Is(errA, ErrConflict):
		winner = b
	default:
		t.Fatalf("concurrent bind results: %v, %v", errA, errB)
	}
	canonical, err := filepath.EvalSymlinks(winner)
	check(t, err)
	expectWorkspace(t, s, canonical)
}
