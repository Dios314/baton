package main

import (
	"strings"
	"testing"
)

func localExecutionMap(t *testing.T, body object) map[string]any {
	t.Helper()
	raw, ok := body["execution"]
	if !ok {
		return nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("execution 不是对象: %#v", raw)
	}
	return m
}

func TestLocalChatSendExecutionFlags(t *testing.T) {
	const reply = `{"event_id":"ev-1"}`
	got, calls := exchange(t, "", strings.Fields("chat send p --text hi --profile dev --model m1 --effort high"), reply)
	body := bodyObject(t, calls[0].body)
	exec := localExecutionMap(t, body)
	if got.code != 0 || body["agent"] != nil || len(exec) != 3 || exec["profile"] != "dev" || exec["model"] != "m1" || exec["effort"] != "high" || exec["provider"] != nil {
		t.Fatalf("chat send execution %+v %+v %+v", got, body, exec)
	}

	// Chat keeps its legacy --agent at the top level and never copies it into execution.provider.
	got, calls = exchange(t, "", strings.Fields("chat send p --text hi --agent claude --profile dev --model m1"), reply)
	body = bodyObject(t, calls[0].body)
	exec = localExecutionMap(t, body)
	if got.code != 0 || body["agent"] != "claude" || len(exec) != 2 || exec["profile"] != "dev" || exec["model"] != "m1" || exec["provider"] != nil {
		t.Fatalf("chat agent stays top-level %+v %+v %+v", got, body, exec)
	}

	// Explicit default clears the chat agent override.
	got, calls = exchange(t, "", strings.Fields("chat send p --text hi --agent default"), reply)
	body = bodyObject(t, calls[0].body)
	if got.code != 0 || body["agent"] != nil || localExecutionMap(t, body) != nil {
		t.Fatalf("chat default clears agent %+v %+v", got, body)
	}

	// No execution flags leaves the old request shape unchanged.
	got, calls = exchange(t, "", strings.Fields("chat send p --text hi"), reply)
	body = bodyObject(t, calls[0].body)
	if got.code != 0 || body["agent"] != nil || localExecutionMap(t, body) != nil {
		t.Fatalf("plain chat send %+v %+v", got, body)
	}
}

func TestLocalWorkDispatchExecutionFlags(t *testing.T) {
	t.Setenv("BATON_PROJECT_ID", "p")
	t.Setenv("BATON_THREAD_ID", "chat")
	t.Setenv("BATON_EVENT_ID", "ev-1")
	const reply = `{"work_id":"w","state":"ready"}`
	got, calls := exchange(t, "", strings.Fields("work dispatch --goal g --output artifacts/a.md --contains c --profile dev --agent codex --model m1 --effort high"), reply)
	body := bodyObject(t, calls[0].body)
	exec := localExecutionMap(t, body)
	if got.code != 0 || body["agent"] != nil || len(exec) != 4 || exec["profile"] != "dev" || exec["provider"] != "codex" || exec["model"] != "m1" || exec["effort"] != "high" {
		t.Fatalf("work dispatch execution %+v %+v %+v", got, body, exec)
	}

	// Work maps --agent to execution.provider; default clears that override.
	got, calls = exchange(t, "", strings.Fields("work dispatch --goal g --output artifacts/a.md --contains c --agent codex"), reply)
	body = bodyObject(t, calls[0].body)
	exec = localExecutionMap(t, body)
	if got.code != 0 || len(exec) != 1 || exec["provider"] != "codex" {
		t.Fatalf("work dispatch provider %+v %+v", got, body)
	}
	got, calls = exchange(t, "", strings.Fields("work dispatch --goal g --output artifacts/a.md --contains c --agent default --model m1"), reply)
	body = bodyObject(t, calls[0].body)
	exec = localExecutionMap(t, body)
	if got.code != 0 || len(exec) != 1 || exec["model"] != "m1" || exec["provider"] != nil {
		t.Fatalf("work dispatch default agent %+v %+v", got, body)
	}
}

func TestLocalChatResumeExecutionRestore(t *testing.T) {
	t.Setenv("BATON_PROJECT_ID", "p")
	const summary = `{"project_id":"p","thread_id":"dev","chat_agent":"claude","execution":{"profile":"dev","model":"m1","effort":"high"}}`
	const receipt = `{"event_id":"ev-1"}`

	// With no overrides, resume restores both chat_agent and execution.
	got, calls := exchange(t, "", []string{"chat", "resume", "p", "dev", "--text", "hi"}, summary, receipt)
	body := bodyObject(t, calls[1].body)
	exec := localExecutionMap(t, body)
	if got.code != 0 || body["agent"] != "claude" || exec["profile"] != "dev" || exec["model"] != "m1" || exec["effort"] != "high" {
		t.Fatalf("resume restore %+v %+v %+v", got, body, exec)
	}

	// Changing the agent drops the previous execution overrides.
	got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--text", "hi", "--agent", "codex"}, summary, receipt)
	body = bodyObject(t, calls[1].body)
	if got.code != 0 || body["agent"] != "codex" || localExecutionMap(t, body) != nil {
		t.Fatalf("resume new agent %+v %+v", got, body)
	}

	// Explicit --agent default clears both the agent and previous overrides.
	got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--text", "hi", "--agent", "default"}, summary, receipt)
	body = bodyObject(t, calls[1].body)
	if got.code != 0 || body["agent"] != nil || localExecutionMap(t, body) != nil {
		t.Fatalf("resume default agent %+v %+v", got, body)
	}

	// Changing the profile resets previous overrides and the old chat agent override.
	got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--text", "hi", "--profile", "prod"}, summary, receipt)
	body = bodyObject(t, calls[1].body)
	exec = localExecutionMap(t, body)
	if got.code != 0 || body["agent"] != "default" || len(exec) != 1 || exec["profile"] != "prod" {
		t.Fatalf("resume profile reset %+v %+v %+v", got, body, exec)
	}
}

func TestLocalChatResumeExecutionModelEffort(t *testing.T) {
	t.Setenv("BATON_PROJECT_ID", "p")
	const summary = `{"project_id":"p","thread_id":"dev","chat_agent":"claude","execution":{"profile":"dev","model":"m1","effort":"high"}}`
	const receipt = `{"event_id":"ev-1"}`

	got, calls := exchange(t, "", []string{"chat", "resume", "p", "dev", "--text", "hi", "--profile", "prod"}, summary, receipt)
	body := bodyObject(t, calls[1].body)
	exec := localExecutionMap(t, body)
	if got.code != 0 || body["agent"] != "default" || len(exec) != 1 || exec["profile"] != "prod" {
		t.Fatalf("resume new profile %+v %+v %+v", got, body, exec)
	}

	// Only --model overrides the model and clears the old effort when the model changes.
	got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--text", "hi", "--model", "m2"}, summary, receipt)
	body = bodyObject(t, calls[1].body)
	exec = localExecutionMap(t, body)
	if got.code != 0 || body["agent"] != "claude" || exec["profile"] != "dev" || exec["model"] != "m2" || exec["effort"] != nil {
		t.Fatalf("resume model change %+v %+v %+v", got, body, exec)
	}

	// Same model keeps the old effort; only --effort replaces that field.
	got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--text", "hi", "--model", "m1"}, summary, receipt)
	body = bodyObject(t, calls[1].body)
	exec = localExecutionMap(t, body)
	if got.code != 0 || exec["model"] != "m1" || exec["effort"] != "high" || exec["profile"] != "dev" {
		t.Fatalf("resume same model %+v %+v %+v", got, body, exec)
	}
	got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--text", "hi", "--effort", "low"}, summary, receipt)
	body = bodyObject(t, calls[1].body)
	exec = localExecutionMap(t, body)
	if got.code != 0 || body["agent"] != "claude" || exec["model"] != "m1" || exec["effort"] != "low" {
		t.Fatalf("resume effort %+v %+v %+v", got, body, exec)
	}
	got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--text", "hi", "--model", "m2", "--effort", "low"}, summary, receipt)
	body = bodyObject(t, calls[1].body)
	exec = localExecutionMap(t, body)
	if got.code != 0 || exec["model"] != "m2" || exec["effort"] != "low" || exec["profile"] != "dev" {
		t.Fatalf("resume model and effort %+v %+v %+v", got, body, exec)
	}
}

func TestLocalWorkTune(t *testing.T) {
	const reply = `{"work_id":"w1","config_version":4,"execution":{"provider":"codex"}}`
	got, calls := exchange(t, "", strings.Fields("work tune p w1 --config-version 3 --profile dev --agent codex --model m1 --effort high"), reply)
	if got.code != 0 || len(calls) != 1 || calls[0].method != "PUT" || calls[0].uri != "/cli/api/projects/p/work/w1/execution" {
		t.Fatalf("work tune %+v %+v", got, calls)
	}
	body := bodyObject(t, calls[0].body)
	exec := localExecutionMap(t, body)
	if body["config_version"] != float64(3) || exec["profile"] != "dev" || exec["provider"] != "codex" || exec["model"] != "m1" || exec["effort"] != "high" {
		t.Fatalf("work tune body %+v", body)
	}

	// --inherit sends an explicit empty execution object.
	got, calls = exchange(t, "", strings.Fields("work tune p w1 --config-version 0 --inherit"), reply)
	body = bodyObject(t, calls[0].body)
	if got.code != 0 || bodyObject(t, calls[0].body)["config_version"] != float64(0) || len(localExecutionMap(t, body)) != 0 {
		t.Fatalf("work tune inherit %+v %+v", got, body)
	}

	for _, args := range []string{
		"work tune p w1 --inherit",
		"work tune p w1 --config-version -1 --inherit",
		"work tune p w1 --config-version 3",
		"work tune p w1 --config-version 3 --inherit --profile dev",
		"work tune p w1 --config-version 3 --profile ../bad",
		"work tune p w1 --config-version 3 --agent ../bad",
		"work tune p w1 --config-version 3 --model ' '",
		"work tune p w1 --config-version 3 --effort ../bad",
		"work tune p w1 --config-version 3 --inherit --unknown x",
		"work tune ../bad w1 --config-version 3 --inherit",
	} {
		got, calls := exchange(t, "", strings.Fields(args))
		if got.code == 0 || got.out != "" || got.diag == "" || len(calls) != 0 {
			t.Fatalf("invalid work tune %q: %+v %+v", args, got, calls)
		}
	}
}

func TestLocalProfileTune(t *testing.T) {
	const reply = `{"ok":true,"revision":5}`
	got, calls := exchange(t, "", strings.Fields("profile tune p dev --revision 4 --agent codex --model m1 --effort high"), reply)
	if got.code != 0 || len(calls) != 1 || calls[0].method != "POST" || calls[0].uri != "/cli/api/projects/p/runtime" {
		t.Fatalf("profile tune %+v %+v", got, calls)
	}
	body := bodyObject(t, calls[0].body)
	value, _ := body["value"].(map[string]any)
	if body["op"] != "profile.tune" || body["name"] != "dev" || body["revision"] != float64(4) || value["provider"] != "codex" || value["model"] != "m1" || value["effort"] != "high" {
		t.Fatalf("profile tune body %+v", body)
	}

	// Options may also precede the name; omitted model/effort stay absent.
	got, calls = exchange(t, "", strings.Fields("profile tune p --revision 4 dev --agent codex"), reply)
	body = bodyObject(t, calls[0].body)
	value, _ = body["value"].(map[string]any)
	if got.code != 0 || body["name"] != "dev" || value["provider"] != "codex" || value["model"] != nil || value["effort"] != nil {
		t.Fatalf("profile tune minimal %+v %+v", got, body)
	}

	for _, args := range []string{
		"profile tune p dev --agent codex",
		"profile tune p dev --revision 0 --agent codex",
		"profile tune p dev --revision x --agent codex",
		"profile tune p dev --revision 4",
		"profile tune p dev --revision 4 --agent ../bad",
		"profile tune p dev --revision 4 --agent codex --model ' '",
		"profile tune p dev --revision 4 --agent codex --effort ../bad",
		"profile tune p dev extra --revision 4 --agent codex",
		"profile tune p dev --revision 4 --agent codex --unknown x",
		"profile tune ../bad dev --revision 4 --agent codex",
	} {
		got, calls := exchange(t, "", strings.Fields(args))
		if got.code == 0 || got.out != "" || got.diag == "" || len(calls) != 0 {
			t.Fatalf("invalid profile tune %q: %+v %+v", args, got, calls)
		}
	}
}

func TestLocalExecutionHelp(t *testing.T) {
	got := invoke("", "--help")
	if got.code != 0 || got.diag != "" {
		t.Fatalf("help %+v", got)
	}
	for _, want := range []string{"work tune", "--config-version", "profile tune", "--profile", "--model", "--effort", "--inherit"} {
		if !strings.Contains(got.out, want) {
			t.Fatalf("help missing %q", want)
		}
	}
}
