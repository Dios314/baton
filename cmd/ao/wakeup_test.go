package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWakeupRequests(t *testing.T) {
	setSession(t, "AO_", "old", "legacy", "old-run")
	setSession(t, "BATON_", "p", "chat", "r")
	const rules = "/projects/p/wakeups"
	const wait = "/projects/p/tasks/dev/wait"
	for _, tc := range []struct{ args, method, path, body string }{
		{"wakeup list", "GET", rules, ""},
		{"wakeup list other", "GET", "/projects/other/wakeups", ""},
		{"wakeup get report", "GET", rules + "/report", ""},
		{"wakeup history p report", "GET", rules + "/report/receipts", ""},
		{"wakeup explain report", "GET", rules + "/report/explain", ""},
		{"wakeup cancel report --revision 2", "POST", rules + "/report/cancel", `{"revision":2}`},
		{"wakeup check p report --revision 4", "POST", rules + "/report/check", `{"revision":4}`},
		{"wakeup pause report --revision 2", "POST", rules + "/report/pause", `{"revision":2}`},
		{"wakeup resume p report --revision 3", "POST", rules + "/report/resume", `{"revision":3}`},
		{"wakeup create --key k --target chat --mode repeat --cooldown 5m --max-fires 1000 --on signal --source ci --type build.completed --instruction 查收",
			"POST", rules, `{"key":"k","source_run_id":"r","target":{"kind":"chat"},"mode":"repeat","cooldown_seconds":300,"max_fires":1000,"instruction":"查收","trigger":{"kind":"on","event":"signal","source":"ci","signal_type":"build.completed"}}`},
		{"wakeup update k --revision 2 --target script:s --mode edge --until-file artifacts/r.json --state changed --next --instruction 复查",
			"PUT", rules + "/k", `{"key":"k","revision":2,"source_run_id":"r","target":{"kind":"script","script_id":"s"},"mode":"edge","instruction":"复查","trigger":{"kind":"until","condition":{"type":"file","path":"artifacts/r.json","all":"changed"},"match":"next"}}`},
		{"wakeup create other --key k --target script:s --on file.changed --path artifacts/r.json --instruction 复查",
			"POST", "/projects/other/wakeups", `{"key":"k","target":{"kind":"script","script_id":"s"},"mode":"once","instruction":"复查","trigger":{"kind":"on","event":"file.changed","path":"artifacts/r.json"}}`},
		{"wakeup create --key k --target chat --until-check ready --interval 5m --instruction 复查",
			"POST", rules, `{"key":"k","source_run_id":"r","target":{"kind":"chat"},"mode":"once","instruction":"复查","trigger":{"kind":"until","condition":{"type":"check","check_id":"ready","interval_seconds":300}}}`},
		{"task wait dev --until-check ready --instruction 复查",
			"POST", wait, `{"run_id":"r","trigger":{"kind":"until","condition":{"type":"check","check_id":"ready","interval_seconds":60}},"instruction":"复查"}`},
		{"task wait dev --on signal --source ci --type build.completed --instruction 复查",
			"POST", wait, `{"run_id":"r","trigger":{"kind":"on","event":"signal","source":"ci","signal_type":"build.completed"},"instruction":"复查"}`},
		{"task wait dev --on file.deleted --path work/r --instruction 复查",
			"POST", wait, `{"run_id":"r","trigger":{"kind":"on","event":"file.deleted","path":"work/r"},"instruction":"复查"}`},
		{"task wait dev --until-file work/r --state exists --next --instruction 复查",
			"POST", wait, `{"run_id":"r","trigger":{"kind":"until","condition":{"type":"file","path":"work/r","all":"exists"},"match":"next"},"instruction":"复查"}`},
		{"wakeup create --key report --target chat --until-tasks a,b --state done --wake-on-blocked --next --expires-in 3h --on-timeout wake --instruction 汇报",
			"POST", rules, `{"key":"report","source_run_id":"r","target":{"kind":"chat"},"mode":"once","instruction":"汇报","trigger":{"kind":"until","condition":{"type":"tasks","ids":["a","b"],"all":"done","wake_on_blocked":true},"match":"next"},"expires_in_seconds":10800,"on_timeout":"wake"}`},
		{"wakeup create other --key k --target chat --thread report --after 3m --instruction 复核",
			"POST", "/projects/other/wakeups", `{"key":"k","thread_id":"report","target":{"kind":"chat"},"mode":"once","instruction":"复核","trigger":{"kind":"at","after_seconds":180}}`},
		{"wakeup create p --key k --target script:verify --at 2030-01-01T08:00:00+08:00 --instruction 验收",
			"POST", rules, `{"key":"k","source_run_id":"r","target":{"kind":"script","script_id":"verify"},"mode":"once","instruction":"验收","trigger":{"kind":"at","at":"2030-01-01T08:00:00+08:00"}}`},
		{"wakeup update p k --revision 2147483649 --target script:verify --on task.done --task-id dev --on-timeout end --instruction 验收",
			"PUT", rules + "/k", `{"key":"k","revision":2147483649,"source_run_id":"r","target":{"kind":"script","script_id":"verify"},"mode":"once","instruction":"验收","trigger":{"kind":"on","event":"task.done","task_id":"dev"},"on_timeout":"end"}`},
		{"wakeup create --key k --target chat --on script.failed --script-id verify --expires-at 2030-01-01T00:00:00Z --instruction 复查",
			"POST", rules, `{"key":"k","target":{"kind":"chat"},"source_run_id":"r","mode":"once","instruction":"复查","trigger":{"kind":"on","event":"script.failed","script_id":"verify"},"expires_at":"2030-01-01T00:00:00Z"}`},
		{"task wait dev --run-script verify --expires-in 20m --on-timeout block --instruction 验收",
			"POST", wait, `{"run_id":"r","run_script":"verify","expires_in_seconds":1200,"on_timeout":"block","instruction":"验收"}`},
		{"task wait other dev --run rx --until-script-event ev-1 --state terminal --instruction 复查",
			"POST", "/projects/other/tasks/dev/wait", `{"run_id":"rx","trigger":{"kind":"until","condition":{"type":"script_event","event_id":"ev-1","all":"terminal"}},"instruction":"复查"}`},
		{"task wait dev --on task.blocked --on-timeout wake --instruction 核实 --project p",
			"POST", wait, `{"run_id":"r","trigger":{"kind":"on","event":"task.blocked"},"instruction":"核实","on_timeout":"wake"}`},
	} {
		t.Run(tc.args, func(t *testing.T) {
			reply := `{"ok":true}`
			if tc.path == rules && tc.method == "GET" || strings.HasSuffix(tc.path, "/receipts") {
				reply = "[]"
			}
			got, calls := exchange(t, "", strings.Fields(tc.args), reply)
			r := calls[0]
			if got != (output{0, reply, ""}) || r.method != tc.method || r.uri != "/cli/api"+tc.path {
				t.Fatal(got, r)
			}
			if tc.body == "" {
				if r.body != "" || r.mime != "" {
					t.Fatal(r)
				}
			} else {
				if r.mime != "application/json" {
					t.Fatal(r)
				}
				equalJSON(t, r.body, tc.body)
			}
		})
	}
}

func TestWakeupRevisionLookup(t *testing.T) {
	args := strings.Fields("wakeup check p k")
	for _, bad := range []string{`{"key":"x","revision":2}`, `{"key":"k","revision":0}`, `{}`, `null`} {
		got, calls := exchange(t, "", args, bad)
		if got.code != 1 || got.out != "" || calls[0].method != "GET" {
			t.Fatal(got, calls)
		}
	}
	for _, action := range []string{"check", "pause", "resume"} {
		args := []string{"wakeup", action, "p", "k"}
		got, calls := exchange(t, "", args, `{"key":"k","revision":3}`, `{"key":"k"}`)
		path := "/cli/api/projects/p/wakeups/k"
		if got != (output{0, `{"key":"k"}`, ""}) || calls[0] != (request{"GET", path, "", ""}) ||
			calls[1].method != "POST" || calls[1].uri != path+"/"+action {
			t.Fatal(got, calls)
		}
		equalJSON(t, calls[1].body, `{"revision":3}`)
	}
}

func TestWakeupConflictStopsAfterOneWrite(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/projects/p/wakeups/k/cancel" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":"version conflict"}`)
	}))
	defer server.Close()
	got := invoke("", "--api", server.URL, "wakeup", "cancel", "p", "k", "--revision", "1")
	if calls.Load() != 1 || got.code != 1 || got.out != "" || !strings.Contains(got.diag, "409") {
		t.Fatal(got, calls.Load())
	}
}

func TestWakeupSessionDefaults(t *testing.T) {
	setSession(t, "AO_", "old", "chat", "legacy")
	got, calls := exchange(t, "", strings.Fields("task wait t --instruction x --run-script verify"), `{}`)
	if got.code != 0 || calls[0].uri != "/cli/api/projects/old/tasks/t/wait" {
		t.Fatal(got, calls)
	}
	equalJSON(t, calls[0].body, `{"run_id":"legacy","instruction":"x","run_script":"verify"}`)
	script := strings.Fields("wakeup create --target script:s --key k --after 1m --instruction x")
	got, calls = exchange(t, "", script, `{}`)
	if got.code != 0 || !strings.Contains(calls[0].body, `"source_run_id":"legacy"`) {
		t.Fatal(got, calls)
	}
	t.Setenv("BATON_PROJECT_ID", "p")
	got, calls = exchange(t, "", script, `{}`)
	if got.code != 0 || strings.Contains(calls[0].body, "source_run_id") {
		t.Fatal(got, calls)
	}
	for _, args := range []string{
		"task wait t --instruction x --run-script verify",
		"wakeup create --target chat --key k --after 1m --instruction x",
	} {
		got, _ := exchange(t, "", strings.Fields(args))
		if got.code != 2 {
			t.Fatalf("unexpected session fallback for %s: %+v", args, got)
		}
	}
}

func TestWakeupUsageBeforeRequest(t *testing.T) {
	setSession(t, "BATON_", "p", "chat", "r")
	const create = "wakeup create --key k --target chat --instruction 复查 "
	const wait = "task wait t --instruction 验收 "
	for _, args := range []string{
		"wakeup", "wakeup list p extra", "wakeup get ../k", "wakeup history", "wakeup check k --revision -1",
		"wakeup cancel k --revision 0", "wakeup update k --target chat --after 1m --instruction x",
		"wakeup create --key k --target task --after 1m --instruction x", "wakeup create --key k --target chat --after 3m",
		"wakeup create other --key k --target chat --after 3m --instruction x",
		"wakeup create --key k --target script:s --after 1m --instruction x --on-timeout wake",
		create + "--mode repeat --after 1m", create + "--mode edge --on task.done", create + "--mode typo --on task.done",
		create + "--max-fires 2 --on task.done", create + "--mode repeat --max-fires 1001 --on task.done",
		create + "--mode repeat --max-fires 0 --on task.done", create + "--mode repeat --cooldown 3ms --on task.done",
		create + "--on signal", create + "--on signal --source ci", create + "--on signal --source ci --type ok --task-id t",
		create + "--on task.done --source ci", create + "--on signal --source ci --type ok --path work/a",
		create + "--on file.changed", create + "--on file.deleted --path ../r", create + "--on task.done --path work/r",
		create + "--until-file work/r", create + "--until-file work/r --state bad", create + "--until-file ../r --state changed",
		create + "--until-check ../r", create + "--until-check s --interval 4s", create + "--until-check s --interval 86401s",
		create + "--until-check s --interval 5.5s", create + "--until-check s --state done", create + "--after 5m --interval 1m",
		wait + "--until-check s --mode repeat", wait + "--on task.done --cooldown 5m", wait + "--until-check s --max-fires 2",
		wait + "--run-script s --until-check s", wait + "--until-check s --on file.changed --path work/r",
		create, create + "--after 500ms", create + "--after -3s", create + "--at bad", create + "--expires-in 0s --after 3s",
		create + "--after 1s --at 2030-01-01T00:00:00Z", create + "--after 1m --on task.done",
		create + "--on task.done --expires-in 1h --expires-at 2030-01-01T00:00:00Z",
		create + "--on task.failed", create + "--on script.failed --task-id t", create + "--on task.done --script-id s",
		create + "--on task.cancelled --next", create + "--after 3s --state done", create + "--after 1m --task-id x",
		create + "--until-tasks a,,b", create + "--until-tasks a,a", create + "--until-tasks a --state terminal",
		create + "--until-script-event ev --wake-on-blocked", create + "--until-script-event ev --state done",
		wait + "--run-script v --after 3s", wait + "--run-script ../v", wait + "--run-script v --next",
		wait + "--run-script v --on-timeout end", wait + "--until-tasks t", wait + "--until-tasks a --wake-on-blocked",
		wait + "--after 1m --run=", wait + "--after 1m --version 1", "task wait other t --instruction x --run-script v",
	} {
		t.Run(args, func(t *testing.T) {
			got, _ := exchange(t, "", strings.Fields(args))
			if got.code != 2 || got.out != "" || got.diag == "" {
				t.Fatal(got)
			}
		})
	}
}

func TestWakeupHelp(t *testing.T) {
	got := invoke("", "wakeup", "--help")
	for _, word := range []string{"wakeup create", "wakeup update", "task wait", "--run-script", "--until-script-event", "--wake-on-blocked", "--revision", "wakeup pause|resume", "--mode", "--cooldown", "--max-fires", "--until-file", "--until-check", "--interval", "--path", "--on signal", "--source", "--type"} {
		if got.code != 0 || !strings.Contains(got.out, word) {
			t.Fatalf("missing %s", word)
		}
	}
}
