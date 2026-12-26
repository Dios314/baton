package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"alwayson/internal/agent"
	"alwayson/internal/core"
	"alwayson/skills"
)

func TestSessionScriptCardAndLateProviderError(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	t.Setenv("FIXTURE_DIR", dir)
	t.Setenv("ALWAYSON_CODEX_BIN", bin)
	t.Setenv("ALWAYSON_AO_BIN", bin)
	program := `#!/bin/sh
set -eu
cat >/dev/null
test "$AO_SCRIPT_ID/$BATON_SCRIPT_ID" = report/report
if ! grep -q '"answer":{"question_id"' .alwayson/turn.json; then
  echo bad >artifacts/unrelated
  echo "$BATON_ROOT" >"$FIXTURE_DIR/root"
  while ! test -f "$FIXTURE_DIR/exit"; do sleep 0.02; done
  echo 'late' >artifacts/late
  echo '{"type":"turn.failed","thread_id":"sid","usage":{"total_tokens":11}}'
  exit 7
fi
grep -q '"text":"sales"' .alwayson/turn.json
` + buildReport + `
echo '{"type":"item.completed","item":{"type":"agent_message","text":"done"}}'
echo '{"type":"turn.completed"}'
`
	if err := os.WriteFile(bin, []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	h, err := agent.NewHost("codex", 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(t.TempDir(), h, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	server := httptest.NewServer(s.Handler(""))
	defer server.Close()
	api := server.URL + "/api"
	if err := h.ConfigureCLI(api); err != nil {
		t.Fatal(err)
	}
	if string(req(t, "GET", api+"/skill", nil, 200)) != skills.AlwaysOn {
		t.Fatal("mismatched skill")
	}
	req(t, "POST", api+"/projects", Create{ID: "test", Title: "test"}, 200)
	b := api + "/projects/test"
	req(t, "PUT", b+"/scripts/report", map[string]string{"goal": "generate"}, 200)
	ev := scriptEvent(t, b, "first")
	var root string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		data, _ := os.ReadFile(filepath.Join(dir, "root"))
		if len(data) > 1 && data[len(data)-1] == '\n' {
			root = string(data[:len(data)-1])
			break
		}
	}
	if root == "" {
		t.Fatal("provider did not start")
	}
	id := read[core.Entry](t, b+"/events/"+ev.ID).LastRun
	ctx := b + "/context?run_id=" + id
	if turn := read[core.Turn](t, ctx); turn.Script == nil || turn.Event.ID != ev.ID {
		t.Fatal(turn)
	}
	req(t, "GET", ctx+"&thread=other", nil, 409)
	actions := b + "/runs/" + id + "/actions"
	req(t, "POST", actions, core.RunAction{Action: "silent"}, 400)
	card := core.QuestionInput{RunID: id, Ask: core.Ask{Items: []core.Item{{ID: "group", Type: "text", Title: "Which group?", Required: true}}}}
	req(t, "POST", b+"/questions", card, 400)
	if err := os.Remove(filepath.Join(root, "artifacts/unrelated")); err != nil {
		t.Fatal(err)
	}
	first := req(t, "POST", b+"/questions", card, 200)
	var q core.Question
	if err := json.Unmarshal(first, &q); err != nil || q.ScriptEvent != ev.ID || q.Request.Key != id || q.State != "open" {
		t.Fatal(q, err)
	}
	if !bytes.Equal(first, req(t, "POST", b+"/questions", card, 200)) {
		t.Fatal("different receipt")
	}
	req(t, "GET", ctx, nil, 409)
	req(t, "POST", actions, core.RunAction{Action: "send", Message: "late"}, 409)
	req(t, "POST", b+"/runs/"+id+"/operations", map[string]any{"key": "late", "args": map[string]any{}}, 409)
	req(t, "POST", b+"/questions/"+q.ID+"/answer", core.Answer{QuestionID: q.ID, Rev: q.Rev, Choices: []core.Choice{{ID: "group", Text: "sales"}}}, 200)
	if err := os.WriteFile(filepath.Join(dir, "exit"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitScript(t, b, ev.ID, "consumed")
	runs := read[[]core.Run](t, b+"/runs")
	if len(runs) != 3 || runs[2].ID != id || runs[2].State != "completed" || runs[2].QuestionID != q.ID || runs[2].Tokens != 11 || runs[2].Session != "sid" || runs[0].Stdout != "ok-main" {
		t.Fatal(runs)
	}
	for _, name := range []string{"unrelated", "late"} {
		req(t, "GET", b+"/file?path=artifacts/"+name, nil, 404)
	}
	if cards := read[[]core.Question](t, b+"/questions"); len(cards) != 1 || cards[0].State != "answered" {
		t.Fatal(cards)
	}
}

func TestUncertainOperationReceipt(t *testing.T) {
	w := httptest.NewRecorder()
	write(w, nil, errors.Join(core.ErrUnknown, errors.New("private connector detail")))
	var result map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 409 || result["error"] != core.ErrUnknown.Error() {
		t.Fatal(w.Code, result, err)
	}
}
