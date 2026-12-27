package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
)

func TestProviderCLIExits(t *testing.T) {
	for _, tc := range []struct {
		name, provider, script, kind string
	}{
		{"auth", "codex", `echo '401 Unauthorized private-secret-42' >&2; exit 7`, core.FailureAuth},
		{"config", "claude", `echo 'unknown option private-secret-42' >&2; exit 2`, core.FailureConfig},
		{"network", "qodercli", `echo 'connection reset by peer private-secret-42' >&2; exit 1`, core.FailureNetwork},
		{"rate", "agy", `echo '429 Too Many Requests private-secret-42' >&2; exit 1`, core.FailureRateLimit},
		{"quota", "codex", `echo '{"type":"turn.failed","error":{"code":"insufficient_quota","message":"private-secret-42"}}'; exit 1`, core.FailureQuota},
		{"status-code", "codex", `echo '{"type":"error","error":{"status_code":429}}'`, core.FailureRateLimit},
		{"ignore-usage", "codex", `echo '{"type":"turn.failed","usage":{"total_tokens":429}}'`, core.FailureCLI},
		{"zero-exit", "codebuddy", `echo '{"type":"result","is_error":true,"result":"invalid_api_key private-secret-42"}'`, core.FailureAuth},
		{"precedence", "codex", `echo '{"type":"error","message":"unauthorized private-secret-42"}'; echo 'connection reset' >&2; exit 1`, core.FailureAuth},
		{"ignore-transcript", "codex", `echo '{"type":"item.completed","item":{"type":"agent_message","text":"quota exceeded private-secret-42"}}'; exit 1`, core.FailureCLI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s := fixture(t, tc.provider, tc.script)
			worked, err := s.Step(t.Context(), h, nil)
			var f *core.ProviderFailure
			if !worked || !errors.As(err, &f) || f.Kind != tc.kind || strings.Contains(err.Error(), "private-secret-42") {
				t.Fatal(worked, err, f)
			}
			runs, err := s.Runs()
			if err != nil || len(runs) != 1 || runs[0].State != "failed" || strings.Contains(runs[0].Error, "private-secret-42") {
				t.Fatal(runs, err)
			}
			st, err := s.Status()
			if err != nil || st.Failed != 1 || st.Pending != 0 {
				t.Fatal("non-task must remain quarantined", st, err)
			}
		})
	}
}

func TestProviderAgyTaskQuota(t *testing.T) {
	reset := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	h, _ := fixture(t, "agy", fmt.Sprintf(`
if test "$1" = usage; then
	echo '{"status":"SUCCESS","account":"private-secret-42","command":{"data":{"groups":[{"description":"Models within this group: Fixture Model, Other","buckets":[{"window":"5h","remaining_fraction":0,"reset_time":"%s"}]}]}}}'
	exit 0
fi
echo '{"status":"FAILURE","response":{"error":"quota exceeded private-secret-42"}}'
echo 'private-secret-42' >&2
exit 7`, reset.Format(time.RFC3339)))
	h.client, h.api = "/bin/false", "unused"
	s, err := core.New(t.TempDir(), "project", "test", "demo", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.EnableWork(true)
	if _, err = s.AddTask(core.TaskSpec{ID: "build", Title: "build"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Step(t.Context(), h, nil); err == nil || !strings.Contains(err.Error(), "exit status 7") {
		t.Fatal(err)
	}
	v, err := s.Task("build")
	if err != nil || v.FailureKind != core.FailureQuota || v.TransientFailures != 1 || v.Misses != 0 || v.ReadyMS != reset.UnixMilli() || v.Status != "todo" {
		t.Fatal(v, err)
	}
	runs, err := s.Runs()
	if err != nil {
		t.Fatal(err)
	}
	thread, err := s.Thread("build")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal([]any{v, runs, thread})
	if err != nil || strings.Contains(string(raw), "private-secret-42") {
		t.Fatal("raw provider data escaped", err)
	}
}
