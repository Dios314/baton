package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPISelection(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.URL.Path)
	}))
	defer s.Close()
	t.Setenv("AO_API", s.URL+"/old")
	t.Setenv("BATON_API", s.URL+"/new")
	if got := invoke("", "health"); got != (output{0, "/new/health", ""}) {
		t.Fatal(got)
	}
	if got := invoke("", "--api", s.URL+"/flag", "health"); got != (output{0, "/flag/health", ""}) {
		t.Fatal(got)
	}
	t.Setenv("BATON_API", "")
	if got := invoke("", "health"); got != (output{0, "/old/health", ""}) {
		t.Fatal(got)
	}
}

func setSession(t *testing.T, prefix, project, thread, run string) {
	t.Helper()
	t.Setenv(prefix+"PROJECT_ID", project)
	t.Setenv(prefix+"THREAD_ID", thread)
	t.Setenv(prefix+"RUN_ID", run)
}

func TestSessionContext(t *testing.T) {
	setSession(t, "AO_", "old", "old-t", "old-r")
	got, calls := exchange(t, "", []string{"context"}, "{}")
	if got.code != 0 || calls[0].uri != "/cli/api/projects/old/context?run_id=old-r&thread=old-t" {
		t.Fatal(got, calls)
	}
	setSession(t, "BATON_", "p", "reports", "r")
	for args, want := range map[string]string{
		"context":                            "p/context?run_id=r&thread=reports",
		"context p":                          "p/context?run_id=r&thread=reports",
		"context --thread reports":           "p/context?run_id=r&thread=reports",
		"context --thread other":             "p/context?thread=other",
		"context --run another":              "p/context?run_id=another",
		"context old":                        "old/context",
		"context old --thread items --run x": "old/context?run_id=x&thread=items",
	} {
		got, calls := exchange(t, "", strings.Fields(args), "{}")
		if got.code != 0 || calls[0].method != "GET" || calls[0].uri != "/cli/api/projects/"+want {
			t.Fatal(args, got, calls)
		}
	}
}

func TestSessionQueue(t *testing.T) {
	for _, prefix := range []string{"AO_", "BATON_"} {
		t.Run(prefix, func(t *testing.T) {
			setSession(t, prefix, "p", "reports", "r")
			for args, thread := range map[string]string{
				"script run p s":                                      "reports",
				"script run p s --thread alt":                         "alt",
				"script run other s":                                  "main",
				"timer add p k --script s --daily 12:00":              "reports",
				"timer add p k --script s --daily 12:00 --thread alt": "alt",
				"timer add other k --script s --daily 12:00":          "main",
			} {
				got, calls := exchange(t, "", strings.Fields(args), "{}")
				var body object
				if got.code != 0 || json.Unmarshal([]byte(calls[0].body), &body) != nil || body["thread_id"] != thread {
					t.Fatal(args, got, calls)
				}
			}
			for _, flag := range []string{"--wait", "--stdout"} {
				got, _ := exchange(t, "", strings.Fields("script run p s --thread another "+flag))
				if got.code == 0 || !strings.Contains(got.diag, "当前项目") {
					t.Fatal(got)
				}
			}
			for _, state := range []string{"pending", "claimed"} {
				got, calls := exchange(t, "", strings.Fields("event wait p e --stdout"), `{"state":"`+state+`"}`)
				if got.code == 0 || !strings.Contains(got.diag, state) || calls[0].method != "GET" {
					t.Fatal(got, calls)
				}
			}
			const done = `{"state":"consumed","last_run_id":"prev"}`
			const result = `{"stdout":"ok","exit_code":0}`
			got, _ := exchange(t, "", strings.Fields("event wait p done --stdout"), done, result)
			if got != (output{0, "ok", ""}) {
				t.Fatal(got)
			}
			got, _ = exchange(t, "", strings.Fields("script run other s --wait"), `{"event_id":"e"}`, done, result)
			if got != (output{0, result, ""}) {
				t.Fatal(got)
			}
		})
	}
}

func TestSessionPosts(t *testing.T) {
	setSession(t, "AO_", "old", "old-t", "old-r")
	setSession(t, "BATON_", "p", "t", "r")
	const actions = "p/runs/r/actions"
	card := `{"questions":[{"id":"why","title":"原因","required":false},{"id":"how","title":"方式","options":[{"id":"a","label":"甲"},{"id":"b","label":"乙"}]}]}`
	for _, tc := range []struct{ cmd, input, path, body string }{
		{"question ask --title 说明 --attachment goal.md --content-file -", "正文", "p/questions",
			`{"thread_id":"t","run_id":"r","questions":[{"id":"answer","title":"说明","type":"text","required":true}],"context":"正文","attachments":["goal.md"]}`},
		{"question ask p --title 类型 --option 甲 --option 乙 --multiple", "", "p/questions",
			`{"thread_id":"t","run_id":"r","questions":[{"id":"answer","title":"类型","type":"multiple","required":true,"options":[{"id":"choice-1","label":"甲"},{"id":"choice-2","label":"乙"}]}]}`},
		{"question ask --file - --key test --content 说明", card, "p/questions",
			`{"thread_id":"t","run_id":"r","key":"test","context":"说明","questions":[{"id":"why","title":"原因","type":"text","required":false},{"id":"how","title":"方式","type":"single","required":true,"options":[{"id":"a","label":"甲"},{"id":"b","label":"乙"}]}]}`},
		{"message send --file -", "结果\n", actions, `{"action":"send","message":"结果\n"}`},
		{"run silent", "", actions, `{"action":"silent"}`},
		{"work checkpoint --summary 完成一半", "", actions, `{"action":"checkpoint","summary":"完成一半"}`},
		{"work complete --file -", "完成", actions, `{"action":"complete","summary":"完成"}`},
		{"operation execute key -", `{"n":9007199254740993}`, "p/runs/r/operations", `{"key":"key","args":{"n":9007199254740993}}`},
	} {
		got, calls := exchange(t, tc.input, strings.Fields(tc.cmd), "{}")
		if got.code != 0 || calls[0].method != "POST" || calls[0].uri != "/cli/api/projects/"+tc.path {
			t.Fatal(tc.cmd, got, calls)
		}
		equalJSON(t, calls[0].body, tc.body)
	}
}

func TestExplicitSessionArgs(t *testing.T) {
	got, calls := exchange(t, "", strings.Fields("message send --project p --run r --text hello"), "{}")
	if got.code != 0 || calls[0].uri != "/cli/api/projects/p/runs/r/actions" {
		t.Fatal(got, calls)
	}
	equalJSON(t, calls[0].body, `{"action":"send","message":"hello"}`)

	card := tempInput(t, `{"questions":[{"id":"note","title":"说明"}]}`)
	got, calls = exchange(t, "", []string{"question", "ask", "p", "--thread", "t", "--file", card}, "{}")
	var body object
	if got.code != 0 || json.Unmarshal([]byte(calls[0].body), &body) != nil {
		t.Fatal(got, calls)
	}
	key, _ := body["key"].(string)
	if !idPattern.MatchString(key) || body["run_id"] != nil || body["thread_id"] != "t" {
		t.Fatal(body)
	}
}

func TestScriptEnvironmentWithoutRun(t *testing.T) {
	setSession(t, "BATON_", "p", "t", "")
	t.Setenv("BATON_EVENT_ID", "e")
	got, _ := exchange(t, "", strings.Fields("script run p s --stdout"))
	if got.code == 0 {
		t.Fatal("脚本不能等待本项目的后续事件")
	}
	got, _ = exchange(t, "", strings.Fields("event wait p e"), `{"state":"claimed"}`)
	if got.code == 0 || !strings.Contains(got.diag, "claimed") {
		t.Fatal(got)
	}
}

func TestInvalidSessionArgs(t *testing.T) {
	setSession(t, "BATON_", "p", "t", "r")
	for _, cmd := range []string{
		"question ask other --title x", "question ask --file - --title x",
		"question ask --file - --content-file -", "question ask --title x --option one",
		"question ask --title x --multiple", "question ask --run ../bad --title x",
		"question ask --title x --content y --content-file -",
		"message send --text x --file -", "message send --project other --text x",
		"run silent --text x", "work complete --text x", "work checkpoint",
		"operation execute key []", "context --thread ../bad", "question answer p q --select a --select a",
	} {
		got, _ := exchange(t, "", strings.Fields(cmd))
		if got.code == 0 {
			t.Fatal(cmd)
		}
	}
	for _, input := range []string{
		`{"questions":[]}`, `{"run_id":"another","questions":[{"id":"a","title":"A"}]}`,
		`{"questions":[{"id":"a","title":"A"},{"id":"a","title":"B"}]}`,
	} {
		got, _ := exchange(t, input, strings.Fields("question ask --file -"))
		if got.code == 0 {
			t.Fatal(input)
		}
	}
}

func TestQuickAnswer(t *testing.T) {
	const card = `{"question_id":"q","question_rev":3,"request":{"questions":[{"id":"real","type":"multiple","options":[{"id":"a"},{"id":"b"}]}]}}`
	const path = "/cli/api/projects/p/questions/q"
	got, calls := exchange(t, "", strings.Fields("question answer p q --select b --select a --text 补充"), card, "{}")
	if got.code != 0 || calls[0].method != "GET" || calls[0].uri != path || calls[1].method != "POST" || calls[1].uri != path+"/answer" {
		t.Fatal(got, calls)
	}
	equalJSON(t, calls[1].body, `{"question_id":"q","question_rev":3,"answers":[{"id":"real","selected":["b","a"],"text":"补充"}]}`)
	for _, reply := range []string{
		`{"question_id":"q","question_rev":1,"request":{"questions":[{"id":"a"},{"id":"b"}]}}`,
		strings.Replace(card, "multiple", "single", 1),
		strings.Replace(card, `"multiple"`, `"multiple","allow_other":false`, 1),
		strings.Replace(card, `"a"`, `"other"`, 1),
	} {
		got, _ := exchange(t, "", strings.Fields("question answer p q --select a --text 补充"), reply)
		if got.code == 0 {
			t.Fatal(reply)
		}
	}
}
