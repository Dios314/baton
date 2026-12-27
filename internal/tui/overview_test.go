package tui

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type overviewTransport struct {
	t       *testing.T
	enabled bool
	body    string
	reads   int
}

func (s *overviewTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body string
	switch r.Method + " " + r.URL.RequestURI() {
	case "GET /api/health":
		body = "{}"
		if s.enabled {
			body = `{"project_overview":true}`
		}
	case "GET /api/projects":
		body = `[{"project_id":"other","title":"其他项目"},{"project_id":"p","title":"采购 QA"}]`
	case "GET /api/projects/p/overview":
		s.reads++
		body = s.body
	default:
		s.t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestDashboardOverviewNavigation(t *testing.T) {
	s := &overviewTransport{t: t, body: `{
		"project_id":"p","title":"采购 QA","revision":17,"status":"active",
		"goal":"第一行\nEnglish 测试","agent":"codex","active_profile":"dev",
		"tasks":{"total":31,"done":22,"running":2,"ready":3,"blocked":1,"waiting":2,"todo":4},
		"open_questions":5,"armed_wakeups":6,"armed_timers":7,"pending_receipts":8,"failed_events":9,
		"env_keys":["QA_KEY","_KEY2","BAD=hidden","bad\nhidden"],"env":{"QA_KEY":"hidden"},
		"next_at":"2026-12-29T08:30:00Z","usage":{"runs":65,"reported_runs":54,"tokens":9876543210}
	}`}
	m := New("http://overview.invalid").(*model)
	m.api.http.Transport = s
	m.loc = location{"p", "main", dashboard}
	m.Update(m.refresh()())
	if !m.ready || strings.Contains(ansi.Strip(m.View().Content), "项目摘要") || pressKey(m, keyRune('o')) != nil {
		t.Fatal("legacy server", m.problem)
	}

	s.enabled = true
	taskPress(t, m, keyRune('r'))
	for _, w := range []int{36, 48, 80, 110} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 12})
		frame := m.View().Content
		assertDashboardBounds(t, frame, w, 12)
		if !strings.Contains(ansi.Strip(frame), "o 项目摘要") {
			t.Fatalf("missing overview at %d:\n%s", w, frame)
		}
	}
	if s.reads != 0 {
		t.Fatal("overview polled without request")
	}
	stale := m.refresh()()
	taskPress(t, m, keyRune('o'))
	m.Update(stale)
	if m.title != overviewTitle || m.detail == nil || s.reads != 1 || m.busy || m.loading {
		t.Fatal(m.title, m.notice, s.reads)
	}
	detail := m.detail(100)
	for _, want := range []string{
		"采购 QA", fieldRow("项目 ID", "p"), "运行中 · 版本 17", "第一行\n          English 测试",
		"codex", "dev", "共 31", "已完成 22", "执行中 2", "可领取 3", "阻塞 1", "等待中 2", "待办 4",
		"待回答 5", "唤醒 6", "定时 7", "待回执 8", "失败事件 9", "QA_KEY、_KEY2",
		"运行 65 次", "已上报 54 次", "9876543210 Token",
		time.Date(2026, 12, 29, 8, 30, 0, 0, time.UTC).Local().Format(time.DateTime),
	} {
		if !strings.Contains(detail, want) {
			t.Fatalf("missing %q in %s", want, detail)
		}
	}
	if strings.Contains(detail, "hidden") {
		t.Fatal("environment value leaked")
	}
	m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
	assertDashboardBounds(t, m.View().Content, 36, 12)
	pressKey(m, keySpecial(tea.KeyDown))
	if m.scroll.AtTop() {
		t.Fatal("overview cannot scroll")
	}
	s.body = `{"project_id":"p","goal":"更新"}`
	taskPress(t, m, keyRune('r'))
	if !strings.Contains(m.detail(32), "暂无安排") || !strings.Contains(m.detail(32), "更新") || s.reads != 2 {
		t.Fatal(m.detail(32))
	}
	taskPress(t, m, keySpecial(tea.KeyEscape))
	if m.loc.page != dashboard || m.loc.project != "p" || m.title != "" {
		t.Fatal(m.loc, m.title)
	}
	s.body = `{"project_id":"other","goal":"错误项目"}`
	taskPress(t, m, keyRune('o'))
	if m.detail != nil || !strings.Contains(m.notice, "不匹配") || m.busy {
		t.Fatal("wrong project opened", m.notice)
	}
}

func TestOverviewLongValues(t *testing.T) {
	var o projectOverview
	if err := json.Unmarshal([]byte(`{"project_id":"p","env_keys":["A","LONG_KEY_NAME_FOR_THE_TERMINAL_UI"]}`), &o); err != nil {
		t.Fatal(err)
	}
	o.Goal = "\x1b[2J" + strings.Repeat("中文 mixed QA ", 50)
	for _, w := range []int{32, 44, 80} {
		detail := o.detail(w)
		if strings.Contains(detail, "\x1b") || !strings.Contains(detail, "\n          ") {
			t.Fatal(detail)
		}
		assertDashboardBounds(t, detail, w, 100)
	}
}
