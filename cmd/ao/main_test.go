package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type output struct {
	code      int
	out, diag string
}

// 在宿主会话中运行测试也不能继承真实 API 或运行身份。
func TestMain(m *testing.M) {
	for _, prefix := range []string{"BATON_", "AO_"} {
		for _, name := range []string{"API", "PROJECT_ID", "THREAD_ID", "RUN_ID", "EVENT_ID"} {
			os.Unsetenv(prefix + name)
		}
	}
	os.Exit(m.Run())
}

func invoke(input string, args ...string) output {
	var out, diag bytes.Buffer
	code := run(args, strings.NewReader(input), &out, &diag)
	return output{code, out.String(), diag.String()}
}

type request struct {
	method, uri, mime, body string
}

// 保存所有请求，连同顺序和次数一起检查，尤其要发现意外重发的写请求。
func exchange(t *testing.T, input string, args []string, replies ...string) (output, []request) {
	t.Helper()
	var mu sync.Mutex
	var calls []request
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		mu.Lock()
		defer mu.Unlock()
		i := len(calls)
		calls = append(calls, request{r.Method, r.RequestURI, r.Header.Get("Content-Type"), string(b)})
		if i >= len(replies) {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, replies[i])
	}))
	t.Setenv("AO_API", s.URL+"/cli/api/")
	got := invoke(input, args...)
	s.Close()
	if len(calls) != len(replies) {
		t.Fatalf("请求数 %d，预期 %d，退出码 %d，诊断 %s", len(calls), len(replies), got.code, got.diag)
	}
	return got, calls
}

func equalJSON(t *testing.T, actual, expected string) {
	t.Helper()
	decode := func(s string) any {
		dec := json.NewDecoder(strings.NewReader(s))
		dec.UseNumber()
		var v any
		if !json.Valid([]byte(s)) || dec.Decode(&v) != nil {
			t.Fatalf("无效 JSON %q", s)
		}
		return v
	}
	if !reflect.DeepEqual(decode(actual), decode(expected)) {
		t.Fatalf("请求 %s，预期 %s", actual, expected)
	}
}

func TestRoutes(t *testing.T) {
	const p = "/projects/demo"
	for _, tc := range []struct{ args, method, path, body string }{
		{"health", "GET", "/health", ""},
		{"agents", "GET", "/agents", ""},
		{"models", "GET", "/agents/models", ""},
		{"models codebuddy", "GET", "/agents/models?provider=codebuddy", ""},
		{"quota", "GET", "/agents/quota", ""},
		{"quota codex", "GET", "/agents/quota?provider=codex", ""},
		{"skill show", "GET", "/skill", ""},
		{"api GET /projects", "GET", "/projects", ""},
		{"project list", "GET", "/projects", ""},
		{"project create demo --title 报告 --goal 整理 --agent codex --timezone Asia/Shanghai", "POST", "/projects",
			`{"project_id":"demo","title":"报告","goal":"整理","agent":"codex","timezone":"Asia/Shanghai"}`},
		{"project agent demo claude", "PUT", p + "/agent", `{"agent":"claude"}`},
		{"project status demo", "GET", p + "/status", ""},
		{"project pause demo", "POST", p + "/pause", ""},
		{"project resume demo", "POST", p + "/resume", ""},
		{"project activate demo --source-stopped", "POST", p + "/activate", `{"source_stopped":true}`},
		{"event list demo", "GET", p + "/events", ""},
		{"event get demo e", "GET", p + "/events/e", ""},
		{"event send demo -", "POST", p + "/events", `{"type":"user.message","payload":{"text":"你好"}}`},
		{"event retry demo e", "POST", p + "/events/e/retry", ""},
		{"thread get demo main", "GET", p + "/threads/main", ""},
		{"question list demo", "GET", p + "/questions", ""},
		{"question list demo --state open", "GET", p + "/questions?state=open", ""},
		{"question list demo --state answered", "GET", p + "/questions?state=answered", ""},
		{"question get demo q", "GET", p + "/questions/q", ""},
		{"question answer demo q -", "POST", p + "/questions/q/answer",
			`{"question_id":"q","question_rev":2,"answers":[{"id":"basis","selected":["goods"]}]}`},
		{"question dismiss demo q --reason 已完成", "POST", p + "/questions/q/dismiss", `{"reason":"已完成"}`},
		{"file list demo", "GET", p + "/files", ""},
		{"file get demo artifacts/a&b.txt", "GET", p + "/file?path=artifacts%2Fa%26b.txt", ""},
		{"memory get demo note.md", "GET", p + "/memories/note.md", ""},
		{"memory patch demo note.md -", "PATCH", p + "/memories/note.md", `{"content":"整理","expected_revision":7}`},
		{"memory delete demo note.md --revision 8", "DELETE", p + "/memories/note.md?expected_revision=8", ""},
		{"script list demo", "GET", p + "/scripts", ""},
		{"script get demo daily", "GET", p + "/scripts/daily", ""},
		{"script versions demo daily", "GET", p + "/scripts/daily/versions", ""},
		{"script version demo daily 3", "GET", p + "/scripts/daily/versions/3", ""},
		{"script disable demo daily --version 2", "DELETE", p + "/scripts/daily?version=2", ""},
		{"timer list demo", "GET", p + "/timers", ""},
		{"timer add demo am --script daily --daily 09:30", "POST", p + "/timers",
			`{"key":"am","thread_id":"main","instruction":"daily","script_id":"daily","daily":"09:30"}`},
		{"timer add demo am --script daily --at 2099-01-01T00:00:00Z --every 60 --thread other --instruction 汇报", "POST", p + "/timers",
			`{"key":"am","thread_id":"other","instruction":"汇报","script_id":"daily","due_at":"2099-01-01T00:00:00Z","every_seconds":60}`},
		{"timer add demo once --at 2099-01-01T00:00:00Z --instruction 跟进", "POST", p + "/timers",
			`{"key":"once","thread_id":"main","instruction":"跟进","due_at":"2099-01-01T00:00:00Z"}`},
		{"timer replace demo am -", "PATCH", p + "/timers/am",
			`{"key":"am","thread_id":"main","instruction":"汇报","daily":"08:00","version":2}`},
		{"timer cancel demo am --version 3", "DELETE", p + "/timers/am?version=3", ""},
		{"run list demo", "GET", p + "/runs", ""},
		{"run get demo r", "GET", p + "/runs/r", ""},
		{"run draft demo r artifacts/a.go", "GET", p + "/runs/r/draft?path=artifacts%2Fa.go", ""},
		{"work list demo", "GET", p + "/work", ""},
		{"work create demo -", "POST", p + "/work", `{"work_id":"w","thread_id":"main","goal":"写","output":"artifacts/a","max_steps":2}`},
		{"work cancel demo w", "DELETE", p + "/work/w", ""},
		{"outbox list demo", "GET", p + "/outbox", ""},
		{"operation list demo", "GET", p + "/operations", ""},
		{"operation reconcile demo op --receipt ok1", "POST", p + "/operations/op/reconcile", `{"receipt":"ok1"}`},
	} {
		t.Run(tc.args, func(t *testing.T) {
			const reply = "{\"ok\":true}\n"
			got, calls := exchange(t, tc.body, strings.Fields(tc.args), reply)
			if got != (output{0, reply, ""}) {
				t.Fatalf("结果 %+v", got)
			}
			r := calls[0]
			if r.method != tc.method || r.uri != "/cli/api"+tc.path {
				t.Fatalf("路由 %s %s，预期 %s /cli/api%s", r.method, r.uri, tc.method, tc.path)
			}
			if tc.body != "" {
				if r.mime != "application/json" {
					t.Errorf("Content-Type %q", r.mime)
				}
				equalJSON(t, r.body, tc.body)
			} else if r.body != "" {
				t.Errorf("意外的请求正文 %q", r.body)
			}
		})
	}
}

func tempInput(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "input file")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPublishAndFileInput(t *testing.T) {
	const script = "#!/bin/sh\nprintf '你好 & <>'\n"
	local := tempInput(t, script)
	for _, tc := range []struct {
		opts        []string
		input, want string
	}{
		{[]string{"--file", local, "--goal", "测试", "--retry-safe", "--timeout", "30", "--version", "3"}, "",
			`{"path":"artifacts/s.sh","goal":"测试","content":"#!/bin/sh\nprintf '你好 & <>'\n","expected_version":3,"auto_repair":true,"retry_safe":true,"timeout_seconds":30}`},
		{[]string{"--file", "-", "--repair"}, "",
			`{"path":"artifacts/s.sh","content":"","expected_version":0,"auto_repair":true,"retry_safe":false}`},
		{[]string{"--file", "-"}, "echo ok\n",
			`{"path":"artifacts/s.sh","content":"echo ok\n","expected_version":0,"auto_repair":false,"retry_safe":false}`},
		{[]string{"--goal", "生成报表", "--retry-safe"}, "",
			`{"path":"artifacts/s.sh","goal":"生成报表","auto_repair":true,"expected_version":0,"retry_safe":true}`},
		{[]string{"--goal", "生成报表", "--repair=false"}, "",
			`{"path":"artifacts/s.sh","goal":"生成报表","auto_repair":false,"expected_version":0,"retry_safe":false}`},
		{[]string{"--path", "artifacts/test.sh"}, "",
			`{"path":"artifacts/test.sh","auto_repair":false,"expected_version":0,"retry_safe":false}`},
	} {
		got, calls := exchange(t, tc.input, append([]string{"script", "put", "p", "s"}, tc.opts...), "{}")
		r := calls[0]
		if got.code != 0 || r.method != "PUT" || r.uri != "/cli/api/projects/p/scripts/s" || r.mime != "application/json" {
			t.Fatalf("发布失败 %+v %+v", got, r)
		}
		equalJSON(t, r.body, tc.want)
	}
	for _, name := range []string{local, "-"} {
		got, calls := exchange(t, script, []string{"file", "put", "p", "artifacts/x.sh", "--file", name, "--revision", "5"}, "{}")
		r := calls[0]
		if got.code != 0 || r.method != "PUT" || r.uri != "/cli/api/projects/p/file?path=artifacts%2Fx.sh" {
			t.Fatalf("写入失败 %+v %+v", got, r)
		}
		equalJSON(t, r.body, `{"expected_revision":5,"content":"#!/bin/sh\nprintf '你好 & <>'\n"}`)
	}
}

func TestScriptRun(t *testing.T) {
	const payload = `{"num":9007199254740993,"text":"带 空格"}`
	const receipt = `{"event_id":"e"}`
	for _, data := range []string{payload, "-", "@" + tempInput(t, payload)} {
		args := []string{"script", "run", "p", "s", "--data", data, "--key", "dedup", "--thread", "other"}
		got, calls := exchange(t, payload, args, receipt)
		if got != (output{0, receipt, ""}) || calls[0].method != "POST" || calls[0].uri != "/cli/api/projects/p/events" {
			t.Fatalf("运行 %+v %+v", got, calls)
		}
		equalJSON(t, calls[0].body, `{"type":"script.run","script_id":"s","thread_id":"other","source":"ao","source_event_id":"dedup","payload":`+payload+`}`)
	}
	var last string
	for range 2 {
		_, calls := exchange(t, "", strings.Fields("script run p s"), receipt)
		var b map[string]any
		if err := json.Unmarshal([]byte(calls[0].body), &b); err != nil {
			t.Fatal(err)
		}
		key, _ := b["source_event_id"].(string)
		if !idPattern.MatchString(key) || key == last {
			t.Fatalf("自动键无效或重复 %q", key)
		}
		last = key
		delete(b, "source_event_id")
		other, _ := json.Marshal(b)
		equalJSON(t, string(other), `{"type":"script.run","script_id":"s","thread_id":"main","source":"ao","payload":{}}`)
	}
}

func TestWaitSuccess(t *testing.T) {
	const receipt = `{"event_id":"ev-1"}`
	const consumed = `{"state":"consumed","last_run_id":"run-2"}`
	const result = `{"run_id":"run-2","exit_code":0,"stdout":"你好\n\u0000end","stderr":"private","extra":1}`
	got, calls := exchange(t, "", strings.Fields("script run demo s --wait"), receipt,
		`{"state":"pending"}`, `{"state":"claimed","last_run_id":"old"}`, consumed, result)
	if got != (output{0, result, ""}) {
		t.Fatalf("等待返回 %+v", got)
	}
	const p = "/cli/api/projects/demo"
	for i, want := range []string{"/events", "/events/ev-1", "/events/ev-1", "/events/ev-1", "/runs/run-2"} {
		method := "GET"
		if i == 0 {
			method = "POST"
		}
		if calls[i].uri != p+want || calls[i].method != method {
			t.Fatalf("第 %d 次请求 %+v", i+1, calls[i])
		}
	}
	got, _ = exchange(t, "", strings.Fields("script run demo s --stdout"), receipt, consumed, result)
	if got != (output{0, "你好\n\x00end", ""}) {
		t.Fatalf("原始输出 %+v", got)
	}
	got, calls = exchange(t, "", strings.Fields("event wait demo ev-1"), consumed, result)
	if got != (output{0, result, ""}) || calls[0].method != "GET" || calls[1].method != "GET" {
		t.Fatalf("继续等待 %+v %+v", got, calls)
	}
}

func TestWaitErrors(t *testing.T) {
	for _, tc := range []struct {
		reason  string
		replies []string
	}{
		{"waiting_human", []string{`{"state":"waiting_human","last_run_id":"r"}`}},
		{"异常退出", []string{`{"state":"failed","error":"异常退出","last_run_id":"r","payload":"private"}`}},
		{"suppressed", []string{`{"state":"suppressed"}`}},
		{"截断", []string{`{"state":"consumed","last_run_id":"r"}`, `{"exit_code":0,"stdout":"private","truncated":true}`}},
		{"last_run_id", []string{`{"state":"consumed"}`}},
		{"未知", []string{`{"state":"other"}`}},
		{"exit_code=7", []string{`{"state":"consumed","last_run_id":"r"}`, `{"exit_code":7,"stderr":"private","stdout":"private"}`}},
		{"运行 r 失败", []string{`{"state":"consumed","last_run_id":"r"}`, `{"state":"failed","error":"secret=private"}`}},
		{"JSON", []string{`{"state":"consumed","last_run_id":"r"}`, "null"}},
		{"JSON", []string{"invalid private"}},
	} {
		replies := append([]string{`{"event_id":"e"}`}, tc.replies...)
		got, calls := exchange(t, "", strings.Fields("script run p s --stdout"), replies...)
		if got.code == 0 || got.out != "" || !strings.Contains(got.diag, tc.reason) || strings.Contains(got.diag, "private") {
			t.Fatalf("%s %+v", tc.reason, got)
		}
		for _, r := range calls[1:] {
			if r.method != "GET" {
				t.Fatalf("等待重发了请求 %+v", r)
			}
		}
	}
	got, _ := exchange(t, "", strings.Fields("script run p s --wait"), "{}")
	if got.code == 0 || !strings.Contains(got.diag, "event_id") {
		t.Fatalf("缺失事件 ID %+v", got)
	}
}

func TestWaitTimeout(t *testing.T) {
	var posts atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			io.WriteString(w, `{"event_id":"slow"}`)
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("请求未随等待超时而取消")
		}
	}))
	defer s.Close()
	t.Setenv("AO_API", s.URL)
	got := invoke("", "script", "run", "p", "s", "--wait", "--timeout", "1")
	if posts.Load() != 1 || got.code == 0 || got.out != "" || !strings.Contains(got.diag, "超时") || !strings.Contains(got.diag, "slow") {
		t.Fatalf("投递 %d 次，结果 %+v", posts.Load(), got)
	}
}

func TestAPIAndZIP(t *testing.T) {
	const data = " \n{\"x\": 1}  "
	for _, v := range []string{data, "-", "@" + tempInput(t, data)} {
		got, calls := exchange(t, data, []string{"api", "PATCH", "/example?a=b", v}, "{}")
		want := request{"PATCH", "/cli/api/example?a=b", "application/json", data}
		if got.code != 0 || calls[0] != want {
			t.Fatalf("直通 %+v %+v", got, calls)
		}
	}
	const zip = "PK\x03\x04\x00\xff\n\r\x80"
	name := tempInput(t, zip)
	for _, args := range [][]string{
		{"api", "POST", "/imports", "-"}, {"api", "POST", "/imports", "@" + name},
		{"project", "import", "-"}, {"project", "import", name},
	} {
		got, calls := exchange(t, zip, args, "{}")
		if calls[0] != (request{"POST", "/cli/api/imports", "application/zip", zip}) || got != (output{0, "{}", ""}) {
			t.Fatalf("ZIP 导入 %+v %+v", got, calls)
		}
	}
	for _, args := range [][]string{{"project", "export", "p"}, {"api", "POST", "/projects/p/export"}} {
		got, calls := exchange(t, "", args, zip)
		if calls[0] != (request{"POST", "/cli/api/projects/p/export", "", ""}) || got != (output{0, zip, ""}) {
			t.Fatalf("ZIP 导出 %+v %+v", got, calls)
		}
	}
}

func TestErrorsAndRedirects(t *testing.T) {
	var reached, requests atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
	}))
	defer other.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/custom/conflict":
			w.WriteHeader(409)
			io.WriteString(w, `{"error":"版本冲突","token":"private","content":"private"}`)
		case "/custom/rejected":
			w.WriteHeader(400)
			io.WriteString(w, `{"error":"token=private"}`)
		case "/custom/temp":
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
		case "/custom/see":
			http.Redirect(w, r, other.URL, http.StatusSeeOther)
		default:
			t.Errorf("未知地址 %s", r.URL.Path)
		}
	}))
	defer s.Close()
	t.Setenv("AO_API", other.URL)
	for _, tc := range []struct{ method, path, message string }{
		{"POST", "/conflict", "HTTP 409，版本冲突"}, {"PATCH", "/rejected", "HTTP 400"},
		{"PUT", "/temp", "HTTP 307"}, {"GET", "/temp", "HTTP 307"}, {"POST", "/see", "HTTP 303"},
	} {
		args := []string{"--api", s.URL + "/custom", "api", tc.method, tc.path + "?token=private"}
		if tc.method != "GET" {
			args = append(args, `{"secret":"private"}`)
		}
		got := invoke("", args...)
		if got.code == 0 || got.out != "" || !strings.Contains(got.diag, tc.message) || strings.Contains(got.diag, "private") {
			t.Fatalf("错误处理 %+v", got)
		}
	}
	if reached.Load() != 0 || requests.Load() != 5 {
		t.Fatalf("重定向或重放，共 %d 次，跨站 %d 次", requests.Load(), reached.Load())
	}
	s.Close()
	got := invoke("", "--api", s.URL, "api", "GET", "/failure?token=private")
	if got.code == 0 || got.out != "" || got.diag == "" || strings.Contains(got.diag, "private") {
		t.Fatalf("网络错误 %+v", got)
	}
}

func TestDisconnectAfterWrite(t *testing.T) {
	var posts atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	defer s.Close()
	t.Setenv("AO_API", s.URL)
	got := invoke("", "script", "run", "p", "s", "--key", "once", "--wait")
	if posts.Load() != 1 || got.code == 0 || got.out != "" || got.diag == "" {
		t.Fatalf("断开后写入 %d 次，结果 %+v", posts.Load(), got)
	}
}

func TestUsageDoesNotSend(t *testing.T) {
	for _, args := range []string{
		"", "missing", "project list extra", "project activate p", "event retry p ../id",
		"file put p goal.md --file -", "script disable p s", "timer cancel p k --version -1",
		"file put p goal.md --file - --revision 0", "memory delete p k --revision 0",
		"script disable p s --version 0", "timer cancel p k --version 0",
		"script put p s --timeout 86401", "script run p s --thread ../bad",
		"timer add p k --script s --at 2099-01-01T00:00:00Z --every 31536001",
		"script put p s --timeout private", "script put p s --version -1",
		"script run p s --data {private", "script run p s --wait --timeout 0",
		"script run p s --data []", "script run p s --data null",
		"timer add p k --daily 09:30", "timer add p k --script s --daily 25:00",
		"timer add p k --script s --daily 09:30 --at 2099-01-01T00:00:00Z",
		"timer add p k --script s --at 2099-01-01T00:00:00Z --every 59",
		"timer add p k --script s --daily 09:30 --every 60", "timer add p k --script s --at bad",
		"api POST /events invalid", "api GET //other", "api GET /%2e%2e/escape", "api GET http://host/",
		"--api bad://private health", "api POST /imports {}",
	} {
		got, _ := exchange(t, "", strings.Fields(args))
		if got.code == 0 || got.out != "" || got.diag == "" || strings.Contains(got.diag, "private") {
			t.Fatalf("无效参数 %q 结果 %+v", args, got)
		}
	}
	for _, input := range []string{"\xff", strings.Repeat("a", fileLimit+1)} {
		got, _ := exchange(t, input, strings.Fields("file put p goal.md --file - --revision 1"))
		if got.code == 0 || !strings.Contains(got.diag, "UTF-8") {
			t.Fatalf("文本校验 %+v", got)
		}
	}
	got, _ := exchange(t, "", []string{"script", "put", "--help"})
	if got.code != 0 || !strings.Contains(got.out, "script run") || got.diag != "" {
		t.Fatal("中文帮助缺失")
	}
}
