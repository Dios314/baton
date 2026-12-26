package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
)

func fixture(t *testing.T, name, code string) (*Host, *core.Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+code+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALWAYSON_"+strings.ToUpper(name)+"_BIN", path)
	t.Setenv("ALWAYSON_"+strings.ToUpper(name)+"_MODEL", "fixture-model")
	h, err := NewHost(name, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s, err := core.New(t.TempDir(), "p", "test", "demo", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	_, err = s.Enqueue(core.Event{Thread: "main", Key: "once", Type: "user.message", Source: "test", Payload: map[string]any{"text": "private-prompt-42"}})
	if err != nil {
		t.Fatal(err)
	}
	return h, s
}

func TestFiveCLIs(t *testing.T) {
	for _, tc := range []struct{ name, flag, out string }{
		{"codex", "--ephemeral", `{"type":"thread.started","thread_id":"sid"}
{"type":"item.completed","item":{"type":"agent_message","phase":"commentary","text":"private"}}
{"type":"item.completed","item":{"type":"agent_message","text":"done"}}
{"type":"turn.completed","usage":{"input_tokens":2,"output_tokens":3}}`},
		{"claude", "bypassPermissions", `{"type":"result","subtype":"success","session_id":"sid","result":"done","usage":{"input_tokens":4,"output_tokens":1}}`},
		{"qodercli", "--no-session-persistence", `{"type":"result","subtype":"success","session_id":"sid","result":"done","usage":{"total_tokens":5}}`},
		{"codebuddy", "--disallowedTools", `[{"type":"reasoning","content":"private"},{"type":"message","content":"intermediate"},{"type":"result","subtype":"success","session_id":"sid","result":"done","usage":{"total_tokens":5}}]`},
		{"agy", "--no-server", `{"conversation_id":"sid","status":"SUCCESS","response":"done","usage":{"total_tokens":5}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MULTICA_WORKSPACE_ID", "private")
			t.Setenv("ALWAYSON_TOOL_KEY", "private")
			t.Setenv("CODEX_HOME", "isolated-host")
			script := fmt.Sprintf(`test -z "${MULTICA_WORKSPACE_ID-}${ALWAYSON_TOOL_KEY-}${CODEX_HOME-}"
case "$*" in *private-prompt-42*) exit 9;; esac
case "$*" in *%s*) :;; *) exit 10;; esac
case "$*" in *"--model fixture-model"*) :;; *) exit 11;; esac
test -f AGENTS.md && test -f goal.md && test -f memory/index.md
grep -q private-prompt-42 .alwayson/turn.json
echo 'output' > artifacts/final.txt
cat <<'RESULT'
%s
RESULT`, tc.flag, tc.out)
			h, s := fixture(t, tc.name, script)
			if _, err := s.Step(t.Context(), h, nil); err != nil {
				t.Fatal(err)
			}
			msgs, err := s.Messages()
			if err != nil || len(msgs) != 1 || msgs[0].Text != "done" {
				t.Fatal(msgs, err)
			}
			rs, err := s.Runs()
			if err != nil || len(rs) != 1 || rs[0].Session != "sid" || rs[0].Agent != tc.name || rs[0].Model != "fixture-model" || rs[0].Tokens != 5 {
				t.Fatal(rs, err)
			}
			d, b, err := s.File("artifacts/final.txt")
			if err != nil || b != "output\n" || d.Source != rs[0].ID {
				t.Fatal(err, b, d)
			}
		})
	}
}

func TestCLIStopsOnBadResult(t *testing.T) {
	for _, script := range []string{
		"echo private-error >&2; exit 7",
		`echo '{"type":"result","is_error":true,"subtype":"success","result":"private-error"}'`,
		`echo '{"type":"message","content":"private-error"}'`,
		`echo '{"type":"result","subtype":"success","result":"{\"alwayson\":\"invalid\"}"}'`,
		`ln -s /etc/hosts artifacts/unsafe; echo '{"type":"result","subtype":"success","result":"done"}'`,
		`echo changed > goal.md; echo '{"type":"result","subtype":"success","result":"done"}'`,
		`echo 'bad' >.alwayson/result.json; echo '{"type":"result","subtype":"success","result":"done"}'`,
	} {
		h, s := fixture(t, "claude", "echo changed >artifacts/rejected.txt\n"+script)
		_, err := s.Step(t.Context(), h, nil)
		if err == nil || strings.Contains(err.Error(), "private-error") {
			t.Fatalf("unexpected error %v", err)
		}
		if _, _, err = s.File("artifacts/rejected.txt"); !errors.Is(err, core.ErrMissing) {
			t.Fatal("partial commit")
		}
		st, err := s.Status()
		if err != nil || st.Failed != 1 || st.Pending != 0 || st.Owner != "" {
			t.Fatal(st, err)
		}
		if messages, _ := s.Messages(); len(messages) != 0 {
			t.Fatal(messages)
		}
	}
}

func TestTimerAndHostOperation(t *testing.T) {
	h, s := fixture(t, "qodercli", `cat >.alwayson/result.json <<'RESULT'
{"alwayson":"silent","operations":[{"key":"order","args":{"dry":true}}],"timers":[{"key":"next","due_at":"2099-01-01T00:00:00Z","instruction":"check"}]}
RESULT
echo '{"type":"result","subtype":"success","result":"saved"}'`)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Idempotency-Key") == "" || r.Header.Get("Authorization") != "Bearer host-secret" {
			t.Error("connector identity")
		}
		io.WriteString(w, "accepted")
	}))
	defer mock.Close()
	if _, err := s.Step(t.Context(), h, Connector(mock.URL, "host-secret")); err != nil {
		t.Fatal(err)
	}
	timers, _ := s.Timers()
	ops, _ := s.Operations()
	if len(timers) != 1 || timers[0].State != "armed" || len(ops) != 1 || ops[0].Receipt != "accepted" {
		t.Fatal(timers, ops)
	}
}

func TestPauseCancelsAndFencesCLI(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("FIXTURE_READY", ready)
	h, s := fixture(t, "claude", `echo staged >artifacts/rejected.txt
echo '{"type":"result","subtype":"success","result":"late","session_id":"pause-id","usage":{"total_tokens":11}}'
touch "$FIXTURE_READY"
sleep 30`)
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _, err := s.Step(ctx, h, nil); done <- err }()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		runs, err := s.Runs()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(ready); err == nil && len(runs) > 0 && runs[0].External {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not launched")
		}
	}
	if err := s.SetAgent("agy"); !errors.Is(err, core.ErrConflict) {
		t.Fatal(err)
	}
	if err := s.Control("pause"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, core.ErrFenced) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pause did not stop CLI")
	}
	runs, err := s.Runs()
	if err != nil || len(runs) != 1 || runs[0].State != "interrupted" || runs[0].Session != "pause-id" ||
		runs[0].Model != "fixture-model" || !runs[0].UsageReported || runs[0].Tokens != 11 || len(runs[0].Drafts) != 0 {
		t.Fatal(runs, err)
	}
	if err := s.Control("resume"); err != nil {
		t.Fatal(err)
	}
	if worked, err := s.Step(ctx, h, nil); err != nil || worked {
		t.Fatal("unsafe replay")
	}
	if _, _, err := s.File("artifacts/rejected.txt"); !errors.Is(err, core.ErrMissing) {
		t.Fatal("stale commit")
	}
}

func TestMissingAndTimedOutCLI(t *testing.T) {
	h, s := fixture(t, "codex", "sleep 20")
	h.timeout = time.Second
	if _, err := s.Step(t.Context(), h, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	runs, err := s.Runs()
	if err != nil || len(runs) != 1 || runs[0].Model != "fixture-model" || runs[0].Session != "" || runs[0].UsageReported {
		t.Fatal(runs, err)
	}
	evs, _ := s.Events()
	if err := s.Retry(evs[0].ID); err != nil {
		t.Fatal(err)
	}
	h.programs["codex"] = program{}
	if _, err := s.Step(t.Context(), h, nil); !errors.Is(err, core.ErrUnavailable) {
		t.Fatal(err)
	}
	if st, err := s.Status(); err != nil || st.Failed != 1 {
		t.Fatal(st, err)
	}
	b := &boundedBuffer{max: 3}
	if n, err := io.Copy(b, strings.NewReader("1234567890")); err != nil || n != 10 || b.buf.Len() != 3 || !b.truncated {
		t.Fatal("unbounded capture")
	}
}
