package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func bodyObject(t *testing.T, body string) object {
	t.Helper()
	var b object
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatal(err, body)
	}
	return b
}

func TestChatSend(t *testing.T) {
	t.Setenv("BATON_PROJECT_ID", "p")
	t.Setenv("BATON_THREAD_ID", "dev")
	const reply = `{"event_id":"ev-1","state":"pending"}`
	got, calls := exchange(t, "", []string{"chat", "send", "--text", "你好"}, reply)
	if got != (output{0, reply, ""}) || len(calls) != 1 || calls[0].method != "POST" || calls[0].uri != "/cli/api/projects/p/chat" || calls[0].mime != "application/json" {
		t.Fatalf("chat send %+v %+v", got, calls)
	}
	body := bodyObject(t, calls[0].body)
	key, _ := body["key"].(string)
	if body["thread_id"] != "chat" || body["text"] != "你好" || !idPattern.MatchString(key) || body["agent"] != nil {
		t.Fatalf("chat send body %+v", body)
	}

	// Cross-project send still defaults to the fixed chat thread, and agent is omitted unless requested.
	got, calls = exchange(t, "", []string{"chat", "send", "other", "--text", "继续"}, reply)
	body = bodyObject(t, calls[0].body)
	if got.code != 0 || calls[0].uri != "/cli/api/projects/other/chat" || body["thread_id"] != "chat" || body["agent"] != nil || body["key"] == key {
		t.Fatalf("cross-project chat send %+v %+v", got, body)
	}

	// Explicit thread, agent and key are sent verbatim for idempotent retries.
	const pinned = `{"event_id":"ev-1"}`
	got, calls = exchange(t, "", []string{"chat", "send", "p", "--text", "重试", "--agent", "codex", "--thread", "alt", "--key", "retry-1"}, pinned)
	body = bodyObject(t, calls[0].body)
	if got.code != 0 || body["thread_id"] != "alt" || body["agent"] != "codex" || body["key"] != "retry-1" || body["text"] != "重试" {
		t.Fatalf("explicit chat send %+v %+v", got, body)
	}

	// --file replaces --text and supports stdin.
	got, calls = exchange(t, "来自文件\n", []string{"chat", "send", "p", "--file", "-"}, reply)
	body = bodyObject(t, calls[0].body)
	if got.code != 0 || body["text"] != "来自文件\n" || body["thread_id"] != "chat" {
		t.Fatalf("file chat send %+v %+v", got, body)
	}
	path := tempInput(t, "文件消息")
	got, calls = exchange(t, "", []string{"chat", "send", "p", "--file", path}, reply)
	if body = bodyObject(t, calls[0].body); got.code != 0 || body["text"] != "文件消息" {
		t.Fatalf("named file chat send %+v %+v", got, body)
	}
}

func TestChatHistory(t *testing.T) {
	t.Setenv("BATON_PROJECT_ID", "p")
	t.Setenv("BATON_THREAD_ID", "dev")
	for _, tc := range []struct{ args, uri string }{
		{"chat history", "/cli/api/projects/p/threads/chat"},
		{"chat history --thread dev", "/cli/api/projects/p/threads/dev"},
		{"chat history other", "/cli/api/projects/other/threads/chat"},
		{"chat history other --thread items", "/cli/api/projects/other/threads/items"},
	} {
		got, calls := exchange(t, "", strings.Fields(tc.args), `{"messages":[]}`)
		if got.code != 0 || len(calls) != 1 || calls[0].method != "GET" || calls[0].uri != tc.uri || calls[0].body != "" {
			t.Fatalf("%s: %+v %+v", tc.args, got, calls)
		}
	}
}

func TestWorkDispatchDefaultsAndIdempotency(t *testing.T) {
	setSession(t, "BATON_", "p", "chat", "run-1")
	t.Setenv("BATON_EVENT_ID", "ev-abc")
	const reply = `{"work_id":"w","state":"ready"}`
	args := strings.Fields("work dispatch --goal 整理报价 --output artifacts/report.md --contains 含税总价")
	var first string
	for range 2 {
		got, calls := exchange(t, "", args, reply)
		if got != (output{0, reply, ""}) || len(calls) != 1 || calls[0].method != "POST" || calls[0].uri != "/cli/api/projects/p/work" || calls[0].mime != "application/json" {
			t.Fatalf("dispatch %+v %+v", got, calls)
		}
		body := bodyObject(t, calls[0].body)
		id, _ := body["work_id"].(string)
		if id != dispatchID("ev-abc") || !idPattern.MatchString(id) || len(id) > 64 {
			t.Fatalf("derived work_id %q", id)
		}
		if body["thread_id"] != "chat" || body["goal"] != "整理报价" || body["output"] != "artifacts/report.md" || body["must_contain"] != "含税总价" || body["max_steps"] != float64(4) {
			t.Fatalf("dispatch body %+v", body)
		}
		want, _ := json.Marshal(body)
		if first == "" {
			first = string(want)
		} else if string(want) != first {
			t.Fatalf("重试派工不幂等: %s != %s", want, first)
		}
	}

	// Same project keeps the current session thread; explicit options override defaults.
	got, calls := exchange(t, "", strings.Fields("work dispatch --goal 汇总 --output artifacts/a.txt --contains OK --steps 7 --id custom-1 --thread alt"), reply)
	body := bodyObject(t, calls[0].body)
	if got.code != 0 || body["work_id"] != "custom-1" || body["thread_id"] != "alt" || body["max_steps"] != float64(7) {
		t.Fatalf("explicit dispatch %+v %+v", got, body)
	}
}

func TestWorkDispatchCrossProjectDefaults(t *testing.T) {
	setSession(t, "AO_", "old", "dev", "run-1")
	t.Setenv("AO_EVENT_ID", "ev-abc")
	const reply = `{"state":"ready"}`
	// External project defaults to chat thread and auto-generates a fresh ID each time.
	seen := map[string]bool{}
	for range 2 {
		got, calls := exchange(t, "", strings.Fields("work dispatch newproj --goal 写报告 --output artifacts/r.md --contains DONE"), reply)
		if got.code != 0 || calls[0].uri != "/cli/api/projects/newproj/work" {
			t.Fatalf("external dispatch %+v %+v", got, calls)
		}
		body := bodyObject(t, calls[0].body)
		id, _ := body["work_id"].(string)
		if body["thread_id"] != "chat" || !idPattern.MatchString(id) || id == dispatchID("ev-abc") || seen[id] {
			t.Fatalf("external defaults %+v", body)
		}
		seen[id] = true
	}
	// Same project without a session event still generates an ID instead of reusing a constant.
	t.Setenv("BATON_EVENT_ID", "")
	_, calls := exchange(t, "", strings.Fields("work dispatch mainp --goal 写报告 --output artifacts/r.md --contains DONE"), reply)
	body := bodyObject(t, calls[0].body)
	if body["work_id"] == dispatchID("") || !idPattern.MatchString(body["work_id"].(string)) || body["thread_id"] != "chat" {
		t.Fatalf("without event %+v", body)
	}
}

func TestChatAndDispatchUsage(t *testing.T) {
	setSession(t, "BATON_", "p", "dev", "run-1")
	t.Setenv("BATON_EVENT_ID", "ev-1")
	for _, args := range []string{
		"chat send", "chat send p", "chat send p --text x --file -", "chat send p --text x --file y",
		"chat send p --text x --thread ../bad", "chat send p --text '   '", "chat send --text x --unknown y",
		"chat send p --file --text x", "chat history p --thread ../bad", "chat history p extra",
		"work dispatch --goal g --output artifacts/a.md",
		"work dispatch --goal g --contains c",
		"work dispatch --output artifacts/a.md --contains c",
		"work dispatch --goal g --output goal.md --contains c",
		"work dispatch --goal g --output artifacts/sub/a.md --contains c",
		"work dispatch --goal g --output artifacts/a.md --contains c --steps 0",
		"work dispatch --goal g --output artifacts/a.md --contains c --steps 101",
		"work dispatch --goal g --output artifacts/a.md --contains c --id ../bad",
		"work dispatch --goal g --output artifacts/a.md --contains c --thread ../bad",
		"work dispatch p extra --goal g --output artifacts/a.md --contains c",
		"work dispatch --goal '  ' --output artifacts/a.md --contains c",
	} {
		got, calls := exchange(t, "", strings.Fields(args))
		if got.code == 0 || got.out != "" || got.diag == "" || len(calls) != 0 {
			t.Fatalf("无效参数 %q 结果 %+v 请求 %+v", args, got, calls)
		}
	}
	// Missing project is rejected before any request.
	t.Setenv("BATON_PROJECT_ID", "")
	for _, args := range []string{"chat send --text x", "chat history", "work dispatch --goal g --output artifacts/a.md --contains c"} {
		got, calls := exchange(t, "", strings.Fields(args))
		if got.code == 0 || got.diag == "" || len(calls) != 0 {
			t.Fatalf("缺少项目 %q 结果 %+v", args, got)
		}
	}
}
