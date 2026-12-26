package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alwayson/internal/agent"
	"alwayson/internal/core"
)

// This provider is exercised through the real process adapter, including the
// model and effort flags. The shell used by the runtime is the real Bash.
func scriptServer(t *testing.T, root, program string) (string, func()) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "codex")
	source := "#!/bin/sh\nset -eu\ncat >/dev/null\n" + `case "$*" in *"--model gpt-6.3-astra --effort max -"*) :;; *) exit 17;; esac
` + program + `
echo '{"type":"thread.started","thread_id":"test-session"}'
echo '{"type":"item.completed","item":{"type":"agent_message","text":"done"}}'
echo '{"type":"turn.completed","usage":{"total_tokens":7}}'
`
	if err := os.WriteFile(bin, []byte(source), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALWAYSON_CODEX_BIN", bin)
	t.Setenv("ALWAYSON_CODEX_MODEL", "gpt-6.3-astra")
	t.Setenv("ALWAYSON_CODEX_EFFORT", "max")
	h, err := agent.NewHost("codex", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(root, h, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	http := httptest.NewServer(srv.Handler(""))
	return http.URL + "/api", func() { http.Close(); srv.Close() }
}

func scriptEvent(t *testing.T, base, key string) core.Entry {
	t.Helper()
	var e core.Entry
	raw := req(t, "POST", base+"/events", core.Event{Type: "script.run", ScriptID: "report", Thread: "main", Key: key, Payload: map[string]any{"value": "$(false); ' &"}}, 200)
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func waitScript(t *testing.T, base, id, state string) core.Entry {
	t.Helper()
	for until := time.Now().Add(12 * time.Second); time.Now().Before(until); time.Sleep(30 * time.Millisecond) {
		e := read[core.Entry](t, base+"/events/"+id)
		if e.State == state {
			return e
		}
		if e.State != "pending" && e.State != "claimed" {
			t.Fatal(e, read[[]core.Run](t, base+"/runs"))
		}
	}
	t.Fatal("script not settled", read[[]core.Run](t, base+"/runs"))
	return core.Entry{}
}

const buildReport = `cat >artifacts/report.sh <<'BASH'
set -eu
if [[ ${1:-} == --self-test ]];then echo ALWAYSON_OK;exit 0;fi
test -z "${ALWAYSON_CODEX_MODEL-}${MULTICA_WORKSPACE_ID-}"
test "$AO_SCRIPT_ID" = report
test "$BATON_SCRIPT_ID/$BATON_PROJECT_ID/$BATON_THREAD_ID/$BATON_EVENT_ID" = "$AO_SCRIPT_ID/$AO_PROJECT_ID/$AO_THREAD_ID/$AO_EVENT_ID"
test -z "${BATON_API-}${AO_API-}${BATON_CLI_PATH-}${AO_CLI_PATH-}"
test "$AO_PROJECT_ID" = test
test -s .alwayson/turn.json
cat > artifacts/payload.json
echo '{"alwayson":"ask_user","question":"ignored"}' > .alwayson/result.json
printf 'ok-%s' "$AO_THREAD_ID"
BASH`

func TestScriptQuestionColdHandoffAndTimer(t *testing.T) {
	var ev core.Entry
	var q core.Question
	var snap []byte
	root := t.TempDir()
	func() {
		url, stop := scriptServer(t, root, `echo '{"alwayson":"ask_user","question":"Which group?"}' > .alwayson/result.json`)
		defer stop()
		req(t, "POST", url+"/projects", Create{ID: "test", Title: "test"}, 200)
		b := url + "/projects/test"
		req(t, "PUT", b+"/scripts/report", map[string]any{"goal": "generate a report", "auto_repair": true}, 200)
		ev = scriptEvent(t, b, "first")
		waitScript(t, b, ev.ID, "waiting_human")
		idle(t, b, 1)
		q = read[[]core.Question](t, b+"/questions")[0]
		if q.ScriptEvent != ev.ID {
			t.Fatal(q)
		}
	}()
	func() {
		url, stop := scriptServer(t, root, `grep -q '"text":"sales"' .alwayson/turn.json
`+buildReport)
		defer stop()
		b := url + "/projects/test"
		a := core.Answer{QuestionID: q.ID, Rev: q.Rev, Choices: []core.Choice{{ID: "answer", Text: "sales"}}}
		path := b + "/questions/" + q.ID + "/answer"
		first := req(t, "POST", path, a, 200)
		if !bytes.Equal(first, req(t, "POST", path, a, 200)) {
			t.Fatal("duplicate answer")
		}
		final := waitScript(t, b, ev.ID, "consumed")
		idle(t, b, 2)
		if scriptEvent(t, b, "first").ID != ev.ID {
			t.Fatal("replayed event")
		}
		req(t, "POST", b+"/events", core.Event{Thread: "main", Key: "first", Type: "script.run", ScriptID: "other", Payload: ev.Payload}, 409)
		runs := read[[]core.Run](t, b+"/runs")
		if len(runs) != 3 || runs[0].ID != final.LastRun || runs[0].Agent != "bash" || runs[0].ExitCode == nil || *runs[0].ExitCode != 0 || runs[0].Tokens != 0 || !runs[0].UsageReported || runs[0].Stdout != "ok-main" || runs[1].Effort != "max" || runs[1].Tokens != 7 || runs[1].Phase != "build" {
			t.Fatal(runs)
		}
		d := read[core.Script](t, b+"/scripts/report")
		if runs[0].ScriptSHA != d.SHA || d.SHA == "" || d.Version != 2 {
			t.Fatal(d)
		}
		if qs := read[[]core.Question](t, b+"/questions"); len(qs) != 1 {
			t.Fatal("shell control file was interpreted")
		}
		f := read[struct{ Content string }](t, b+"/file?path=artifacts/payload.json")
		var data map[string]string
		if err := json.Unmarshal([]byte(f.Content), &data); err != nil || data["value"] != "$(false); ' &" {
			t.Fatal(f, err)
		}
		req(t, "POST", b+"/pause", nil, 200)
		req(t, "POST", b+"/timers", map[string]any{"thread_id": "timer", "key": "now", "script_id": "report", "due_at": "2020-08-20T00:00:00Z"}, 200)
		snap = req(t, "POST", b+"/export", nil, 200)
	}()
	url, stop := scriptServer(t, t.TempDir(), "exit 55")
	defer stop()
	req(t, "POST", url+"/imports", snap, 200)
	b := url + "/projects/test"
	req(t, "PUT", b+"/scripts/report", map[string]any{"content": "echo other", "expected_version": 2}, 409)
	req(t, "POST", b+"/activate", map[string]bool{"source_stopped": true}, 200)
	idle(t, b, 3)
	runs := read[[]core.Run](t, b+"/runs")
	if len(runs) != 4 || runs[0].Stdout != "ok-timer" || runs[0].ScriptVersion != 2 || runs[0].Session != "" {
		t.Fatal(runs)
	}
	versions := read[[]core.Script](t, b+"/scripts/report/versions")
	if len(versions) != 2 || versions[0].SHA != runs[0].ScriptSHA || versions[1].SHA != "" {
		t.Fatal(versions)
	}
	body := read[struct{ Content string }](t, b+"/scripts/report/versions/2")
	if !strings.Contains(body.Content, "--self-test") {
		t.Fatal("missing archived script")
	}
}

func TestScriptRepairLimitAndManualReplay(t *testing.T) {
	for _, tc := range []struct {
		name, fix string
		safe      bool
		want      string
		count     int
	}{
		{"retry-safe", "echo recovered", true, "consumed", 3},
		{"manual", "echo recovered", false, "failed", 2},
		{"second-failure", "exit 31", true, "failed", 3},
		{"bad-test", "echo bad", true, "failed", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := "ALWAYSON_OK"
			if tc.name == "bad-test" {
				marker = "no"
			}
			url, stop := scriptServer(t, t.TempDir(), `grep -q '"exit_code":23' .alwayson/turn.json
grep -q '"phase":"repair"' .alwayson/turn.json
cat > artifacts/report.sh <<'FILE'
if [[ ${1:-} == --self-test ]]; then echo `+marker+`;exit 0;fi
`+tc.fix+"\nFILE")
			defer stop()
			req(t, "POST", url+"/projects", Create{ID: "test", Title: "test"}, 200)
			b := url + "/projects/test"
			req(t, "PUT", b+"/scripts/report", map[string]any{"content": "echo unsafe >artifacts/rejected.txt; echo diagnostic >&2; exit 23", "auto_repair": true, "retry_safe": tc.safe}, 200)
			e := scriptEvent(t, b, "error")
			waitScript(t, b, e.ID, tc.want)
			runs := read[[]core.Run](t, b+"/runs")
			if len(runs) != tc.count || runs[len(runs)-2].Phase != "repair" || runs[len(runs)-1].Stderr != "diagnostic\n" {
				t.Fatal(runs)
			}
			req(t, "GET", b+"/file?path=artifacts/rejected.txt", nil, 404)
			d := read[core.Script](t, b+"/scripts/report")
			if tc.name == "bad-test" {
				if d.Version != 1 || len(runs[0].Drafts) != 1 {
					t.Fatal(d, runs)
				}
			} else if d.Version != 2 {
				t.Fatal(d)
			}
			if !tc.safe {
				req(t, "POST", b+"/events/"+e.ID+"/retry", nil, 200)
				waitScript(t, b, e.ID, "consumed")
				req(t, "POST", b+"/events/"+e.ID+"/retry", nil, 409)
			}
		})
	}
}

func TestBashValidationAndFencing(t *testing.T) {
	url, stop := scriptServer(t, t.TempDir(), "exit 59")
	defer stop()
	req(t, "POST", url+"/projects", Create{ID: "test", Title: "test"}, 200)
	b := url + "/projects/test"
	addr := b + "/scripts/report"
	for _, input := range []map[string]any{{"path": "../x.sh", "content": "true"}, {"content": "if then"}, {"content": ""}, {"content": "true", "timeout_seconds": -1}} {
		req(t, "PUT", addr, input, 400)
	}
	req(t, "PUT", addr, map[string]any{"content": "echo started; sleep 10", "timeout_seconds": 1, "auto_repair": true, "retry_safe": true}, 200)
	e := scriptEvent(t, b, "timeout")
	waitScript(t, b, e.ID, "failed")
	runs := read[[]core.Run](t, b+"/runs")
	if len(runs) != 1 || !strings.Contains(runs[0].Error, "deadline") || runs[0].Stdout != "started\n" {
		t.Fatal(runs)
	}
	req(t, "PUT", addr, map[string]any{"content": "echo wrong"}, 409)
	req(t, "PUT", addr, map[string]any{"content": "printf '%70000s' x", "expected_version": 1}, 200)
	e = scriptEvent(t, b, "large")
	waitScript(t, b, e.ID, "consumed")
	runs = read[[]core.Run](t, b+"/runs")
	if !runs[0].Truncated || len(runs[0].Stdout) != 64<<10 {
		t.Fatal("missing output limit")
	}
	st := read[core.Status](t, b+"/status")
	req(t, "PUT", b+"/file?path=artifacts/report.sh", map[string]any{"content": "echo changed", "expected_revision": st.Revision}, 200)
	e = scriptEvent(t, b, "tamper")
	waitScript(t, b, e.ID, "failed")
	original := read[struct{ Content string }](t, b+"/scripts/report/versions/1")
	if !strings.Contains(original.Content, "sleep 10") {
		t.Fatal(original)
	}
	if len(read[[]core.Run](t, b+"/runs")) != 2 {
		t.Fatal("unexpected launch")
	}
	req(t, "PUT", addr, map[string]any{"path": "artifacts/report.sh", "expected_version": 2}, 200)
	req(t, "DELETE", addr+"?version=2", nil, 409)
	req(t, "DELETE", addr+"?version=3", nil, 200)
	req(t, "POST", b+"/events", core.Event{ScriptID: "report", Thread: "t", Key: "disabled", Payload: map[string]any{}}, 409)
	demo, closeDemo := serve(t, t.TempDir())
	defer closeDemo()
	req(t, "POST", demo+"/api/projects", Create{ID: "test", Title: "test"}, 200)
	req(t, "PUT", demo+"/api/projects/test/scripts/report", map[string]any{"content": "true"}, 404)
	req(t, "POST", demo+"/api/projects/test/events", core.Event{ScriptID: "report", Thread: "t", Key: "disabled", Payload: map[string]any{}}, 503)
}

func TestScriptWaitingAndDisable(t *testing.T) {
	url, stop := scriptServer(t, t.TempDir(), `echo '{"alwayson":"ask_user","question":"Choose?"}' >.alwayson/result.json`)
	defer stop()
	req(t, "POST", url+"/projects", Create{ID: "test", Title: "test"}, 200)
	b := url + "/projects/test"
	req(t, "PUT", b+"/scripts/report", map[string]string{"goal": "generate"}, 200)
	first := scriptEvent(t, b, "one")
	waitScript(t, b, first.ID, "waiting_human")
	second := scriptEvent(t, b, "two")
	req(t, "POST", b+"/timers", map[string]any{"key": "weekly", "thread_id": "main", "script_id": "report", "daily": "11:30"}, 200)
	// A separate script proceeds while both invocations of report are blocked.
	req(t, "PUT", b+"/scripts/unrelated", map[string]string{"content": "echo ok"}, 200)
	req(t, "POST", b+"/events", core.Event{ScriptID: "unrelated", Thread: "another", Key: "next", Payload: map[string]any{}}, 200)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(30 * time.Millisecond) {
		st := read[core.Status](t, b+"/status")
		if st.Owner == "" && st.Pending == 1 && st.Waiting == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(st)
		}
	}
	if len(read[[]core.Run](t, b+"/runs")) != 2 || read[core.Entry](t, b+"/events/"+second.ID).State != "pending" {
		t.Fatal("second developer launched")
	}
	req(t, "DELETE", b+"/scripts/report?version=1", nil, 200)
	waitScript(t, b, first.ID, "failed")
	waitScript(t, b, second.ID, "failed")
	if read[[]core.Question](t, b+"/questions")[0].State != "superseded" || read[[]core.Timer](t, b+"/timers")[0].State != "cancelled" {
		t.Fatal("old trigger or question still active")
	}
}

func TestScriptAnswerMustMatchCurrentInputs(t *testing.T) {
	for _, change := range []string{"definition", "goal"} {
		t.Run(change, func(t *testing.T) {
			url, stop := scriptServer(t, t.TempDir(), `echo '{"alwayson":"ask_user","question":"Which group?"}' >.alwayson/result.json`)
			defer stop()
			req(t, "POST", url+"/projects", Create{ID: "test", Title: "test"}, 200)
			b := url + "/projects/test"
			req(t, "PUT", b+"/scripts/report", map[string]string{"goal": "generate"}, 200)
			ev := scriptEvent(t, b, "first")
			waitScript(t, b, ev.ID, "waiting_human")
			req(t, "POST", b+"/pause", nil, 200)
			q := read[[]core.Question](t, b+"/questions?state=open")[0]
			a := core.Answer{QuestionID: q.ID, Rev: q.Rev, Choices: []core.Choice{{ID: "answer", Text: "sales"}}}
			req(t, "POST", b+"/questions/"+q.ID+"/answer", a, 200)
			if change == "definition" {
				req(t, "PUT", b+"/scripts/report", map[string]any{"expected_version": 1, "content": "echo wrong"}, 200)
			} else {
				st := read[core.Status](t, b+"/status")
				req(t, "PUT", b+"/file?path=goal.md", map[string]any{"expected_revision": st.Revision, "content": "changed goal"}, 200)
			}
			req(t, "POST", b+"/resume", nil, 200)
			waitScript(t, b, ev.ID, "suppressed")
			if len(read[[]core.Run](t, b+"/runs")) != 1 {
				t.Fatal("a stale answer started another run")
			}
		})
	}
}

func TestScriptPauseDoesNotReplay(t *testing.T) {
	url, stop := scriptServer(t, t.TempDir(), "exit 19")
	defer stop()
	req(t, "POST", url+"/projects", Create{ID: "test", Title: "test"}, 200)
	b := url + "/projects/test"
	req(t, "PUT", b+"/scripts/report", map[string]any{"content": "echo never >artifacts/tmp; sleep 15", "retry_safe": true, "auto_repair": true}, 200)
	e := scriptEvent(t, b, "pause")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if runs := read[[]core.Run](t, b+"/runs"); len(runs) > 0 && runs[0].External {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no launch")
		}
	}
	req(t, "POST", b+"/pause", nil, 200)
	waitScript(t, b, e.ID, "failed")
	req(t, "POST", b+"/resume", nil, 200)
	req(t, "GET", b+"/file?path=artifacts/tmp", nil, 404)
	if runs := read[[]core.Run](t, b+"/runs"); len(runs) != 1 || runs[0].State != "interrupted" {
		t.Fatal(runs)
	}
}
