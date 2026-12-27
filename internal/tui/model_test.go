package tui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestReconnectAndIgnoreOldRead(t *testing.T) {
	offline := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/api/health":
			w.Write([]byte(`{"model":"demo","long_work":false}`))
		case "/api/projects":
			w.Write([]byte(`[{"project_id":"test","title":"采购"}]`))
		case "/api/projects/test/threads/main":
			w.Write([]byte(`{"thread_id":"main"}`))
		case "/api/projects/test/file":
			w.Write([]byte(`{"content":"目标"}`))
		default:
			w.Write([]byte("[]"))
		}
	}))
	defer server.Close()
	m := New(server.URL).(*model)
	m.Update(m.refresh()())
	if m.ready || m.problem == "" {
		t.Fatal("missing connection error")
	}
	offline = false
	stale := m.refresh()()
	m.Update(m.refresh()())
	if !m.ready || m.problem != "" || m.data.longWork || m.loc.project != "test" {
		t.Fatalf("bad recovery: %+v", m.data)
	}
	m.Update(m.goTo(files)())
	m.Update(stale)
	if m.loc.page != files || m.data.goal != "" {
		t.Fatal("stale snapshot replaced active page")
	}
}

func TestAmbiguousRetryRetainsInputKey(t *testing.T) {
	received := make(chan core.Event, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e core.Event
		if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
			t.Error(err)
		}
		received <- e
		http.Error(w, "failed", 500)
	}))
	defer server.Close()
	m := New(server.URL).(*model)
	m.loc.project = "project"
	m.input.SetValue("确认收货")
	cmd := m.event(false)
	if m.event(false) != nil {
		t.Fatal("allowed simultaneous duplicate submit")
	}
	m.Update(cmd())
	first := <-received
	_, again := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m.Update(again())
	second := <-received
	if first.Key == "" || first.Key != second.Key || first.Payload["text"] != "确认收货" || first.Thread != second.Thread {
		t.Fatalf("%+v %+v", first, second)
	}
}

func TestTerminalSafetyAndResponsiveLayout(t *testing.T) {
	m := New("http://localhost").(*model)
	m.ready = true
	m.data.projects = []core.Status{{}}
	m.data.status.Title = "报价\x1b]52;c;dGVzdA==\x07"
	m.data.thread = core.Thread{ID: "main", Messages: []core.Message{{State: "delivered", Text: "\x1b[2J中文\n" + strings.Repeat("一", 100)}}}
	for _, w := range []int{36, 48, 64, 80, 104, 128} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 17})
		frame := m.View().Content
		if strings.Contains(frame, "\x1b]52") || strings.Contains(frame, "\x1b[2J") {
			t.Fatal("unsafe terminal control")
		}
		lines := strings.Split(frame, "\n")
		if len(lines) > 17 {
			t.Fatal("vertical overflow", w, len(lines))
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > w {
				t.Fatalf("overflow at %d: %q", w, line)
			}
		}
	}
}

func TestRunDetailColumns(t *testing.T) {
	exit := 2
	at := time.Date(2026, 12, 26, 17, 42, 0, 0, time.Local)
	run := core.Run{
		ID: "run-1", EventID: "ev-1", Thread: "main", Agent: "codex", Model: "gpt", Session: "sess-1", Effort: "max",
		Runtime: &core.RuntimeReceipt{
			Profile: "dev",
			Env:     []string{"A=1", "B=2"},
			Skills:  map[string]core.SkillInfo{"baton": {}},
			MCP:     map[string]string{"github": "stdio"},
		},
		ScriptID: "deploy", ScriptVersion: 2, Phase: "execute",
		ShellResult: core.ShellResult{ExitCode: &exit, Truncated: true, Stdout: "out line", Stderr: "err line"},
		Tokens:      7, UsageReported: true,
		Drafts:       []string{"artifacts/a.go", "artifacts/b.go"},
		RestoredFrom: "run-0",
		At:           at, State: "completed", Outcome: "silent", Error: "last error",
	}
	want := []string{
		at.Local().Format(time.DateTime) + "  已完成  静默",
		"",
		"执行器    codex",
		"模型      gpt",
		"会话      sess-1",
		"推理强度  max",
		"会话配置  dev",
		"环境变量  A=1, B=2",
		"Skill     baton",
		"MCP       github",
		"脚本      deploy v2  execute",
		"退出码    2",
		"输出已截断",
		"标准输出",
		"out line",
		"标准错误",
		"err line",
		"Token     7",
		"失败草稿  artifacts/a.go、artifacts/b.go",
		"若此事件仍失败，核实外部操作后可从最新记录按 y 重试。",
		"草稿来源  run-0",
		"运行      run-1",
		"事件      ev-1",
		"",
		"last error",
	}
	if got := runDetail(run, 0); got != strings.Join(want, "\n") {
		t.Fatalf("unexpected run detail:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
	for _, label := range []string{"执行器", "模型", "会话", "推理强度", "会话配置", "环境变量", "Skill", "MCP", "脚本", "退出码", "Token", "失败草稿", "草稿来源", "运行", "事件"} {
		line := ""
		for _, candidate := range want {
			if strings.HasPrefix(candidate, label) && len(candidate) > len(label) && candidate[len(label)] == ' ' {
				line = candidate
				break
			}
		}
		if line == "" {
			t.Fatalf("missing field %q", label)
		}
		valueStart := strings.TrimPrefix(line, label)
		if !strings.HasPrefix(valueStart, "  ") {
			t.Fatalf("%q missing two-space gap: %q", label, line)
		}
		spaces := len(valueStart) - len(strings.TrimLeft(valueStart, " "))
		if col := ansi.StringWidth(label) + spaces; col != 10 {
			t.Fatalf("%q value starts at display column %d, want 11", label, col+1)
		}
	}
}

func TestRunDetailDefaults(t *testing.T) {
	at := time.Date(2026, 12, 26, 17, 42, 0, 0, time.Local)
	run := core.Run{
		ID: "run-2", EventID: "ev-2", Model: "demo",
		Runtime: &core.RuntimeReceipt{},
		At:      at, State: "failed",
	}
	got := runDetail(run, 0)
	for _, hidden := range []string{"执行器", "会话", "推理强度", "会话配置", "环境变量", "Skill", "MCP", "脚本", "退出码", "输出已截断", "标准输出", "标准错误", "Token", "失败草稿", "草稿来源"} {
		if strings.Contains(got, hidden) {
			t.Fatalf("unexpected %q in default detail:\n%s", hidden, got)
		}
	}
	want := strings.Join([]string{
		at.Local().Format(time.DateTime) + "  失败  ",
		"",
		"模型      demo",
		"运行      run-2",
		"事件      ev-2",
		"",
		"",
	}, "\n")
	if got != want {
		t.Fatalf("unexpected default detail:\n%q\nwant:\n%q", got, want)
	}
	if !strings.Contains(runDetail(core.Run{Model: "codex", Agent: "codex"}, 0), "执行器    codex") ||
		strings.Contains(runDetail(core.Run{Model: "codex", Agent: "codex"}, 0), "模型") {
		t.Fatal("same agent and model should render only 执行器")
	}
	external := core.Run{Model: "demo", External: true}
	if !strings.Contains(runDetail(external, 0), "Token     无记录") {
		t.Fatal("missing external token placeholder")
	}
}

func TestRunDetailKeepsLongValue(t *testing.T) {
	long := strings.Repeat("中文value", 20)
	got := runDetail(core.Run{Model: long}, 0)
	if !strings.Contains(got, "模型      "+long) {
		t.Fatalf("long value was truncated:\n%s", got)
	}
}

func TestStructuredChoices(t *testing.T) {
	single := core.Item{ID: "s", Type: "single"}
	v := answerValue{single: "goods", text: "discard previous free text"}
	if c := v.choice(single); c.Text != "" || len(c.Selected) != 1 || c.Selected[0] != "goods" {
		t.Fatal(c)
	}
	v.single = custom
	if c := v.choice(single); len(c.Selected) != 0 || c.Text == "" {
		t.Fatal(c)
	}
	v.multiple = []string{"one", "two"}
	if c := v.choice(core.Item{ID: "m", Type: "multiple"}); len(c.Selected) != 2 || c.Text == "" {
		t.Fatal(c)
	}
}

func TestNoInstanceFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cli/api/health" {
			t.Errorf("unexpected request to %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/api/health", http.StatusFound)
	}))
	defer server.Close()
	m := New(server.URL + "/cli").(*model)
	m.Update(m.refresh()())
	if m.ready || m.problem == "" {
		t.Fatal("expected an error on redirect")
	}
}
