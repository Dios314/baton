package tui

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"alwayson/internal/logbook"
	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type logBrowser struct {
	system, errorsOnly bool
	items              []logbook.Entry // newest first
	more, failed       bool
}

type logsRead struct {
	gen    uint64
	page   logbook.Page
	failed bool
}

func (s snapshot) projectLogs() bool {
	return s.hasLogs && identifier.MatchString(s.status.ID)
}

func (s snapshot) logsAvailable() bool { return s.projectLogs() || s.hasSystemLogs }

func (s snapshot) logHelp() string {
	scope := "项目日志"
	if !s.projectLogs() {
		scope = "系统日志"
	} else if s.hasSystemLogs {
		scope += "，Tab 切换系统日志"
	}
	return "首页按 l 查看" + scope + "\n↑↓ 选择，Enter 详情，e 只看错误\nb 更早，r 刷新至最新，Esc 返回"
}

func (m *model) readLogs(before int64) tea.Cmd {
	l := m.logs
	path := m.loc.path("logs")
	if l.system {
		path = "/logs"
	}
	q := url.Values{}
	if l.errorsOnly {
		q.Set("level", "error")
	}
	if before > 0 {
		q.Set("before", strconv.FormatInt(before, 10))
	}
	if len(q) != 0 {
		path += "?" + q.Encode()
	}

	// Supersede dashboard polls and any earlier scope, page or filter.
	m.generation++
	m.loading, l.failed = true, false
	gen, api, project, system := m.generation, m.api, m.loc.project, l.system
	return func() tea.Msg {
		var p logbook.Page
		if api.do(context.Background(), "GET", path, nil, &p) != nil {
			return logsRead{gen: gen, failed: true}
		}
		for i, e := range p.Items {
			if e.Seq <= 0 || (i > 0 && e.Seq <= p.Items[i-1].Seq) || (before > 0 && e.Seq >= before) {
				return logsRead{gen: gen, failed: true}
			}
			if !system && e.ProjectID != "" && e.ProjectID != project {
				return logsRead{gen: gen, failed: true}
			}
		}
		slices.Reverse(p.Items)
		return logsRead{gen: gen, page: p}
	}
}

func (m *model) selectedLog() logbook.Entry {
	if i := m.grid.Cursor(); i >= 0 && i < len(m.logs.items) {
		return m.logs.items[i]
	}
	return logbook.Entry{}
}

func (m *model) updateLogs(msg tea.Msg) tea.Cmd {
	l := m.logs
	switch v := msg.(type) {
	case poll:
		return tick()
	case logsRead:
		if v.gen != m.generation || !m.loading {
			return nil
		}
		m.loading, l.failed = false, v.failed
		if v.failed {
			return nil
		}
		// Use the selection at arrival, even if it moved during a refresh.
		selected := m.selectedLog().Seq
		l.items, l.more = v.page.Items, v.page.More
		m.layout(true)
		for i, e := range l.items {
			if e.Seq == selected {
				m.grid.MoveDown(i)
				break
			}
		}
	case tea.KeyPressMsg:
		k := v.String()
		if k == "ctrl+c" || k == "q" {
			return tea.Quit
		}
		if m.title != "" {
			if k == "esc" || k == "enter" {
				m.title, m.detail = "", nil
				m.layout(false)
			} else {
				m.scroll, _ = m.scroll.Update(v)
			}
			return nil
		}
		switch k {
		case "esc":
			m.logs = nil
			return m.refresh()
		case "tab", "e":
			if k == "tab" {
				if !m.data.projectLogs() || !m.data.hasSystemLogs {
					return nil
				}
				l.system = !l.system
			} else {
				l.errorsOnly = !l.errorsOnly
			}
			l.items, l.more = nil, false
			return m.readLogs(0)
		case "r":
			return m.readLogs(0)
		case "b":
			if l.more && len(l.items) > 0 {
				return m.readLogs(l.items[len(l.items)-1].Seq)
			}
		case "enter":
			if len(l.items) > 0 {
				e := m.selectedLog()
				m.loading = false // keep the displayed snapshot while inspecting it
				m.show(fmt.Sprintf("日志详情 · #%d", e.Seq), func(w int) string { return logDetail(e, w) })
			}
		default:
			if len(l.items) > 0 {
				m.grid, _ = m.grid.Update(v)
			}
		}
	}
	return nil
}

// Only render structured tokens. Never interpolate a response body or error,
// even on a failed request. Reject control sequences with the whole field.
func logToken(s string) string {
	if identifier.MatchString(s) {
		return s
	}
	return ""
}

func logLevel(s string) string {
	switch s {
	case "info", "warn", "error":
		return s
	}
	return "—"
}

func logID(e logbook.Entry) string {
	for _, id := range []string{e.ObjectID, e.RequestID, e.TaskID, e.RunID, e.EventID, e.WakeupID, e.ReceiptID, e.QuestionID, e.ScriptID, e.TimerID, e.WorkID, e.ThreadID, e.ProjectID} {
		if id = logToken(id); id != "" {
			return id
		}
	}
	return fmt.Sprintf("#%d", e.Seq)
}

func logState(e logbook.Entry) string {
	if e.Status != 0 {
		return strconv.Itoa(e.Status)
	}
	if s := logToken(e.State); s != "" {
		return s
	}
	if s := logToken(e.Outcome); s != "" {
		return s
	}
	return "—"
}

const logWide = 60

func (m *model) buildLogTable(w, h int, reset bool) {
	l := m.logs
	cursor := m.grid.Cursor()
	cols := []table.Column{{Title: "时间", Width: 8}, {Title: "等级", Width: 5}}
	if w < logWide {
		cols = append(cols, table.Column{Title: "类型 / 动作", Width: w - 19})
		h -= 2
	} else {
		kind := min(14, w/7)
		cols = append(cols, table.Column{Title: "类型", Width: kind}, table.Column{Title: "动作", Width: kind},
			table.Column{Title: "状态", Width: 10}, table.Column{Title: "ID", Width: w - 35 - 2*kind})
	}
	rows := make([]table.Row, 0, len(l.items))
	for _, e := range l.items {
		row := table.Row{e.At.Local().Format(time.TimeOnly), logLevel(e.Level)}
		kind, action := logToken(e.Kind), logToken(e.Action)
		if w < logWide {
			row = append(row, kind+" "+action)
		} else {
			row = append(row, kind, action, logState(e), logID(e))
		}
		rows = append(rows, row)
	}
	styles := table.DefaultStyles()
	styles.Selected, styles.Header = active, violet.Padding(0, 1)
	m.grid = table.New(table.WithColumns(cols), table.WithStyles(styles), table.WithRows(rows), table.WithWidth(w), table.WithHeight(h), table.WithFocused(true))
	if !reset && cursor > 0 && len(rows) > 0 {
		m.grid.MoveDown(min(cursor, len(rows)-1))
	}
}

func (m *model) logView(w int) tea.View {
	l := m.logs
	title := "项目日志 · " + logToken(m.loc.project)
	if l.system {
		title = "系统日志 · 请求与守护进程"
	}
	filter, toggle := "全部等级", "e 仅错误"
	if l.errorsOnly {
		filter, toggle = "仅错误", "e 全部"
	}
	header := pair(violet.Render(title), aqua.Render(filter), w)
	nav, body := "最近日志", ""
	hint, foot := "r 刷新  Esc 返回", toggle
	if m.data.projectLogs() && m.data.hasSystemLogs {
		if l.system {
			foot = "Tab 项目  " + foot
		} else {
			foot = "Tab 系统  " + foot
		}
	}
	if m.title != "" {
		nav, body = m.title, m.scroll.View()
		hint, foot = "↑↓ 滚动  PgUp/PgDn 翻页", "Esc 返回列表  q 退出"
	} else {
		if len(l.items) > 0 {
			e := m.selectedLog()
			nav = fmt.Sprintf("#%d · %s  %d/%d", e.Seq, e.At.Local().Format("01/02"), m.grid.Cursor()+1, len(l.items))
			body = m.grid.View()
			if w < logWide {
				body += "\n" + ansi.Truncate(fieldRow("状态", logState(e)), w, "…") + "\n" + ansi.Truncate(fieldRow("ID", logID(e)), w, "…")
			}
			hint = "↑↓ 选择  Enter 详情  r 刷新  Esc 返回"
			if w < ansi.StringWidth(hint) {
				hint = "↑↓选择 回车详情 r刷新 Esc返回"
			}
			if l.more {
				foot += "  b 更早"
			}
		} else if !m.loading && !l.failed {
			body = "暂无日志"
		}
		if m.loading {
			nav = "正在读取日志…"
		} else if l.failed {
			nav = gold.Render("日志读取失败，按 r 重试")
		}
	}
	return m.frame(header, ansi.Truncate(nav, w, "…"), body, hint, foot)
}

// Routes are API templates, never the requested URL or a filesystem path.
var logRoute = regexp.MustCompile(`^((GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) )?(/api)?/` +
	`(health|logs|agents|skill|workspace|imports|projects|daemon|chat)` +
	`(/(\{[a-z_]+\}|:[a-z_]+|drain|resume|pause|activate|export|models|quota|logs|overview|workspace|` +
	`status|runtime|env|reveal|context|agent|chat|sessions|images|tasks|claim|wait|wakeups|receipts|explain|` +
	`cancel|check|signals|webhooks|threads|events|retry|runs|actions|draft|operations|reconcile|outbox|work|` +
	`execution|questions|answer|dismiss|scripts|versions|timers|files?|memories))*$`)
var logModel = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:+-]*(/[a-zA-Z0-9_][a-zA-Z0-9_.:+-]*)?$`)

func logDetail(e logbook.Entry, width int) string {
	var rows []string
	add := func(label, value string) {
		if value != "" {
			rows = append(rows, fieldBlock(label, value, width))
		}
	}
	add("序号", fmt.Sprint(e.Seq))
	add("时间", e.At.Local().Format(time.RFC3339Nano))
	add("等级", logLevel(e.Level))
	for _, f := range [][2]string{
		{"类型", e.Kind}, {"动作", e.Action}, {"原状态", e.Previous}, {"状态", e.State},
		{"原因", e.Reason}, {"阶段", e.Phase}, {"结果", e.Outcome}, {"事件类型", e.EventType},
		{"项目 ID", e.ProjectID}, {"对象 ID", e.ObjectID}, {"线程 ID", e.ThreadID},
		{"事件 ID", e.EventID}, {"运行 ID", e.RunID}, {"任务 ID", e.TaskID},
		{"唤醒 ID", e.WakeupID}, {"回执 ID", e.ReceiptID}, {"问题 ID", e.QuestionID},
		{"脚本 ID", e.ScriptID}, {"定时 ID", e.TimerID}, {"长程 ID", e.WorkID},
		{"请求 ID", e.RequestID}, {"执行器", e.Agent}, {"推理强度", e.Effort},
	} {
		add(f[0], logToken(f[1]))
	}
	if len(e.Model) <= 200 && logModel.MatchString(e.Model) {
		add("模型", e.Model)
	}
	switch e.Method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
		add("方法", e.Method)
	}
	if len(e.Route) <= 200 && logRoute.MatchString(e.Route) {
		add("路由", e.Route)
	} else {
		add("路由", logToken(e.Route))
	}
	number := func(label string, n int64) {
		if n != 0 {
			add(label, strconv.FormatInt(n, 10))
		}
	}
	number("HTTP 码", int64(e.Status))
	number("尝试", int64(e.Attempt))
	number("版本", e.Revision)
	number("到期 ms", e.DueMS)
	number("耗时 ms", e.DurationMS)
	number("Token", int64(e.Tokens))
	if e.ExitCode != nil {
		add("退出码", strconv.Itoa(*e.ExitCode))
	}
	return strings.Join(rows, "\n")
}
