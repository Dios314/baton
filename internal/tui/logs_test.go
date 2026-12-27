package tui

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"alwayson/internal/logbook"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	logHealth = `{"logs":true,"system_logs":true}`
	logPage   = `{"items":[
		{"seq":14,"at":"2026-12-10T10:11:12Z","project_id":"p","level":"info","kind":"task","action":"claim","state":"running","object_id":"build","run_id":"run-12","task_id":"build","event_id":"ev-1"},
		{"seq":17,"at":"2026-12-10T10:11:14Z","project_id":"p","level":"error","kind":"run","action":"finish","state":"failed","object_id":"run-12","reason":"timeout","exit_code":0}
	],"more":true,"next":17}`
	systemPage = `{"items":[{"seq":14,"level":"warn","kind":"http","action":"request","request_id":"req-1","method":"GET","route":"/api/projects/{id}/tasks","status":403,"duration_ms":11}]}`
)

type logTransport struct {
	t                      *testing.T
	health, projects, body string
	status                 int
	reads                  []string
}

func (s *logTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != "GET" {
		s.t.Fatalf("unexpected %s", r.Method)
	}
	status, body := http.StatusOK, ""
	switch r.URL.Path {
	case "/api/health":
		body = s.health
	case "/api/projects":
		body = s.projects
	case "/api/projects/p/logs", "/api/logs":
		s.reads = append(s.reads, r.URL.RequestURI())
		body, status = s.body, s.status
	default:
		s.t.Fatalf("unexpected request %s", r.URL)
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func logDashboard(t *testing.T, health string) (*model, *logTransport) {
	t.Helper()
	m := NewDashboard("http://127.0.0.1:8787").(*model)
	s := &logTransport{t: t, health: health, projects: `[{"project_id":"other"},{"project_id":"p","title":"采购 QA"}]`, body: logPage, status: 200}
	m.loc.project = "p"
	m.api.http.Transport = s
	taskPress(t, m, keyRune('r'))
	return m, s
}

func logFrame(m *model) string { return ansi.Strip(m.View().Content) }

func TestLogsCapabilities(t *testing.T) {
	m, s := logDashboard(t, `{}`)
	if strings.Contains(logFrame(m), "l 日志") || pressKey(m, keyRune('l')) != nil || len(s.reads) != 0 {
		t.Fatal("legacy dashboard opened logs")
	}
	s.health = `{"logs":true}`
	taskPress(t, m, keyRune('r'))
	pressKey(m, keyRune('?'))
	if !strings.Contains(m.detail(80), "l 查看项目日志") || strings.Contains(m.detail(80), "系统日志") {
		t.Fatal(m.detail(80))
	}
	taskPress(t, m, keySpecial(tea.KeyEscape))
	taskPress(t, m, keyRune('l'))
	if pressKey(m, keySpecial(tea.KeyTab)) != nil || strings.Contains(logFrame(m), "Tab") {
		t.Fatal("system logs available without capability")
	}
	s.health, s.projects, s.body = `{"system_logs":true}`, `[]`, systemPage
	taskPress(t, m, keySpecial(tea.KeyEscape))
	taskPress(t, m, keyRune('l'))
	if !strings.Contains(logFrame(m), "系统日志") || pressKey(m, keySpecial(tea.KeyTab)) != nil || s.reads[1] != "/api/logs" {
		t.Fatal(logFrame(m), s.reads)
	}
	m.api.base = "http://remote.invalid"
	s.health = logHealth
	taskPress(t, m, keySpecial(tea.KeyEscape))
	if pressKey(m, keyRune('l')) != nil || len(s.reads) != 2 {
		t.Fatal("opened remote logs")
	}
}

func TestLogsLayoutAndSelection(t *testing.T) {
	m, s := logDashboard(t, logHealth)
	for _, width := range []int{36, 41, 48, 63, 64, 80, 128} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
		if !strings.Contains(logFrame(m), "l 日志") {
			t.Fatal(logFrame(m))
		}
		taskPress(t, m, keyRune('l'))
		assertDashboardBounds(t, m.View().Content, width, 12)
		frame := logFrame(m)
		for _, want := range []string{"项目日志", "error", "run", "failed", "run-12", "Esc", "Tab 系统", "e 仅错误", "b 更早"} {
			if !strings.Contains(frame, want) {
				t.Fatalf("missing %s at %d\n%s", want, width, frame)
			}
		}
		pressKey(m, keySpecial(tea.KeyDown))
		pressKey(m, keySpecial(tea.KeyEnter))
		if m.detail == nil || !strings.Contains(logFrame(m), "日志详情 · #14") {
			t.Fatal(logFrame(m))
		}
		for _, want := range []string{fieldRow("运行 ID", "run-12"), fieldRow("任务 ID", "build"), fieldRow("事件 ID", "ev-1")} {
			if !strings.Contains(m.detail(width-4), want) {
				t.Fatal(m.detail(width - 4))
			}
		}
		assertDashboardBounds(t, m.View().Content, width, 12)
		pressKey(m, keySpecial(tea.KeyDown))
		if m.scroll.AtTop() {
			t.Fatal("cannot scroll")
		}
		pressKey(m, keySpecial(tea.KeyEscape))
		if m.selectedLog().Seq != 14 {
			t.Fatal("lost selection")
		}
		pressKey(m, keySpecial(tea.KeyUp))
		if m.selectedLog().Seq != 17 {
			t.Fatal("not latest first")
		}
		taskPress(t, m, keySpecial(tea.KeyEscape))
		if m.logs != nil || m.loc.project != "p" || m.loc.page != dashboard {
			t.Fatal(m.loc)
		}
	}
	if len(s.reads) != 7 || s.reads[0] != "/api/projects/p/logs" {
		t.Fatal(s.reads)
	}
}

func TestLogsScopesHistoryAndLateReads(t *testing.T) {
	m, s := logDashboard(t, logHealth)
	oldHome := m.refresh()()
	taskPress(t, m, keyRune('l'))
	m.Update(oldHome)
	if _, cmd := m.Update(poll{}); cmd == nil {
		t.Fatal("poll timer stopped")
	}
	if _, cmd := m.Update(settled{m.loc}); cmd != nil || m.loading {
		t.Fatal("unexpected poll")
	}
	s.body = strings.Replace(logPage, `],"more"`, `,{"seq":20,"kind":"event","level":"info"}],"more"`, 1)
	refresh := pressKey(m, keyRune('r'))()
	pressKey(m, keySpecial(tea.KeyDown))
	m.Update(refresh)
	m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
	if m.selectedLog().Seq != 14 {
		t.Fatal("selection changed during refresh", logFrame(m))
	}
	late := pressKey(m, keyRune('r'))()
	pressKey(m, keySpecial(tea.KeyEnter))
	m.Update(late)
	if m.detail == nil || !strings.Contains(m.detail(80), "ev-1") {
		t.Fatal("detail overwritten")
	}
	pressKey(m, keySpecial(tea.KeyEscape))
	s.body = `{"items":[{"seq":10,"kind":"event","level":"info"}]}`
	old := pressKey(m, keyRune('b'))()
	if s.reads[len(s.reads)-1] != "/api/projects/p/logs?before=14" {
		t.Fatal(s.reads)
	}
	s.body = systemPage
	taskPress(t, m, keySpecial(tea.KeyTab))
	m.Update(old)
	if m.selectedLog().RequestID != "req-1" || strings.Contains(logFrame(m), "b 更早") || pressKey(m, keyRune('b')) != nil {
		t.Fatal(logFrame(m))
	}
	pressKey(m, keySpecial(tea.KeyEnter))
	for _, want := range []string{"req-1", "GET", "/api/projects/{id}/tasks", "403", "11"} {
		if !strings.Contains(m.detail(80), want) {
			t.Fatal(m.detail(80))
		}
	}
	pressKey(m, keySpecial(tea.KeyEscape))
	s.body = `{"items":[]}`
	taskPress(t, m, keyRune('e'))
	if !strings.Contains(logFrame(m), "暂无日志") || s.reads[len(s.reads)-1] != "/api/logs?level=error" {
		t.Fatal(logFrame(m), s.reads)
	}
	s.body = `{"items":[{"seq":9,"level":"error"}],"more":true}`
	taskPress(t, m, keySpecial(tea.KeyTab))
	s.body = `{"items":[{"seq":2,"level":"error"}]}`
	taskPress(t, m, keyRune('b'))
	if s.reads[len(s.reads)-1] != "/api/projects/p/logs?before=9&level=error" || m.selectedLog().Seq != 2 {
		t.Fatal(s.reads, logFrame(m))
	}
	late = pressKey(m, keyRune('e'))()
	taskPress(t, m, keySpecial(tea.KeyEscape))
	s.body = logPage
	taskPress(t, m, keyRune('l'))
	m.Update(late)
	if m.selectedLog().Seq != 17 || m.logs.errorsOnly {
		t.Fatal(logFrame(m))
	}
}

func TestLogsRefreshKeepsScrolledSelection(t *testing.T) {
	m, s := logDashboard(t, logHealth)
	load := func(k rune, count int) {
		t.Helper()
		var page logbook.Page
		for i := 1; i <= count; i++ {
			id := strconv.Itoa(i)
			page.Items = append(page.Items, logbook.Entry{Seq: int64(i), Level: "info", Kind: "task", Action: "step-" + id, ObjectID: "task-" + id})
		}
		body, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		s.body = string(body)
		taskPress(t, m, keyRune(k))
	}
	load('l', 30)
	for range 22 {
		pressKey(m, keySpecial(tea.KeyDown))
	}
	for i, width := range []int{36, 90, 48, 100} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
		load('r', 31+i)
		if m.selectedLog().Seq != 8 || !strings.Contains(logFrame(m), "step-8") {
			t.Fatal("selected entry out of view", logFrame(m))
		}
	}
}

func TestLogsSafeMetadata(t *testing.T) {
	m, s := logDashboard(t, logHealth)
	s.body = `{"items":[{"seq":7,"kind":"run","level":"error","object_id":"x\u001b[2JPRIVATE","action":"PRIVATE\u009b2J","state":"PRIVATE\nbody","error":"PRIVATE","reason":"PRIVATE text","session":"PRIVATE","model":"/home/PRIVATE","route":"/api/logs?key=PRIVATE","stdout":"PRIVATE","event_type":"PRIVATE\u001b]52;c;x\u0007","exit_code":0}]}`
	taskPress(t, m, keyRune('l'))
	list := m.View().Content
	pressKey(m, keySpecial(tea.KeyEnter))
	detail := m.detail(80)
	if strings.Contains(list+detail, "PRIVATE") || strings.ContainsAny(detail, "\x1b\u009b\a") || !strings.Contains(detail, fieldRow("退出码", "0")) {
		t.Fatal(list, detail)
	}
	pressKey(m, keySpecial(tea.KeyEscape))
	for _, body := range []string{`{"items":[{"seq":1,"project_id":"not-p","object_id":"PRIVATE"}]}`, `{"items":[{"at":"PRIVATE"}]}`, `{"error":"PRIVATE"}`} {
		if strings.Contains(body, "error") {
			s.status = 403
		}
		s.body = body
		taskPress(t, m, keyRune('r'))
		if frame := logFrame(m); !strings.Contains(frame, "读取失败") || strings.Contains(frame, "PRIVATE") {
			t.Fatal(frame)
		}
	}
	long := strings.Repeat("a", 64)
	text := logDetail(logbook.Entry{Model: "provider/QA-v1", WakeupID: long, ReceiptID: "rc", ThreadID: "main", QuestionID: "q", ScriptID: "build", TimerID: "t", WorkID: "w"}, 32)
	assertDashboardBounds(t, text, 32, 50)
	for _, want := range []string{"\n          a", "provider/QA-v1", "唤醒 ID", "回执 ID", "线程 ID", "问题 ID", "脚本 ID", "定时 ID", "长程 ID"} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
}
