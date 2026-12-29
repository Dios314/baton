package tui

import (
	"encoding/csv"
	"fmt"
	"slices"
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
		"todo": "待办", "waiting": "等待中", "done": "已完成",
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
func questionText(q core.Question, width int) string {
	var lines []string
	for _, item := range q.Request.Items {
		lines = append(lines, item.Title)
	}
	lines = append(lines, q.Request.Context)
	if len(q.Request.Attachments) > 0 {
		lines = append(lines, fieldBlock("附件", strings.Join(q.Request.Attachments, "  "), width))
	}
	if q.Reply != nil {
		lines = append(lines, fieldBlock("答复", replyText(q), width))
	}
	if q.Reason != "" {
		lines = append(lines, fieldBlock("原因", q.Reason, width))
	}
	return strings.Join(lines, "\n")
}

type messageKind int

const (
	plainBody messageKind = iota
	userBody
	agentBody
)

type entry struct {
	images    []core.Image
	kind      messageKind
	at        time.Time
	who, body string
	style     lipgloss.Style
}

func conversation(t core.Thread, width int, demo bool, works ...core.Work) string {
	return renderConversation(t, width, demo, nil, works...)
}

func renderConversation(t core.Thread, width int, demo bool, render func(string, bool, []core.Image) string, works ...core.Work) string {
	var rows []entry
	// Place work at its first visible event. A long-running job must never
	// push new chat replies off the bottom of the viewport.
	for _, w := range works {
		var at time.Time
		for _, e := range t.Events {
			if e.WorkID == w.ID && (at.IsZero() || e.At.Before(at)) {
				at = e.At
			}
		}
		rows = append(rows, entry{nil, plainBody, at, "任务 · " + one(w.ID), chatWork(w, width-2), aqua})
	}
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
		case "wakeup.fired":
			text = wakeupChat(e.Payload, width-2)
			if text == "" {
				continue
			}
		case "timer.due":
			text = fmt.Sprint(e.Payload["instruction"])
		default:
			continue
		}
		who, style := "你", aqua
		if e.Type == "wakeup.fired" {
			who, style = "Baton · 唤醒", gold
		}
		if e.Type == "timer.due" {
			who, style = "定时触发", gold
		}
		if e.State == "failed" {
			text += "\n失败 · " + e.Error
		}
		if e.State == "pending" {
			text += "  · 排队中"
		}
		kind := plainBody
		if e.Type == "user.message" {
			kind = userBody
			switch {
			case e.State == "consumed" && e.SteerRun != "" && e.SteerRun == e.LastRun:
				who = "你 · 已插话"
			case e.Source == "chat" && e.State == "cancelled":
				who = "你 · 已撤回"
			case e.Source == "chat" && e.State == "suppressed":
				who = "你 · 未发送"
			}
		}
		rows = append(rows, entry{e.Images, kind, e.At, who, text, style})
	}
	for _, q := range t.Questions {
		body := questionText(q, width-2)
		if at, ok := replied[q.ID]; ok && q.Reply != nil {
			body = strings.TrimSuffix(body, "\n"+fieldBlock("答复", replyText(q), width-2))
			rows = append(rows, entry{nil, plainBody, at, "你 · 已答复", replyText(q), aqua})
		}
		style := violet
		if q.State == "open" {
			style = gold
			body += "\n选择回答，或打开问题页查看全部问题"
		}
		rows = append(rows, entry{nil, plainBody, q.Asked, "Agent · " + state(q.State), body, style})
	}
	for _, m := range t.Messages {
		if m.Kind != "question" && m.State == "delivered" {
			actor := "Agent"
			kind := plainBody
			if strings.HasPrefix(m.ID, "work-") {
				actor = "Baton · 任务回执"
			} else if strings.EqualFold(one(m.Agent), "bash") {
				actor = "Bash · 脚本回执"
			} else {
				if m.Agent != "" {
					actor += " · " + one(m.Agent)
				}
				kind = agentBody
			}
			rows = append(rows, entry{nil, kind, m.At, actor, m.Text, violet})
		}
	}
	if len(rows) == 0 {
		hint := "写消息，或在唤醒页安排一次跟进。"
		if demo {
			hint = "选择报价演示，回答 Agent 的问题。"
		}
		return "\n" + strong.Render("开始对话") + "\n\n" + ansi.Wrap(hint, width, "")
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].at.Before(rows[j].at) })
	var out []string
	for _, r := range rows {
		heading := r.style.Render("▌ " + ansi.Truncate(r.who, max(8, width-16), "…"))
		if !r.at.IsZero() {
			heading += "   " + subtle.Render(stamp(r.at))
		}
		// Only locally rendered Markdown may supply styles. Never parse
		// script output, task receipts or questions as Markdown.
		var text string
		switch {
		case render != nil && r.kind != plainBody:
			text = render(r.body, r.kind == agentBody, r.images)
		case r.kind == agentBody:
			text = formatAgentReply(r.body, width-2)
		default:
			text = clean(r.body)
		}
		text = ansi.Hardwrap(text, width-2, true)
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

// formatAgentReply presents short key-value bullet lists in Agent replies
// with fieldBlock. User messages, script receipts, fenced code and ordinary
// lists are left untouched; only runs of at least two consecutive items change.
func formatAgentReply(text string, width int) string {
	lines := strings.Split(clean(text), "\n")
	out := make([]string, 0, len(lines))
	fenced := false
	for i := 0; i < len(lines); {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
			out = append(out, line)
			i++
			continue
		}
		if _, _, ok := keyValueLine(line); fenced || !ok {
			out = append(out, line)
			i++
			continue
		}
		j := i
		var labels, values []string
		for j < len(lines) {
			label, value, ok := keyValueLine(lines[j])
			if !ok {
				break
			}
			labels, values = append(labels, label), append(values, value)
			j++
		}
		if len(labels) >= 2 {
			for k := range labels {
				out = append(out, fieldBlock(labels[k], values[k], width))
			}
		} else {
			out = append(out, line)
		}
		i = j
	}
	return strings.Join(out, "\n")
}

func keyValueLine(line string) (string, string, bool) {
	s := strings.TrimRight(line, " \t")
	indent := len(s) - len(strings.TrimLeft(s, " "))
	if indent > 3 {
		return "", "", false
	}
	s = strings.TrimLeft(s, " ")
	var rest string
	switch {
	case strings.HasPrefix(s, "- "), strings.HasPrefix(s, "* "):
		rest = s[2:]
	case strings.HasPrefix(s, "• "):
		rest = strings.TrimPrefix(s, "• ")
	default:
		return "", "", false
	}
	rest = strings.TrimSpace(rest)
	full, ascii := strings.Index(rest, "："), strings.Index(rest, ":")
	cut, sep := -1, 0
	switch {
	case full >= 0 && (ascii < 0 || full < ascii):
		cut, sep = full, len("：")
	case ascii >= 0:
		cut, sep = ascii, 1
	}
	if cut <= 0 {
		return "", "", false
	}
	label := strings.TrimSpace(rest[:cut])
	value := strings.TrimSpace(rest[cut+sep:])
	if label == "" || value == "" || ansi.StringWidth(label) > labelWidth || sep == 1 && strings.HasPrefix(value, "//") {
		return "", "", false
	}
	letter := false
	for _, r := range label {
		switch {
		case unicode.IsLetter(r):
			letter = true
		case unicode.IsDigit(r), r == ' ', r == '-', r == '_', r == '/', r == '.', r == '(', r == ')', r == '（', r == '）', r == '·':
		default:
			return "", "", false
		}
	}
	if !letter {
		return "", "", false
	}
	return label, value, true
}

// fieldBlock aligns a label in the shared fixed-width column and wraps a long
// value under it, keeping the value column intact.
func fieldBlock(label, value string, width int) string {
	if width <= 0 {
		return fieldRow(label, value)
	}
	prefix := fieldRow(label, "")
	value = strings.TrimSpace(clean(value))
	if value == "" {
		return strings.TrimRight(prefix, " ")
	}
	avail := max(8, width-ansi.StringWidth(prefix))
	parts := strings.Split(ansi.Hardwrap(value, avail, true), "\n")
	pad := strings.Repeat(" ", ansi.StringWidth(prefix))
	for i := range parts {
		if i == 0 {
			parts[i] = prefix + parts[i]
		} else {
			parts[i] = pad + parts[i]
		}
	}
	return strings.Join(parts, "\n")
}

func chatUnsupported(w int) string {
	return strings.Join([]string{
		"\n" + gold.Render("Agent Chat 未启用"),
		"",
		ansi.Hardwrap("当前后端 GET /health 未返回 chat: true，不支持 POST /projects/{id}/chat。", w, true),
		"",
		ansi.Hardwrap("为避免误发或离线回显，此视图不会改走普通 /events，发送已禁用。", w, true),
		"",
		ansi.Hardwrap("请升级或重启后端后刷新，再进入 Agent Chat。", w, true),
	}, "\n")
}

func chatEmpty(w int) string {
	var lines = []string{
		strong.Render("用 Chat 管理当前项目"), "",
		"输入需求开始对话。在会话页可以继续历史对话。", "",
		violet.Render("查进度"), "  现在有哪些任务在等我确认？", "",
		violet.Render("派开发"), "  请派开发给库存模块补边界测试，交付 artifacts/stock_test.go。", "",
		subtle.Render("在操作栏调整会话配置。派工默认使用项目配置。"),
	}
	return ansi.Hardwrap(strings.Join(lines, "\n"), w, true)
}

func chatWork(w core.Work, width int) string {
	lines := []string{
		fieldBlock("目标", ansi.Truncate(one(w.Goal), max(12, width-10), "…"), width),
		fieldBlock("状态", fmt.Sprintf("%s  ·  %d / %d 步", state(w.State), w.Version, w.MaxSteps), width),
		fieldBlock("交付", w.Output, width),
	}
	if w.State == "completed" {
		lines = append(lines, fieldBlock("回执", "工作已完成  ·  "+ansi.Truncate(one(w.Evidence), 12, "…"), width))
	} else if w.Progress != "" {
		lines = append(lines, fieldBlock("进度", ansi.Truncate(one(w.Progress), max(14, width-10), "…"), width))
	}
	if w.Error != "" {
		lines = append(lines, fieldBlock("错误", one(w.Error), width))
	}
	return strings.Join(lines, "\n")
}

type chatRenderKey struct {
	source string
	width  int
	agent  bool
}

func (m *model) chatContent(width int) string {
	if !m.data.chat {
		return chatUnsupported(width)
	}
	t := m.data.thread
	var queued string
	if queue := m.chatQueue(); len(queue) > 0 {
		queued = renderChatQueue(queue, t.ActiveChatRunID, width)
		ids := make(map[string]bool, len(queue))
		for _, e := range queue {
			ids[e.ID] = true
		}
		t.Events = slices.DeleteFunc(slices.Clone(t.Events), func(e core.Entry) bool { return ids[e.ID] })
	}
	if len(t.Events)+len(t.Messages)+len(t.Questions)+len(m.data.works) == 0 {
		if queued != "" {
			return queued
		}
		return chatEmpty(width)
	}
	// Reuse only the messages on this screen. Periodic polling and
	// changes to receipts need not re-layout a single diagram.
	previous := m.chatCache
	var diagramTime time.Duration
	draw := func(src string, width int) string {
		if diagramTime >= 1200*time.Millisecond {
			return mermaidFallback("本屏图表渲染超过时间限制。", clean(src))
		}
		start := time.Now()
		body := isolatedDiagram(src, width)
		diagramTime += time.Since(start)
		return body
	}
	next := make(map[chatRenderKey]string)
	render := func(source string, agent bool) string {
		if m.rawChat {
			return clean(source)
		}
		k := chatRenderKey{source, width - 2, agent}
		if body, ok := previous[k]; ok {
			next[k] = body
			return body
		}
		if body, ok := next[k]; ok {
			return body
		}
		body := renderMarkdown(source, k.width, agent, draw)
		next[k] = body
		return body
	}
	withImages := func(src string, agent bool, images []core.Image) string {
		if !m.rawChat && m.data.images {
			src, images = imageMarkdown(src, images)
		}
		return m.imageBody(render(src, agent), images, width-2)
	}
	content := renderConversation(t, width, false, withImages, m.data.works...)
	if !m.rawChat {
		m.chatCache = next
	}
	if queued != "" {
		return content + "\n\n" + queued
	}
	return content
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
	var cols []table.Column
	s := m.data
	switch m.loc.page {
	case projects:
		titles = [3]string{"项目", "状态", "待答 / 待处理"}
		for _, p := range s.projects {
			title := p.Title
			if p.ID == m.loc.project {
				title = "● " + title
			}
			add(p.ID, title, state(p.Status), fmt.Sprintf("%d / %d", p.Waiting, p.PendingTotal()))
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
		if s.hasWakeups {
			tableWidth := s.wakeupTableWidth(w)
			showMode := tableWidth != w
			cols = wakeupColumns(tableWidth)
			if showMode {
				cols = append(cols, table.Column{Title: "模式 / 次数", Width: modeColumnWidth})
			}
			if tableWidth < 72 && len(s.wakeups)+len(s.timers) > 0 {
				h -= 2
			}
			if m.ready && m.wakeFocus != "" {
				selected = m.wakeFocus
				m.wakeFocus = ""
			}
			for _, r := range s.wakeups {
				m.keys = append(m.keys, wakeupRowKey(r.Key))
				row := wakeupRow(tableWidth, r.Key, wakeupSource(r), wakeupCondition(r.Trigger), wakeupTarget(r), r.State, wakeupTime(r))
				if showMode {
					row = append(row, subscriptionMode(r))
				}
				rows = append(rows, row)
			}
			for _, t := range s.timers {
				target := "#" + t.Thread
				if t.ScriptID != "" {
					target = "脚本 " + t.ScriptID
				}
				m.keys = append(m.keys, t.ID)
				row := wakeupRow(tableWidth, t.ID, "定时 #"+t.Thread, t.Instruction, target, t.State, stamp(t.Due))
				if showMode {
					row = append(row, "—")
				}
				rows = append(rows, row)
			}
			break
		}
		titles = [3]string{"跟进内容", "状态", "本地时间"}
		for _, t := range s.timers {
			add(t.ID, t.Instruction, state(t.State), stamp(t.Due))
		}
	case files:
		titles = [3]string{"文件", "版本", "大小"}
		for _, f := range s.docs {
			add(f.Path, f.Path, fmt.Sprint(f.Revision), fmt.Sprintf("%d B", f.Bytes))
		}
	case outbox:
		titles = [3]string{"通知 / 线程", "投递状态", "本地时间"}
		for _, msg := range s.messagesOut {
			add(msg.ID, "#"+msg.Thread+"  ·  "+msg.Text, outboxState(msg.State), stamp(msg.At))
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
	case tasks, readyTasks:
		cols = taskColumns(w)
		for _, t := range s.tasks {
			m.keys = append(m.keys, t.ID)
			rows = append(rows, table.Row{taskState(t), fmt.Sprint(t.Priority), one(taskDependencies(t)), one(t.ID), one(t.Title)})
		}
	}
	if cols == nil {
		last := min(22, max(11, w/5))
		if w < 52 {
			last = 0
		}
		cols = []table.Column{{Title: titles[0], Width: w - last - 16}, {Title: titles[1], Width: 10}, {Title: titles[2], Width: last}}
	}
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

func outboxState(status string) string {
	labels := map[string]string{"pending": "待投递", "sending": "投递中", "delivered": "已投递", "suppressed": "已抑制", "unknown": "待核实", "failed": "投递失败"}
	if label, ok := labels[status]; ok {
		return label
	}
	return one(status)
}

func outboxDetail(msg core.Message, width int) string {
	var lines []string
	add := func(label, value string) {
		if value != "" {
			lines = append(lines, fieldBlock(label, value, width))
		}
	}
	add("投递状态", outboxState(msg.State))
	add("通知时间", msg.At.Local().Format("2006-01-02 15:04:05"))
	add("线程", msg.Thread)
	add("类型", msg.Kind)
	add("执行器", msg.Agent)
	add("尝试次数", fmt.Sprint(msg.Attempts))
	if msg.State == "pending" && msg.Ready > 0 {
		add("下次投递", time.UnixMilli(msg.Ready).Local().Format("2006-01-02 15:04:05"))
	}
	add("回执", msg.Receipt)
	if strings.HasPrefix(msg.Receipt, "local/") {
		add("投递范围", "本地项目动态")
	}
	add("错误", msg.Error)
	add("通知 ID", msg.ID)
	add("事件 ID", msg.EventID)
	add("问题 ID", msg.QuestionID)
	add("内容", msg.Text)
	return strings.Join(lines, "\n")
}
