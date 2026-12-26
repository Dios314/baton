package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
	"github.com/charmbracelet/x/ansi"
)

func dashStatus(id, title, status string, waiting, pending int, owner string) core.Status {
	st := core.Status{Waiting: waiting, Pending: pending}
	st.ID = id
	st.Title = title
	st.Status = status
	st.Owner = owner
	return st
}

func TestDashboardBodyOverviewAndSplitLayout(t *testing.T) {
	now := time.Date(2026, 12, 26, 19, 32, 0, 0, time.Local)
	s := snapshot{
		status: dashStatus("p1", "采购", "active", 2, 1, "run-9"),
		projects: []core.Status{
			dashStatus("p1", "采购", "active", 2, 1, ""),
			dashStatus("p2", "库存", "paused", 0, 0, ""),
		},
		model: "codebuddy",
		agents: []core.AgentInfo{
			{Name: "codebuddy", Available: true},
			{Name: "claude", Available: false},
		},
	}
	sessions := []core.ChatSession{
		{ProjectID: "p2", Thread: "chat", Title: "别处会话", Updated: now, Agent: "claude"},
		{ProjectID: "p1", Thread: "chat", Title: "库存核对", Updated: now.Add(-time.Hour), Agent: "default", LastAgent: "codebuddy"},
		{ProjectID: "p1", Thread: "main", Title: "报价讨论", Updated: now, Agent: "claude"},
	}
	out := dashboardBody(s, sessions, 112, 30)
	plain := ansi.Strip(out)

	for _, want := range []string{
		"仪表盘", "采购", "项目数", "待回答", "待处理", "执行中", "执行器",
		"codebuddy", "可用", "报价讨论", "库存核对", "claude",
		stamp(now), stamp(now.Add(-time.Hour)),
		"c 新对话", "h 历史会话", "p 切换项目", "n 新建项目",
		"待你回答", "排队中", "正在执行",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("dashboard lacks %q\n%s", want, plain)
		}
	}
	for _, want := range []string{
		fieldRow("待回答", "2"),
		fieldRow("待处理", "1"),
		fieldRow("项目数", "2"),
		fieldRow("执行中", "1"),
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("dashboard lacks aligned row %q\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "别处会话") {
		t.Fatalf("session from another project leaked into dashboard\n%s", plain)
	}
	if strings.Index(plain, "报价讨论") > strings.Index(plain, "库存核对") {
		t.Fatalf("sessions are not newest first\n%s", plain)
	}

	// Wide layout puts overview and sessions side by side.
	overviewAt, sessionsAt := -1, -1
	for i, ln := range strings.Split(plain, "\n") {
		if strings.Contains(ln, "项目概览") {
			overviewAt = i
		}
		if strings.Contains(ln, "最近会话") {
			sessionsAt = i
		}
		if strings.Contains(ln, "项目概览") && strings.Contains(ln, "最近会话") {
			if strings.Index(ln, "项目概览") > strings.Index(ln, "最近会话") {
				t.Fatalf("overview should be left of sessions: %q", ln)
			}
			overviewAt, sessionsAt = -1, -1
			break
		}
	}
	if overviewAt != -1 || sessionsAt != -1 {
		t.Fatalf("wide layout is not split into columns\n%s", plain)
	}

	assertDashboardBounds(t, out, 112, 30)
}

func TestDashboardBodyCollapsesAndStaysInBounds(t *testing.T) {
	dirty := "\x1b[2J\x1b]52;c;dGVzdA==\x07中\n文\t标题" + strings.Repeat("长", 80)
	s := snapshot{
		status: dashStatus("p1", dirty, "active", 1, 2, "run-1"),
		projects: []core.Status{
			dashStatus("p1", dirty, "active", 1, 2, ""),
			dashStatus("p2", "第二个项目", "paused", 0, 0, ""),
		},
		model: "\x1b[31mcodebuddy\n恶意",
		agents: []core.AgentInfo{
			{Name: "codebuddy", Available: true},
		},
	}
	sessions := []core.ChatSession{
		{ProjectID: "p1", Thread: "chat", Title: dirty, Updated: time.Now(), Agent: "\x1b[2Jclaude\n", LastAgent: dirty},
		{ProjectID: "p1", Thread: "main", Title: "普通会话", Updated: time.Now().Add(-time.Hour), Agent: "codebuddy"},
	}
	for _, w := range []int{32, 36, 40, 47, 56, 60, 72, 87, 88, 96, 104, 120, 140} {
		for _, h := range []int{6, 7, 8, 9, 10, 12, 16, 20, 30} {
			out := dashboardBody(s, sessions, w, h)
			assertDashboardBounds(t, out, w, h)
			plain := ansi.Strip(out)
			if strings.Contains(plain, "\x1b]52") || strings.Contains(plain, "\x1b[2J") || strings.ContainsRune(plain, '\x07') {
				t.Fatalf("unsafe control sequence at %dx%d\n%q", w, h, plain)
			}
			for _, want := range []string{"仪表盘", "项目数", "待回答", "待处理", "执行中", "执行器", "c 新对话", "h 历史会话", "p 切换项目", "n 新建项目"} {
				if !strings.Contains(plain, want) {
					t.Fatalf("%dx%d lacks %q\n%s", w, h, want, plain)
				}
			}
		}
	}

	// Narrow layout folds the two sections vertically.
	clean := snapshot{
		status:   dashStatus("p1", "采购", "active", 1, 0, ""),
		projects: []core.Status{dashStatus("p1", "采购", "active", 1, 0, "")},
		model:    "codebuddy",
	}
	wide := ansi.Strip(dashboardBody(clean, sessions[:1], 112, 30))
	narrow := ansi.Strip(dashboardBody(clean, sessions[:1], 60, 30))
	wideLine := ""
	for _, ln := range strings.Split(wide, "\n") {
		if strings.Contains(ln, "项目概览") && strings.Contains(ln, "最近会话") {
			wideLine = ln
		}
	}
	if wideLine == "" {
		t.Fatalf("wide dashboard did not place sections side by side\n%s", wide)
	}
	narrowLines := strings.Split(narrow, "\n")
	ov, se := -1, -1
	for i, ln := range narrowLines {
		if strings.Contains(ln, "项目概览") {
			ov = i
		}
		if strings.Contains(ln, "最近会话") {
			se = i
		}
		if strings.Contains(ln, "项目概览") && strings.Contains(ln, "最近会话") {
			t.Fatalf("narrow dashboard should collapse columns: %q", ln)
		}
	}
	if ov < 0 || se < 0 || se <= ov {
		t.Fatalf("narrow sections not stacked (overview=%d sessions=%d)\n%s", ov, se, narrow)
	}
}

func TestDashboardBodyEmptyStates(t *testing.T) {
	// No projects: guide to creating the first project and do not borrow a
	// session from anywhere.
	none := snapshot{model: "codebuddy"}
	orphan := []core.ChatSession{{ProjectID: "p1", Thread: "chat", Title: "孤立的会话", Updated: time.Now()}}
	out := ansi.Strip(dashboardBody(none, orphan, 100, 26))
	for _, want := range []string{
		"仪表盘", "项目数", "待回答", "待处理", "执行中", "执行器", "codebuddy",
		"还没有项目", "按 n 新建项目", "新建项目后，这里会显示当前项目的最近会话",
		"c 新对话", "h 历史会话", "p 切换项目", "n 新建项目",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("empty dashboard lacks %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "孤立的会话") {
		t.Fatalf("session leaked without a project\n%s", out)
	}

	// Idle project with no sessions: explain the zero state and next actions.
	quiet := snapshot{
		status:   dashStatus("p1", "采购", "active", 0, 0, ""),
		projects: []core.Status{dashStatus("p1", "采购", "active", 0, 0, "")},
		model:    "codebuddy",
		agents:   []core.AgentInfo{{Name: "codebuddy", Available: true}},
	}
	out = ansi.Strip(dashboardBody(quiet, nil, 100, 26))
	for _, want := range []string{
		"0", "无待回答", "无待处理", "当前空闲", "可用",
		"已启用", fieldRow("失败", "0"), fieldRow("项目 ID", "p1"),
		"还没有会话", "按 c 开始新对话", "按 h 查看历史",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("idle dashboard lacks %q\n%s", want, out)
		}
	}

	// Only another project's sessions exist, so the current project stays empty.
	onlyOther := []core.ChatSession{{ProjectID: "p2", Thread: "chat", Title: "别项目会话", Updated: time.Now()}}
	out = ansi.Strip(dashboardBody(quiet, onlyOther, 100, 26))
	if strings.Contains(out, "别项目会话") || !strings.Contains(out, "还没有会话") {
		t.Fatalf("other project's session leaked or empty guidance missing\n%s", out)
	}

	// No configured executor is reported honestly.
	plain := quiet
	plain.model = ""
	out = ansi.Strip(dashboardBody(plain, nil, 100, 26))
	if !strings.Contains(out, "未配置") {
		t.Fatalf("missing executor placeholder\n%s", out)
	}
}

func TestDashboardBodySessions(t *testing.T) {
	base := time.Date(2026, 12, 26, 18, 0, 0, 0, time.Local)
	s := snapshot{
		status:   dashStatus("p1", "采购", "active", 1, 0, ""),
		projects: []core.Status{dashStatus("p1", "采购", "active", 1, 0, "")},
		model:    "codebuddy",
	}
	// Deliberately pass unsorted sessions: the dashboard still shows newest first.
	var sessions []core.ChatSession
	for i := 7; i >= 0; i-- {
		sessions = append(sessions, core.ChatSession{
			ProjectID: "p1", Thread: fmt.Sprintf("t%d", i),
			Title: fmt.Sprintf("会话%02d", i), Updated: base.Add(time.Duration(i) * time.Hour),
			Agent: fmt.Sprintf("agent-%d", i),
		})
	}
	plain := ansi.Strip(dashboardBody(s, sessions, 120, 34))
	prev := -1
	for i := 7; i >= 3; i-- {
		title := fmt.Sprintf("会话%02d", i)
		at := strings.Index(plain, title)
		if at < 0 {
			t.Fatalf("missing recent session %q\n%s", title, plain)
		}
		if at < prev {
			t.Fatalf("sessions out of order at %q\n%s", title, plain)
		}
		prev = at
	}
	for i := 0; i < 3; i++ {
		if title := fmt.Sprintf("会话%02d", i); strings.Contains(plain, title) {
			t.Fatalf("old session %q should be capped\n%s", title, plain)
		}
	}
	for _, want := range []string{"8 个会话", "还有 3 个会话", "按 h 查看全部"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing session summary %q\n%s", want, plain)
		}
	}

	// Session fallbacks: thread as title, default/follow agent, missing
	// agent, last observed agent, zero timestamp, unnamed session.
	fallback := []core.ChatSession{
		{ProjectID: "p1", Thread: "chat", Updated: time.Time{}, Agent: "default"},
		{ProjectID: "p1", Thread: "main", Updated: base, Agent: ""},
		{ProjectID: "p1", Updated: base, Agent: "claude", LastAgent: "codebuddy"},
		{ProjectID: "p1", Thread: "t1", Title: "直接选择", Updated: base.Add(-time.Minute), Agent: "claude"},
	}
	plain = ansi.Strip(dashboardBody(s, fallback, 120, 30))
	for _, want := range []string{"#chat", "#main", "未命名会话", "直接选择", "跟随项目 · codebuddy", "未记录", "claude  上次 codebuddy", "—"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("fallback dashboard lacks %q\n%s", want, plain)
		}
	}

	// Unavailable executor and unknown executor are both reported truthfully.
	s.agents = []core.AgentInfo{{Name: "codebuddy", Available: false}}
	plain = ansi.Strip(dashboardBody(s, fallback, 120, 30))
	if !strings.Contains(plain, "不可用") {
		t.Fatalf("missing unavailable marker\n%s", plain)
	}
	s.agents = nil
	plain = ansi.Strip(dashboardBody(s, fallback, 120, 30))
	if strings.Contains(plain, "不可用") || strings.Contains(plain, "  可用") {
		t.Fatalf("invented availability for an unknown executor\n%s", plain)
	}
}

func assertDashboardBounds(t *testing.T, out string, w, h int) {
	t.Helper()
	lines := strings.Split(out, "\n")
	if len(lines) > h {
		t.Fatalf("%dx%d: %d lines exceed height\n%s", w, h, len(lines), ansi.Strip(out))
	}
	for _, ln := range lines {
		if width := ansi.StringWidth(ln); width > w {
			t.Fatalf("%dx%d: line width %d exceeds width: %q", w, h, width, ansi.Strip(ln))
		}
	}
}
