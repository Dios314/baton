package tui

import (
	"encoding/csv"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"alwayson/internal/core"
	"charm.land/bubbles/v2/table"
	"charm.land/lipgloss/v2"
	sheet "charm.land/lipgloss/v2/table"
	"github.com/charmbracelet/x/ansi"
)

// Projects, models and remote endpoints contribute text. Never forward their
// terminal controls (including clipboard and hyperlink sequences) to the TTY.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) && r != '\n' {
			return -1
		}
		return r
	}, ansi.Strip(s))
}
func one(s string) string      { return strings.Join(strings.Fields(clean(s)), " ") }
func stamp(t time.Time) string { return t.Local().Format("01/02 15:04") }
func state(s string) string {
	names := map[string]string{
		"repaired_waiting_retry": "已修复，待重试",
		"active":                 "运行中", "paused": "已暂停", "frozen": "已冻结", "open": "待回答", "answered": "已回答", "dismissed": "已关闭",
		"expired": "已过期", "superseded": "已失效", "armed": "待触发", "fired": "已触发", "cancelled": "已取消",
		"completed": "已完成", "failed": "失败", "interrupted": "已中断", "running": "执行中", "ask": "提问", "send": "回复", "silent": "静默",
		"ready": "待执行", "waiting_human": "等你回答", "budget_exhausted": "达到上限", "stalled": "无进展", "blocked": "阻塞",
	}
	if label, ok := names[s]; ok {
		return label
	}
	return one(s)
}
func replyText(q core.Question) string {
	if q.Reply == nil {
		return ""
	}
	var parts []string
	for _, item := range q.Request.Items {
		for _, a := range q.Reply.Choices {
			if a.ID != item.ID {
				continue
			}
			var labels []string
			for _, id := range a.Selected {
				for _, opt := range item.Options {
					if opt.ID == id {
						labels = append(labels, opt.Label)
					}
				}
			}
			if a.Text != "" {
				labels = append(labels, a.Text)
			}
			answer := strings.Join(labels, "、")
			if len(q.Request.Items) > 1 {
				answer = item.Title + "  " + answer
			}
			parts = append(parts, answer)
		}
	}
	if len(parts) == 0 {
		return "跳过可选项"
	}
	return strings.Join(parts, "\n")
}
func questionText(q core.Question) string {
	var lines []string
	for _, item := range q.Request.Items {
		lines = append(lines, item.Title)
	}
	lines = append(lines, q.Request.Context)
	if len(q.Request.Attachments) > 0 {
		lines = append(lines, "附件  "+strings.Join(q.Request.Attachments, "  "))
	}
	if q.Reply != nil {
		lines = append(lines, "答复  "+replyText(q))
	}
	if q.Reason != "" {
		lines = append(lines, q.Reason)
	}
	return strings.Join(lines, "\n")
}

type entry struct {
	at        time.Time
	who, body string
	style     lipgloss.Style
}

func conversation(t core.Thread, width int, demo bool) string {
	var rows []entry
	replied := map[string]time.Time{}
	for _, e := range t.Events {
		var text string
		switch e.Type {
		case "demo.quote":
			text = "开始报价演示"
		case "user.message":
			text, _ = e.Payload["text"].(string)
		case "question.answered":
			id, _ := e.Payload["question_id"].(string)
			replied[id] = e.At
			continue
		case "timer.due":
			text = fmt.Sprint(e.Payload["instruction"])
		default:
			continue
		}
		who, style := "你", aqua
		if e.Type == "timer.due" {
			who, style = "定时触发", gold
		}
		if e.State == "failed" {
			text += "\n失败 · " + e.Error
		}
		if e.State == "pending" {
			text += "  · 排队中"
		}
		rows = append(rows, entry{e.At, who, text, style})
	}
	for _, q := range t.Questions {
		body := questionText(q)
		if at, ok := replied[q.ID]; ok && q.Reply != nil {
			body = strings.TrimSuffix(body, "\n答复  "+replyText(q))
			rows = append(rows, entry{at, "你 · 已答复", replyText(q), aqua})
		}
		style := violet
		if q.State == "open" {
			style = gold
			body += "\n按 a 回答，或按 2 查看项目内全部问题"
		}
		rows = append(rows, entry{q.Asked, "Agent · " + state(q.State), body, style})
	}
	for _, m := range t.Messages {
		if m.Kind != "question" && m.State == "delivered" {
			rows = append(rows, entry{m.At, "Agent", m.Text, violet})
		}
	}
	if len(rows) == 0 {
		hint := "按 i 写消息，或按 3 安排一次跟进。"
		if demo {
			hint = "按 d 试试报价演示，按 a 回答 Agent 的问题。"
		}
		return "\n" + strong.Render("开始对话") + "\n\n" + ansi.Wrap(hint, width, "")
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].at.Before(rows[j].at) })
	var out []string
	for _, r := range rows {
		heading := r.style.Render("▌ "+r.who) + "   " + subtle.Render(stamp(r.at))
		text := ansi.Hardwrap(clean(r.body), width-2, true)
		out = append(out, heading+"\n  "+strings.ReplaceAll(text, "\n", "\n  "))
	}
	return strings.Join(out, "\n\n")
}

func fileText(f document, width int) string {
	body := clean(f.Content)
	if !strings.HasSuffix(f.File.Path, ".csv") {
		return ansi.Hardwrap(body, width, true)
	}
	reader := csv.NewReader(strings.NewReader(body))
	headers, err := reader.Read()
	if err != nil || len(headers) < 2 || len(headers) > 32 {
		return ansi.Hardwrap(body, width, true)
	}
	count := min(len(headers), max(2, (width-2)/11))
	grid := sheet.New().Border(lipgloss.RoundedBorder()).BorderStyle(line).Width(width).Wrap(false).Headers(headers[:count]...).StyleFunc(func(row, col int) lipgloss.Style {
		if row == sheet.HeaderRow {
			return aqua.Padding(0, 1)
		}
		return lipgloss.NewStyle().Padding(0, 1)
	})
	for range 10 {
		row, err := reader.Read()
		if err != nil {
			break
		}
		grid.Row(row[:count]...)
	}
	return grid.String() + "\n\n" + subtle.Render("CSV 原文") + "\n" + ansi.Hardwrap(body, width, true)
}

func (m *model) buildTable(w, h int, reset bool) {
	var selected string
	if i := m.grid.Cursor(); !reset && i >= 0 && i < len(m.keys) {
		selected = m.keys[i]
	}
	m.keys = nil
	var rows []table.Row
	add := func(key, name, status, detail string) {
		m.keys = append(m.keys, key)
		rows = append(rows, table.Row{one(name), one(status), one(detail)})
	}
	var titles [3]string
	s := m.data
	switch m.loc.page {
	case projects:
		titles = [3]string{"项目", "状态", "待答 / 待处理"}
		for _, p := range s.projects {
			title := p.Title
			if p.ID == m.loc.project {
				title = "● " + title
			}
			add(p.ID, title, state(p.Status), fmt.Sprintf("%d / %d", p.Waiting, p.Pending))
		}
	case threads:
		titles = [3]string{"对话线程", "待答", ""}
		for _, t := range s.names {
			n := 0
			for _, q := range s.questions {
				if q.Thread == t && q.State == "open" {
					n++
				}
			}
			tag := ""
			if m.loc.thread == t {
				tag = "● 当前线程"
			}
			add(t, "# "+t, fmt.Sprint(n), tag)
		}
	case questions:
		titles = [3]string{"问题", "状态", "线程"}
		for _, q := range s.questions {
			add(q.ID, q.Request.Items[0].Title, state(q.State), "# "+q.Thread)
		}
	case timers:
		titles = [3]string{"跟进内容", "状态", "本地时间"}
		for _, t := range s.timers {
			add(t.ID, t.Instruction, state(t.State), stamp(t.Due))
		}
	case files:
		titles = [3]string{"文件", "版本", "大小"}
		for _, f := range s.docs {
			add(f.Path, f.Path, fmt.Sprint(f.Revision), fmt.Sprintf("%d B", f.Bytes))
		}
	case runs:
		titles = [3]string{"线程 / 执行器", "结果", "本地时间"}
		for _, r := range s.runs {
			result := state(r.State)
			if r.Outcome != "" && r.State == "completed" {
				result = state(r.Outcome)
			}
			name := r.Agent
			if name == "" {
				name = r.Model
			}
			add(r.ID, "# "+r.Thread+"  ·  "+name, result, stamp(r.At))
		}
	case work:
		titles = [3]string{"任务目标", "状态", "分段 / 上限"}
		for _, v := range s.works {
			add(v.ID, v.Goal, state(v.State), fmt.Sprintf("%d / %d", v.Version, v.MaxSteps))
		}
	}
	last := min(22, max(11, w/5))
	if w < 52 {
		last = 0
	}
	cols := []table.Column{{Title: titles[0], Width: w - last - 16}, {Title: titles[1], Width: 10}, {Title: titles[2], Width: last}}
	styles := table.DefaultStyles()
	styles.Selected = active
	styles.Header = violet.Padding(0, 1)
	m.grid = table.New(table.WithColumns(cols), table.WithStyles(styles), table.WithRows(rows), table.WithWidth(w), table.WithHeight(h), table.WithFocused(true))
	for i, k := range m.keys {
		if k == selected && i > 0 {
			m.grid.MoveDown(i)
			break
		}
	}
}
