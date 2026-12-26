package httpapi

import (
	"testing"

	"alwayson/internal/core"
)

func TestExecutionAPIControls(t *testing.T) {
	host := &apiHost{infos: apiChatInfos(), fn: func(in core.Turn, _ *core.Tools) (core.Output, error) {
		return core.Output{Outcome: "send", Message: "ok"}, nil
	}}
	srv, _, done := serveAgent(t, t.TempDir(), host)
	defer done()
	api := srv.URL + "/api"
	req(t, "POST", api+"/projects", Create{ID: "p", Title: "P"}, 200)
	p := api + "/projects/p"
	req(t, "POST", p+"/pause", nil, 200)
	settings := read[core.RuntimeView](t, p+"/runtime/executions")
	x := core.Execution{Provider: "codebuddy", Model: "deepseek-v4.1-flash", Effort: "max"}
	tune := map[string]any{"op": "profile.tune", "name": "human", "value": x, "revision": settings.Revision}
	req(t, "POST", p+"/runtime", tune, 200)
	req(t, "POST", p+"/runtime", tune, 409)
	after := read[core.RuntimeView](t, p+"/runtime/executions")
	if after.Active != "human" || after.Agent.Name != x.Provider || after.Agent.Effort != x.Effort || after.Agent.Model != x.Model {
		t.Fatal(after)
	}
	req(t, "POST", p+"/chat", core.ChatInput{Thread: "a", Text: "hi", Key: "k", Execution: core.Execution{Profile: "missing"}}, 400)
	req(t, "POST", p+"/chat", core.ChatInput{Thread: "a", Text: "hi", Key: "k", Execution: core.Execution{Provider: "claude", Effort: "xhigh"}}, 400)
	req(t, "POST", p+"/chat", core.ChatInput{Thread: "a", Text: "hi", Key: "k", Execution: core.Execution{Provider: "codex", Model: "m", Effort: "high"}}, 200)
	s := read[core.ChatSession](t, p+"/chat/sessions/a")
	if s.Execution.Model != "m" || s.Execution.Effort != "high" || s.Agent != "codex" {
		t.Fatal(s)
	}
	w := core.WorkSpec{ID: "w", Thread: "t", Goal: "test", Output: "artifacts/r.txt", Contains: "done", MaxSteps: 2, Execution: core.Execution{Profile: "human"}}
	req(t, "POST", p+"/work", w, 200)
	url := p + "/work/w/execution"
	change := map[string]any{"execution": core.Execution{Provider: "claude", Model: "cc", Effort: "low"}, "config_version": 0}
	req(t, "PUT", url, change, 200)
	req(t, "PUT", url, change, 409)
	req(t, "PUT", url, map[string]any{"config_version": 1}, 400)
	req(t, "PUT", url, map[string]any{"config_version": 1, "execution": core.Execution{Provider: "agy"}}, 503)
	req(t, "POST", p+"/work", w, 200)
	list := read[[]core.Work](t, p+"/work")
	if len(list) != 1 || list[0].Execution.Model != "cc" || list[0].Version != 0 || list[0].ConfigVersion != 1 {
		t.Fatal(list)
	}
	req(t, "PUT", url, map[string]any{"config_version": 1, "execution": core.Execution{}}, 200)
}
