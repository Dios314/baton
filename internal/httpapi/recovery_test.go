package httpapi

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"alwayson/internal/agent"
	"alwayson/internal/core"
)

// Reproduce a failed question.answered run, including an attempted operation,
// a concurrent edit, a cold start, a different CLI and duplicate user input.
func TestRejectedAnswerDraftHandoff(t *testing.T) {
	install := func(name, script string) {
		t.Helper()
		bin := filepath.Join(t.TempDir(), "cli")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nset -eu\ncat >/dev/null\n"+script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ALWAYSON_"+name+"_BIN", bin)
	}
	install("CODEBUDDY", `
if grep -q 'question.answered' .alwayson/turn.json; then
  printf 'verified source' > artifacts/cover.go
  printf 'old value' > work/notes.md
  printf 'stale memo' > memory/remove.md
  echo '{"alwayson":"checkpoint","summary":"not valid","done":"true","timers":[{"key":"never","due_at":"2099-01-01T00:00:00Z","instruction":"ignore"}],"operations":[{"key":"never","args":{}}]}' > .alwayson/result.json
  echo '[{"type":"result","subtype":"success","session_id":"failed-sid","result":"do not publish","usage":{"input_tokens":20,"output_tokens":3}}]'
else
  echo '{"alwayson":"ask_user","question":"which?"}' >.alwayson/result.json
  echo '{"type":"result","subtype":"success","result":"ask"}'
fi
`)
	t.Setenv("ALWAYSON_CODEBUDDY_MODEL", "deepseek-v4.1-flash")
	install("CLAUDE", `
if grep -q '"thread_id":"other"' .alwayson/turn.json; then
  test ! -e artifacts/cover.go
  test ! -e work/notes.md
  test ! -e memory/remove.md
  echo '{"type":"result","subtype":"success","result":"ordinary"}'
  exit 0
fi
grep -q '"restored":\["artifacts/cover.go"\]' .alwayson/turn.json
grep -q '"skipped":\["memory/remove.md","work/notes.md"\]' .alwayson/turn.json
grep -q '"text":"blue"' .alwayson/turn.json
grep -q '"version":0' .alwayson/turn.json
test ! -e memory/remove.md
test ! -e .alwayson/result.json
test "$(cat work/notes.md)" = "new value"
test "$(cat artifacts/cover.go)" = "verified source"
printf 'approved "as is"\nsecond line' > .alwayson/done.txt
echo '{"type":"result","subtype":"success","session_id":"new-sid","result":"complete","usage":{"total_tokens":17}}'
`)
	root := t.TempDir()
	start := func() (string, func()) {
		h, err := agent.NewHost("codebuddy", 10*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		s, err := New(root, h, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(s.Handler(""))
		return srv.URL + "/api", func() { srv.Close(); s.Close() }
	}
	var failed core.Run
	var answer core.Answer
	var receipt []byte
	func() {
		u, stop := start()
		defer stop()
		req(t, "POST", u+"/projects", Create{ID: "code", Title: "test", Agent: "codebuddy"}, 200)
		p := u + "/projects/code"
		req(t, "PUT", p+"/file?path=memory/remove.md", map[string]any{"expected_revision": 1, "content": "initial"}, 200)
		req(t, "POST", p+"/work", core.WorkSpec{ID: "compile", Thread: "main", Goal: "test", Output: "artifacts/cover.go", Contains: "verified", MaxSteps: 1}, 200)
		idle(t, p, 1)
		q := read[[]core.Question](t, p+"/questions")[0]
		answer = core.Answer{QuestionID: q.ID, Rev: q.Rev, Choices: []core.Choice{{ID: "answer", Text: "blue"}}}
		receipt = req(t, "POST", p+"/questions/"+q.ID+"/answer", answer, 200)
		for until := time.Now().Add(5 * time.Second); ; time.Sleep(15 * time.Millisecond) {
			st := read[core.Status](t, p+"/status")
			if st.Failed == 1 && st.Owner == "" && st.Pending == 0 && st.Revision == 3 {
				break
			}
			if time.Now().After(until) {
				t.Fatal(st)
			}
		}
		failed = read[[]core.Run](t, p+"/runs")[0]
		if failed.State != "failed" || failed.Model != "deepseek-v4.1-flash" || failed.Session != "failed-sid" || failed.Tokens != 23 || !failed.UsageReported || len(failed.Drafts) != 3 {
			t.Fatal(failed)
		}
		req(t, "GET", p+"/file?path=artifacts/cover.go", nil, 404)
		if len(read[[]core.Message](t, p+"/outbox")) != 1 || len(read[[]core.Timer](t, p+"/timers")) != 0 || len(read[[]core.Operation](t, p+"/operations")) != 0 {
			t.Fatal("rejected control affected project")
		}
	}()
	u, stop := start()
	defer stop()
	p := u + "/projects/code"
	draft := p + "/runs/" + failed.ID + "/draft?path="
	if got := read[struct{ Content string }](t, draft+"artifacts/cover.go"); got.Content != "verified source" {
		t.Fatal(got)
	}
	req(t, "GET", draft+"goal.md", nil, 400)
	req(t, "GET", draft+"artifacts/missing.go", nil, 404)
	req(t, "GET", draft+"artifacts/../goal.md", nil, 400)
	if !bytes.Equal(receipt, req(t, "POST", p+"/questions/"+answer.QuestionID+"/answer", answer, 200)) {
		t.Fatal("receipt mismatch")
	}
	req(t, "PUT", p+"/agent", map[string]string{"agent": "claude"}, 200)
	req(t, "DELETE", p+"/memories/remove.md?expected_revision=3", nil, 200)
	req(t, "POST", p+"/events", core.Event{Thread: "other", Key: "independent", Type: "user.message", Payload: map[string]any{}}, 200)
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		st := read[core.Status](t, p+"/status")
		if st.Owner == "" && st.Pending == 0 && st.Failed == 1 && st.Revision == 5 {
			break
		}
		if time.Now().After(until) {
			t.Fatal(st, read[[]core.Run](t, p+"/runs"))
		}
	}
	req(t, "PUT", p+"/file?path=work/notes.md", map[string]any{"expected_revision": 5, "content": "new value"}, 200)
	retry := p + "/events/" + failed.EventID + "/retry"
	req(t, "POST", retry, nil, 200)
	req(t, "POST", retry, nil, 409)
	idle(t, p, 3)
	req(t, "POST", retry, nil, 409)
	w := read[[]core.Work](t, p+"/work")[0]
	rs := read[[]core.Run](t, p+"/runs")
	f := read[struct {
		File    core.Document
		Content string
	}](t, p+"/file?path=artifacts/cover.go")
	if len(rs) != 4 || rs[0].Agent != "claude" || rs[0].RestoredFrom != failed.ID || rs[0].Tokens != 17 || rs[0].Session != "new-sid" ||
		f.Content != "verified source" || f.File.Source != rs[0].ID || w.Version != 1 || w.State != "completed" || w.Evidence != f.File.SHA || w.Progress != "approved \"as is\"\nsecond line" {
		t.Fatal(rs, w, f)
	}
	if got := read[struct{ Content string }](t, p+"/file?path=work/notes.md"); got.Content != "new value" {
		t.Fatal(got)
	}
	req(t, "GET", p+"/file?path=memory/remove.md", nil, 404)
}
