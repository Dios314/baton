package httpapi

import (
	"alwayson/internal/agent"
	"alwayson/internal/core"
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Exercise the full HTTP/CLI path without calling a vendor. Each process has
// only its freshly materialized project, including on the second host.
func TestCheckpointQuestionAndModelHandoff(t *testing.T) {
	root := t.TempDir()
	install := func(name, script string) {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ALWAYSON_"+name+"_BIN", path)
	}
	install("CODEX", `cat >/dev/null
test -f .alwayson/turn.json
test ! -e .runtime
if [ ! -f artifacts/result.csv ];then
  printf 'supplier,amount\n' >artifacts/result.csv
  echo '{"alwayson":"checkpoint","done":true,"summary":"draft"}' >.alwayson/result.json
else
  grep -q '"version":1' .alwayson/turn.json
  echo "use explicit answer" >memory/rule.md
  echo '{"alwayson":"ask_user","question":"含运费？","options":["9150","8800"]}' >.alwayson/result.json
fi
echo '{"type":"thread.started","thread_id":"codex-1"}'
echo '{"type":"turn.completed","usage":{"input_tokens":11,"output_tokens":2}}'
`)
	install("CLAUDE", `cat >/dev/null
grep -q "use explicit answer" memory/rule.md
grep -q "prepare quote" goal.md
grep -q "question.answered" .alwayson/turn.json
grep -q "choice-2" .alwayson/turn.json
grep -q "^supplier,amount" artifacts/result.csv
test ! -e .alwayson/result.json
printf 'T42,8800\n' >>artifacts/result.csv
echo '{"type":"result","subtype":"success","session_id":"replaced","result":"{\"alwayson\":\"checkpoint\",\"done\":true,\"summary\":\"used confirmed goods\"}"}'
`)
	install("QODERCLI", "exit 9\n")
	t.Setenv("ALWAYSON_AGY_BIN", "/nonexistent/agy")
	start := func() (string, func()) {
		a, err := agent.NewHost("codex", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		service, err := New(root, a, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(service.Handler(""))
		return server.URL + "/api", func() { server.Close(); service.Close() }
	}
	var pending core.Question
	func() {
		url, stop := start()
		defer stop()
		if rows := read[[]core.AgentInfo](t, url+"/agents"); len(rows) != 5 {
			t.Fatal(rows)
		}
		req(t, "POST", url+"/projects", Create{ID: "prj", Title: "handoff", Goal: "prepare quote", Agent: "codex"}, 200)
		base := url + "/projects/prj"
		req(t, "PUT", base+"/agent", map[string]string{"agent": "sh"}, 400)
		req(t, "PUT", base+"/agent", map[string]string{"agent": "agy"}, 503)
		req(t, "POST", base+"/work", core.WorkSpec{ID: "test", Thread: "quote", Goal: "quote", Output: "artifacts/result.csv", Contains: "T42,8800", MaxSteps: 4}, 200)
		idle(t, base, 1)
		items := read[[]core.Work](t, base+"/work")
		qs := read[[]core.Question](t, base+"/questions")
		if len(items) != 1 || items[0].State != "waiting_human" || items[0].Version != 1 || items[0].Evidence == "" || len(qs) != 1 || qs[0].State != "open" {
			t.Fatalf("missing wait state: %+v %+v", items, qs)
		}
		pending = qs[0]
		req(t, "PUT", base+"/agent", map[string]string{"agent": "claude"}, 200)
	}()
	url, stop := start()
	defer stop()
	base := url + "/projects/prj"
	if read[core.Status](t, base+"/status").Agent != "claude" {
		t.Fatal("agent switch did not persist")
	}
	answer := core.Answer{QuestionID: pending.ID, Rev: pending.Rev, Choices: []core.Choice{{ID: "answer", Selected: []string{"choice-2"}}}}
	endpoint := base + "/questions/" + pending.ID + "/answer"
	receipt := req(t, "POST", endpoint, answer, 200)
	idle(t, base, 2)
	if !bytes.Equal(receipt, req(t, "POST", endpoint, answer, 200)) {
		t.Fatal("receipt changed")
	}
	items := read[[]core.Work](t, base+"/work")
	got := read[struct {
		File    core.Document
		Content string
	}](t, base+"/file?path=artifacts/result.csv")
	runs := read[[]core.Run](t, base+"/runs")
	if len(items) != 1 || items[0].State != "completed" || items[0].Version != 2 || items[0].Evidence != got.File.SHA || got.Content != "supplier,amount\nT42,8800\n" || len(runs) != 3 || runs[0].Agent != "claude" || runs[0].Session != "replaced" || runs[1].Agent != "codex" || runs[1].Tokens != 13 {
		t.Fatalf("unexpected handoff result %v %v %v", items, got, runs)
	}
}
