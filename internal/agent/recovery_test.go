package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
)

// The provider's execution receipt is independent of the project's commit.
func TestFailedCLIReceipts(t *testing.T) {
	for _, tc := range []struct {
		test, agent, data, session, model string
		tokens                            int
		reported                          bool
	}{
		{"codex-turn", "codex", `{"type":"thread.started","thread_id":"sid"}
{"type":"turn.failed","usage":{"input_tokens":6,"output_tokens":1}}`, "sid", "fixture-model", 7, true},
		{"codex-broken-stream", "codex", `{"type":"thread.started","thread_id":"sid"}
{"type":"turn.completed","usage":{"total_tokens":13}}
{"type":`, "sid", "fixture-model", 13, true},
		{"claude-refusal", "claude", `{"type":"result","subtype":"success","stop_reason":"refusal","model":"reported","session_id":"sid","usage":{"output_tokens":9}}`, "sid", "reported", 9, true},
		{"qoder-zero", "qodercli", `{"type":"result","subtype":"error","session_id":"sid","usage":{"total_tokens":0}}`, "sid", "fixture-model", 0, true},
		{"codebuddy-error", "codebuddy", `[{"type":"system","subtype":"init","session_id":"sid"},{"type":"result","subtype":"success","is_error":true,"usage":{"total_tokens":21},"result":"secret-detail"}]`, "sid", "fixture-model", 21, true},
		{"codebuddy-structured-error", "codebuddy", `{"type":"result","subtype":"error","result":{"error":"secret-detail"},"session_id":"sid","usage":{"total_tokens":12}}`, "sid", "fixture-model", 12, true},
		{"codebuddy-cut-array", "codebuddy", `[{"type":"system","subtype":"init","session_id":"sid"},{"type":"result","subtype":`, "sid", "fixture-model", 0, false},
		{"agy-failure", "agy", `{"status":"FAILURE","conversation_id":"sid","response":{"error":"secret-detail"},"usage":{"total_tokens":5}}`, "sid", "fixture-model", 5, true},
		{"no-metadata", "codebuddy", "invalid stdout", "", "fixture-model", 0, false},
		{"missing-counters", "claude", `{"type":"error","session_id":"sid","usage":{}}`, "sid", "fixture-model", 0, false},
	} {
		t.Run(tc.test, func(t *testing.T) {
			script := fmt.Sprintf("echo unsafe > artifacts/uncommitted.txt\ncat <<'RESULT'\n%s\nRESULT\necho secret-detail >&2\nexit 7", tc.data)
			h, s := fixture(t, tc.agent, script)
			if _, err := s.Step(t.Context(), h, nil); err == nil {
				t.Fatal("unexpected success")
			}
			rs, err := s.Runs()
			if err != nil || len(rs) != 1 {
				t.Fatal(err, rs)
			}
			r := rs[0]
			if r.Model != tc.model || r.Agent != tc.agent || r.State != "failed" || r.Session != tc.session || r.Tokens != tc.tokens || r.UsageReported != tc.reported || len(r.Drafts) != 0 || strings.Contains(r.Error, "secret-detail") {
				t.Fatalf("%+v", r)
			}
			if _, _, err = s.File("artifacts/uncommitted.txt"); !errors.Is(err, core.ErrMissing) {
				t.Fatal("file published")
			}
		})
	}
}

func TestIncompleteOrFailedStreamCannotCommit(t *testing.T) {
	for _, data := range []string{
		`[{"type":"result","subtype":"success","result":"ok","usage":{"total_tokens":2}}`,
		`[{"type":"result","subtype":"success","result":"ok","usage":{"total_tokens":2}}] extra`,
		`{"type":"error"}
{"type":"result","subtype":"success","result":"ok","usage":{"total_tokens":2}}`,
	} {
		if r, err := parseResponse("codebuddy", []byte(data)); err == nil || r.tokens != 2 || !r.reported {
			t.Fatalf("receipt=%+v err=%v", r, err)
		}
	}
}

func TestDraftSurvivesMigrationAndRetryFailure(t *testing.T) {
	const path = "artifacts/test.txt"
	h, src := fixture(t, "codebuddy", `
case "$FIXTURE_PHASE" in
  first)
    test ! -f artifacts/test.txt
    printf first >artifacts/test.txt
    echo '{' >.alwayson/result.json ;;
  second)
    test "$(cat artifacts/test.txt)" = first
    printf second >artifacts/test.txt
    echo '{' >.alwayson/result.json ;;
  abort)
    test "$(cat artifacts/test.txt)" = second
    printf unverified >artifacts/test.txt
    exit 7 ;;
  final)
    test "$(cat artifacts/test.txt)" = second
    test ! -e .alwayson/result.json ;;
esac
echo '{"type":"result","subtype":"success","result":"ok","usage":{"total_tokens":2}}'`)
	t.Setenv("FIXTURE_PHASE", "first")
	if _, err := src.Step(t.Context(), h, nil); !errors.Is(err, core.ErrInvalidResult) {
		t.Fatal(err)
	}
	snap, err := src.Export()
	if err != nil {
		t.Fatal(err)
	}
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := core.Import(t.TempDir(), snap)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rs, err := s.Runs()
	if err != nil || len(rs) != 1 || len(rs[0].Drafts) != 1 {
		t.Fatal(rs, err)
	}
	first := rs[0]
	if err := s.Retry(first.EventID); !errors.Is(err, core.ErrPaused) {
		t.Fatal("retry on frozen import", err)
	}
	if err := s.Control("activate"); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"second", "abort", "final"} {
		if _, _, err := s.File(path); !errors.Is(err, core.ErrMissing) {
			t.Fatal("draft published before approval", err)
		}
		t.Setenv("FIXTURE_PHASE", phase)
		if err := s.Retry(first.EventID); err != nil {
			t.Fatal(err)
		}
		ok, err := s.Step(t.Context(), h, nil)
		if !ok || phase == "second" && !errors.Is(err, core.ErrInvalidResult) ||
			phase == "abort" && (err == nil || !strings.Contains(err.Error(), "exit status 7")) ||
			phase == "final" && err != nil {
			t.Fatal(phase, err)
		}
	}
	rs, err = s.Runs()
	if err != nil || len(rs) != 4 || len(rs[1].Drafts) != 0 || rs[0].RestoredFrom != rs[2].ID ||
		rs[1].RestoredFrom != rs[2].ID || rs[2].RestoredFrom != first.ID {
		t.Fatal(rs, err)
	}
	for run, want := range map[string]string{first.ID: "first", rs[2].ID: "second"} {
		if _, got, err := s.Draft(run, path); err != nil || got != want {
			t.Fatal("incorrect historical draft", err, got)
		}
	}
	d, got, err := s.File(path)
	if err != nil || got != "second" || d.Source != rs[0].ID || d.Revision != first.Revision+1 {
		t.Fatal(d, got, err)
	}
	if msgs, err := s.Messages(); err != nil || len(msgs) != 1 || msgs[0].Text != "ok" {
		t.Fatal(msgs, err)
	}
}

func TestUnsafeWorkspaceIsNotRecovered(t *testing.T) {
	for _, tc := range []struct{ test, action string }{
		{"symlink", "ln -s /etc/hosts artifacts/z"},
		{"hard-link", "ln artifacts/file artifacts/z"},
		{"modified-goal", "echo replaced >goal.md"},
		{"removed-input", "rm memory/index.md"},
		{"oversize", "truncate -s 2097153 artifacts/z"},
		{"invalid-utf8", `printf '\377' > artifacts/z`},
		{"folder", "mkdir artifacts/nested"},
		{"too-many", `for n in $(seq 1 32); do echo a > "artifacts/item-$n"; done`},
	} {
		t.Run(tc.test, func(t *testing.T) {
			h, s := fixture(t, "claude", "echo valid > artifacts/file\n"+tc.action+`
echo '{' >.alwayson/result.json
echo '{"type":"result","subtype":"success","result":"ok","usage":{"total_tokens":5},"session_id":"sid"}'`)
			if _, err := s.Step(t.Context(), h, nil); err == nil || errors.Is(err, core.ErrInvalidResult) {
				t.Fatal(err)
			}
			runs, err := s.Runs()
			if err != nil || len(runs) != 1 || len(runs[0].Drafts) > 0 || runs[0].Tokens != 5 || runs[0].Session != "sid" {
				t.Fatal(runs, err)
			}
			if _, _, err = s.Draft(runs[0].ID, "artifacts/file"); !errors.Is(err, core.ErrMissing) {
				t.Fatal(err)
			}
		})
	}
}

func TestControlFileValidation(t *testing.T) {
	for _, tc := range []struct {
		test, script string
		valid        bool
	}{
		{"incomplete", `echo '{"alwayson":' >.alwayson/result.json`, false},
		{"unknown-field", `echo '{"alwayson":"silent","unknown":42}' >.alwayson/result.json`, false},
		{"trailing", `echo '{"alwayson":"silent"} {"unexpected":1}' >.alwayson/result.json`, false},
		{"wrong-type", `echo '{"alwayson":"send","message":false}' >.alwayson/result.json`, false},
		{"fenced-json", "printf '%s\\n' '```json' '{\"alwayson\":\"silent\"}' '```' >.alwayson/result.json", true},
		{"work-marker-outside-work", `echo ok >.alwayson/done.txt`, false},
		{"multiple", `echo '{"alwayson":"silent"}' >.alwayson/result.json; echo finished >.alwayson/done.txt`, false},
	} {
		t.Run(tc.test, func(t *testing.T) {
			h, s := fixture(t, "codebuddy", tc.script+`
echo pending >artifacts/file
echo '{"type":"result","subtype":"success","result":"never use this as a fallback","session_id":"sid","usage":{"total_tokens":3}}'`)
			_, err := s.Step(t.Context(), h, nil)
			if tc.valid && err != nil || !tc.valid && !errors.Is(err, core.ErrInvalidResult) {
				t.Fatal(err)
			}
			rs, err := s.Runs()
			if err != nil || len(rs) != 1 || rs[0].Tokens != 3 || rs[0].Session != "sid" {
				t.Fatal(err, rs)
			}
			messages, _ := s.Messages()
			if len(messages) > 0 {
				t.Fatal("invalid controls fell back to ordinary text")
			}
			if !tc.valid {
				if len(rs[0].Drafts) != 1 {
					t.Fatal(rs)
				}
				if _, v, err := s.Draft(rs[0].ID, "artifacts/file"); err != nil || v != "pending\n" {
					t.Fatal(err, v)
				}
				if _, _, err := s.File("artifacts/file"); !errors.Is(err, core.ErrMissing) {
					t.Fatal("draft published")
				}
			}
		})
	}
}

func TestPlainCheckpointsRequireEvidence(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "provider")
	script := `#!/bin/sh
set -eu
if ! test -f artifacts/job; then
 echo draft >artifacts/job
 echo 'phase "1"' >.alwayson/progress.txt
elif grep -q '"unchanged_steps":0' .alwayson/turn.json; then
 echo "false completion" >.alwayson/done.txt
else
 echo approved >artifacts/job
 echo "verified" >.alwayson/done.txt
fi
echo '{"type":"result","subtype":"success","result":"finished"}'
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALWAYSON_CLAUDE_BIN", bin)
	h, err := NewHost("claude", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s, err := core.New(t.TempDir(), "test", "test", "test", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.EnableWork(true)
	_, err = s.StartWork(core.WorkSpec{ID: "test", Thread: "t", Goal: "test", Output: "artifacts/job", Contains: "approved", MaxSteps: 3})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"ready", "ready", "completed"} {
		if ok, err := s.Step(t.Context(), h, nil); err != nil || !ok {
			t.Fatal(err)
		}
		ws, err := s.Works()
		if err != nil || len(ws) != 1 || ws[0].Version != i+1 || ws[0].State != want {
			t.Fatal(err, ws)
		}
		if i == 1 && !strings.Contains(ws[0].Progress, "交付文件未通过验收") {
			t.Fatal("missing feedback for false completion", ws)
		}
	}
}
