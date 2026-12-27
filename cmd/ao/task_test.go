package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Exercise the command directly so the tests do not depend on top-level
// dispatch. A request beyond the supplied replies simulates a conflict.
func taskExchange(t *testing.T, args []string, replies ...string) (string, []request, error) {
	t.Helper()
	var calls []request
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		calls = append(calls, request{r.Method, r.RequestURI, r.Header.Get("Content-Type"), string(body)})
		w.Header().Set("Content-Type", "application/json")
		if len(calls) > len(replies) {
			w.WriteHeader(http.StatusConflict)
			io.WriteString(w, `{"error":"conflict"}`)
			return
		}
		io.WriteString(w, replies[len(calls)-1])
	}))
	var out bytes.Buffer
	c := client{base: s.URL + "/cli/api", http: s.Client(), out: &out}
	err := c.taskCommand(args)
	s.Close()
	return out.String(), calls, err
}

func TestTaskRequests(t *testing.T) {
	t.Setenv("AO_PROJECT_ID", "legacy")
	t.Setenv("AO_RUN_ID", "old")
	t.Setenv("BATON_PROJECT_ID", "p")
	t.Setenv("BATON_RUN_ID", "r")
	t.Setenv("BATON_THREAD_ID", "chat")
	const p = "/projects/p/tasks"
	const other = "/projects/x/tasks"
	for _, tc := range []struct{ args, method, path, body string }{
		{"list", "GET", p, ""},
		{"list x", "GET", other, ""},
		{"ready --project x", "GET", other + "?ready=true", ""},
		{"show t", "GET", p + "/t", ""},
		{"show x t", "GET", other + "/t", ""},
		{"show t --project=x", "GET", other + "/t", ""},
		{"add --title 新建", "POST", p, `{"title":"新建","task_id":"","priority":0}`},
		{"add --title 新建 --verify check.v1", "POST", p, `{"title":"新建","task_id":"","priority":0,"verify":"check.v1"}`},
		{"add x --title 新建 --id t --thread dev --description 内容 --acceptance 验收 --priority 100 --depends a,b",
			"POST", other, `{"title":"新建","task_id":"t","thread_id":"dev","description":"内容","acceptance":"验收","priority":100,"depends_on":["a","b"]}`},
		{"update t --version 1 --priority 0 --clear-depends --project x", "PATCH", other + "/t",
			`{"version":1,"priority":0,"depends_on":[]}`},
		{"update p t --title 改名 --description= --acceptance= --depends a,b --version 3", "PATCH", p + "/t",
			`{"version":3,"title":"改名","description":"","acceptance":"","depends_on":["a","b"]}`},
		{"update t --version 3 --verify check", "PATCH", p + "/t", `{"version":3,"verify":"check"}`},
		{"update x t --version 3 --clear-verify --acceptance 完成", "PATCH", other + "/t",
			`{"version":3,"verify":"","acceptance":"完成"}`},
		{"claim", "POST", p + "/claim", `{"run_id":"r"}`},
		{"claim t --project p", "POST", p + "/claim", `{"run_id":"r","task_id":"t"}`},
		{"claim t --run rx --project x", "POST", other + "/claim", `{"run_id":"rx","task_id":"t"}`},
		{"release t", "POST", p + "/t/release", `{"run_id":"r"}`},
		{"release x t --run rx", "POST", other + "/t/release", `{"run_id":"rx"}`},
		{"complete t", "POST", p + "/t/complete", `{"run_id":"r"}`},
		{"complete t --result 通过 --run rx --project x", "POST", other + "/t/complete", `{"run_id":"rx","result":"通过"}`},
		{"complete t --version 2", "POST", p + "/t/complete", `{"version":2}`},
		{"reopen t --version 7", "POST", p + "/t/reopen", `{"version":7}`},
		{"block x t --version 5", "POST", other + "/t/block", `{"version":5}`},
		{"cancel t --version 6 --project x", "POST", other + "/t/cancel", `{"version":6}`},
	} {
		t.Run(tc.args, func(t *testing.T) {
			reply := `{"task_id":"t","version":8}`
			if tc.method == "GET" && (tc.path == p || tc.path == other || strings.HasSuffix(tc.path, "?ready=true")) {
				reply = "[" + reply + "]"
			}
			out, calls, err := taskExchange(t, strings.Fields(tc.args), reply)
			if err != nil || out != reply || len(calls) != 1 {
				t.Fatalf("out=%q calls=%+v err=%v", out, calls, err)
			}
			r := calls[0]
			if r.method != tc.method || r.uri != "/cli/api"+tc.path {
				t.Fatalf("request %+v", r)
			}
			if tc.body == "" {
				if r.body != "" || r.mime != "" {
					t.Fatalf("unexpected body %+v", r)
				}
			} else {
				if r.mime != "application/json" {
					t.Fatal(r.mime)
				}
				equalJSON(t, r.body, tc.body)
			}
		})
	}
}

func TestTaskShowVerification(t *testing.T) {
	const reply = `{"task_id":"t","verify":"check","verify_attempts":2,"verify_event_id":"ev-1","status":"waiting"}`
	got, calls := exchange(t, "", []string{"task", "show", "p", "t"}, reply)
	if got != (output{0, reply, ""}) || calls[0] != (request{"GET", "/cli/api/projects/p/tasks/t", "", ""}) {
		t.Fatal(got, calls)
	}
}

func TestTaskSessionAliases(t *testing.T) {
	t.Setenv("AO_PROJECT_ID", "old-project")
	t.Setenv("AO_RUN_ID", "old-run")
	out, calls, err := taskExchange(t, []string{"claim", "t"}, `{}`)
	if err != nil || out != "{}" || len(calls) != 1 || calls[0].uri != "/cli/api/projects/old-project/tasks/claim" {
		t.Fatalf("out=%q calls=%+v err=%v", out, calls, err)
	}
	equalJSON(t, calls[0].body, `{"task_id":"t","run_id":"old-run"}`)
	t.Setenv("BATON_PROJECT_ID", "new-project")
	_, calls, err = taskExchange(t, []string{"claim"})
	if !errors.Is(err, errUsage) || len(calls) != 0 {
		t.Fatalf("inherited run from a different project: calls=%+v err=%v", calls, err)
	}
}

func TestTaskVersionLookup(t *testing.T) {
	t.Setenv("BATON_PROJECT_ID", "p")
	const detail = `{"task_id":"t","version":4}`
	const reply = `{"task_id":"t","version":5}`
	for _, tc := range []struct{ args, run, project, method, suffix, body string }{
		{"update t --priority 50", "r", "p", "PATCH", "", `{"version":4,"priority":50}`},
		{"update t --verify check", "r", "p", "PATCH", "", `{"version":4,"verify":"check"}`},
		{"update t --clear-verify", "r", "p", "PATCH", "", `{"version":4,"verify":""}`},
		{"complete t --result 通过", "", "p", "POST", "/complete", `{"version":4,"result":"通过"}`},
		{"complete x t", "r", "x", "POST", "/complete", `{"version":4}`},
		{"complete t --project x", "r", "x", "POST", "/complete", `{"version":4}`},
		{"reopen t", "r", "p", "POST", "/reopen", `{"version":4}`},
		{"block t", "r", "p", "POST", "/block", `{"version":4}`},
		{"cancel t", "r", "p", "POST", "/cancel", `{"version":4}`},
	} {
		t.Run(tc.args, func(t *testing.T) {
			t.Setenv("BATON_RUN_ID", tc.run)
			out, calls, err := taskExchange(t, strings.Fields(tc.args), detail, reply)
			path := "/cli/api/projects/" + tc.project + "/tasks/t"
			if err != nil || out != reply || len(calls) != 2 || calls[0] != (request{"GET", path, "", ""}) ||
				calls[1].method != tc.method || calls[1].uri != path+tc.suffix || calls[1].mime != "application/json" {
				t.Fatalf("out=%q calls=%+v err=%v", out, calls, err)
			}
			equalJSON(t, calls[1].body, tc.body)
		})
	}
}

func TestTaskVersionErrors(t *testing.T) {
	args := strings.Fields("update p t --title new")
	for _, detail := range []string{`{}`, `null`, `{"version":0}`, `{"version":-1}`, `{"version":"1"}`, `{"task_id":"other","version":2}`} {
		out, calls, err := taskExchange(t, args, detail)
		if err == nil || out != "" || len(calls) != 1 || calls[0].method != "GET" {
			t.Fatalf("lookup %s: out=%q calls=%+v err=%v", detail, out, calls, err)
		}
	}
	out, calls, err := taskExchange(t, args, `{"task_id":"t","version":4}`)
	if err == nil || !strings.Contains(err.Error(), "409") || out != "" || len(calls) != 2 || calls[1].method != "PATCH" {
		t.Fatalf("conflict: out=%q calls=%+v err=%v", out, calls, err)
	}
}

func TestTaskUsageBeforeRequest(t *testing.T) {
	for _, args := range []string{
		"", "unknown", "list", "ready --project bad/id", "show p t extra", "show p ../t", "show t",
		"add p", "add p --title=", "add p --title x --priority 101", "add p --title x --priority -1",
		"add p --title x --id ../t", "add p --title x --thread bad/id", "add p --title x --clear-depends",
		"add p --title x --verify=", "add p --title x --verify ../check", "add p --title x --clear-verify",
		"add p --title x --verify " + strings.Repeat("x", 65), "show p t --verify check",
		"add p --title x --depends a,,b", "add p --title x --id t --depends t", "add p --title x --depends a,a",
		"update p t", "update p t --version 1", "update p t --priority 0 --version 0", "update p t --title=",
		"update p t --id bad", "update p t --depends a --clear-depends", "update p t --depends ../bad",
		"update p t --verify check --clear-verify", "update p t --verify=", "update p t --verify --title",
		"update p t --verify x/y", "update p t --clear-verify=false", "update p t --verify check --version 0",
		"claim --project p", "claim p t --run r", "claim --project p --run ../bad", "release p t",
		"block p t --run r", "reopen p t --version -1", "cancel p t --version x", "cancel p t --result no",
		"complete p t --run r --version 1", "complete p t --run=", "release p t --version 1",
		"list p --project x", "update p t --title new --unknown flag",
	} {
		out, calls, err := taskExchange(t, strings.Fields(args))
		if !errors.Is(err, errUsage) || out != "" || len(calls) != 0 {
			t.Fatalf("%q: out=%q calls=%+v err=%v", args, out, calls, err)
		}
	}
	t.Setenv("BATON_PROJECT_ID", "p")
	t.Setenv("BATON_RUN_ID", "r")
	for _, args := range []string{"claim --project x", "release x t", "release t --project x"} {
		_, calls, err := taskExchange(t, strings.Fields(args))
		if !errors.Is(err, errUsage) || len(calls) != 0 {
			t.Fatalf("cross-project %q: calls=%+v err=%v", args, calls, err)
		}
	}
}
