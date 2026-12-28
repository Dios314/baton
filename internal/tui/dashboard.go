package tui

import (
	"fmt"
	"sort"
	"strings"

	"alwayson/internal/core"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// dashboardBody renders the read-only dashboard shown between the TUI header
// and footer. It never reads the model or performs I/O: every value comes from
// the snapshot and session list supplied by the caller.
func dashboardBody(s snapshot, sessions []core.ChatSession, w, h int) string {
	if w < 1 || h < 1 {
		return ""
	}

	// Current project. The client fills s.status from the selected project;
	// when only the project list was supplied, follow the client's convention
	// of using the first project.
	cur := s.status
	projectCount := len(s.projects)
	if projectCount > 0 && cur.ID == "" && one(cur.Title) == "" {
		cur = s.projects[0]
	}
	hasProject := projectCount > 0 || one(cur.ID) != "" || one(cur.Title) != ""
	projectTitle := one(cur.Title)
	if projectTitle == "" && hasProject {
		projectTitle = one(cur.ID)
		if projectTitle == "" {
			projectTitle = "未命名项目"
		}
	}

	waiting := max(0, cur.Waiting)
	pending := max(0, cur.PendingTotal())
	executing := 0
	if one(cur.Owner) != "" {
		executing = 1
	}

	rawModel := one(s.model)
	modelName := rawModel
	if modelName == "demo" {
		modelName = "离线演示"
	}
	available := map[string]bool{}
	known := map[string]bool{}
	for _, a := range s.agents {
		name := strings.ToLower(one(a.Name))
		if name == "" {
			continue
		}
		known[name] = true
		available[name] = a.Available
	}
	modelStyled := subtle.Render("未配置")
	if modelName != "" {
		key := strings.ToLower(rawModel)
		switch {
		case known[key] && available[key]:
			modelStyled = aqua.Render("● ") + strong.Render(modelName) + subtle.Render("  可用")
		case known[key]:
			modelStyled = gold.Render("○ ") + strong.Render(modelName) + subtle.Render("  不可用")
		default:
			modelStyled = strong.Render(modelName)
		}
	}

	// Sessions belonging to the current project, newest first. Input is
	// already ordered by the caller; sorting a copy keeps the contract even
	// if a caller passes another order.
	mine := make([]core.ChatSession, 0, len(sessions))
	for _, sess := range sessions {
		if hasProject && sess.ProjectID == cur.ID {
			mine = append(mine, sess)
		}
	}
	sort.SliceStable(mine, func(i, j int) bool {
		return mine[i].Updated.After(mine[j].Updated)
	})

	num := func(n int, color lipgloss.Style) string {
		if n <= 0 {
			return subtle.Render("0")
		}
		return color.Render(fmt.Sprint(n))
	}
	statText := func(n int, zero, nonzero string, color lipgloss.Style) string {
		if n == 0 {
			return subtle.Render("0") + "  " + subtle.Render(zero)
		}
		return color.Render(fmt.Sprint(n)) + "  " + subtle.Render(nonzero)
	}
	twoCol := func(a, b string, width int) string {
		if width <= 2 {
			return ansi.Truncate(a, max(0, width), "…")
		}
		col := (width - 2) / 2
		a = ansi.Truncate(a, col, "…")
		b = ansi.Truncate(b, width-col-2, "…")
		return a + strings.Repeat(" ", max(0, col-ansi.StringWidth(a))) + "  " + b
	}
	joinRows := func(left, right []string, leftW, rightW, height int) []string {
		out := make([]string, 0, height)
		for i := 0; i < height; i++ {
			var a, b string
			if i < len(left) {
				a = left[i]
			}
			if i < len(right) {
				b = right[i]
			}
			a = ansi.Truncate(a, leftW, "…")
			b = ansi.Truncate(b, rightW, "…")
			out = append(out, a+strings.Repeat(" ", max(0, leftW-ansi.StringWidth(a)))+"  "+b)
		}
		return out
	}
	wrapStyled := func(text string, width int, style lipgloss.Style) []string {
		parts := strings.Split(ansi.Hardwrap(text, max(1, width), true), "\n")
		for i := range parts {
			parts[i] = style.Render(parts[i])
		}
		return parts
	}
	renderCard := func(lines []string, width, height int) []string {
		innerW, innerH := width-4, height-2
		if innerW < 1 || innerH < 1 {
			return nil
		}
		if len(lines) > innerH {
			lines = lines[:innerH]
		}
		prepared := make([]string, len(lines))
		for i, ln := range lines {
			prepared[i] = ansi.Truncate(ln, innerW, "…")
		}
		content := block(strings.Join(prepared, "\n"), innerW, innerH)
		rendered := lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#48536A")).
			Padding(0, 1).
			Render(content)
		return strings.Split(rendered, "\n")
	}

	// Header inside the body: the dashboard title, current project and (when
	// there is room) its status.
	hero := violet.Render("▌ ") + strong.Render("仪表盘")
	if hasProject {
		if w >= 64 {
			hero += "  " + subtle.Render("当前项目") + " " + strong.Render(projectTitle)
		} else {
			hero += "  " + strong.Render(projectTitle)
		}
	}
	if !hasProject {
		hero += "  " + subtle.Render("从一个项目开始")
	}
	statusChip := ""
	if hasProject && w >= 44 {
		label := state(cur.Status)
		switch {
		case cur.Status == "active":
			statusChip = aqua.Render("● 已启用")
		case label != "":
			statusChip = gold.Render("● " + label)
		}
	}
	if hasProject && s.hasOverview {
		if statusChip != "" {
			statusChip += "  "
		}
		statusChip += badge.Render(" o 项目摘要 ")
	}
	heroLine := pair(hero, statusChip, w)

	// Keyboard shortcuts, always included at the bottom of the body.
	chipList := []struct{ key, label string }{
		{"c", "新对话"}, {"h", "历史会话"}, {"p", "切换项目"}, {"n", "新建项目"},
	}
	var chips []string
	for _, c := range chipList {
		chips = append(chips, violet.Render(c.key)+" "+c.label)
	}
	if hasProject && h >= 9 {
		chips = append(chips, violet.Render("8")+" Outbox")
	}
	if s.logsAvailable() {
		chips = append(chips, violet.Render("l")+" 日志")
	}
	if s.environment != 0 && hasProject {
		chips = append(chips, badge.Render(" e 环境变量 "))
	}
	if s.hasTasks && hasProject {
		chips = append(chips, violet.Render("7")+" 任务管理")
	}
	if s.workspaces && hasProject {
		chips = append(chips, violet.Render("b")+" 工作区")
	}
	allChips := strings.Join(chips, "   ")
	shortcutLines := func() []string {
		if w >= labelWidth+labelGap+ansi.StringWidth(allChips) {
			return []string{ansi.Truncate(fieldRow(strong.Render("快捷操作"), allChips), w, "…")}
		}
		if ansi.StringWidth(allChips) <= w {
			return []string{ansi.Truncate(allChips, w, "…")}
		}
		var out []string
		curLine := ""
		for _, c := range chips {
			switch {
			case curLine == "":
				curLine = c
			case ansi.StringWidth(curLine)+3+ansi.StringWidth(c) <= w:
				curLine += "   " + c
			default:
				out = append(out, curLine)
				curLine = c
			}
		}
		if curLine != "" {
			out = append(out, curLine)
		}
		return out
	}()

	// Overview: detailed rows for tall screens, a compact two-column grid for
	// short ones. All key/value pairs go through fieldRow/fieldBlock.
	workspace := one(s.workspace)
	if workspace == "" {
		workspace = "受管临时目录"
	}
	workspaceLine := func(width int) string {
		value := workspace
		if n := ansi.StringWidth(value) - (width - labelWidth - labelGap); n > 0 {
			value = ansi.TruncateLeft(value, n+1, "…")
		}
		return ansi.Truncate(fieldRow("工作区", value), width, "…")
	}
	overviewDetailed := func(width int) []string {
		out := []string{violet.Render("◆ 项目概览")}
		if !hasProject {
			tip := fieldBlock(gold.Render("提示"), "还没有项目。按 n 新建项目开始。", width)
			out = append(out, strings.Split(tip, "\n")...)
		} else {
			title := ansi.Truncate(one(cur.ID), max(8, width-labelWidth-labelGap), "…")
			out = append(out, fieldBlock("项目 ID", title, width))
			if s.workspaces {
				out = append(out, workspaceLine(width))
			}
		}
		out = append(out,
			ansi.Truncate(fieldRow("项目数", num(projectCount, violet)), width, "…"),
			ansi.Truncate(fieldRow("待回答", statText(waiting, "无待回答", "待你回答", gold)), width, "…"),
			ansi.Truncate(fieldRow("待处理", statText(pending, "无待处理", "排队中", gold)), width, "…"),
			ansi.Truncate(fieldRow("执行中", statText(executing, "当前空闲", "正在执行", aqua)), width, "…"),
			ansi.Truncate(fieldRow("执行器", modelStyled), width, "…"),
		)
		if hasProject {
			out = append(out, fieldRow("失败", num(cur.Failed, gold)))
			if cur.BlockedTasks > 0 {
				out = append(out, ansi.Truncate(fieldRow("阻塞任务", num(cur.BlockedTasks, gold)+"  按 7 查看"), width, "…"))
			}
		}
		return out
	}
	overviewCompact := func(width int, heading bool) []string {
		var out []string
		if heading {
			out = append(out, violet.Render("◆ 项目概览"))
		}
		if !hasProject {
			out = append(out, wrapStyled("还没有项目。按 n 新建项目开始。", width, gold)...)
		} else if s.workspaces {
			out = append(out, workspaceLine(width))
		}
		out = append(out,
			twoCol(
				fieldRow("项目数", num(projectCount, violet)),
				fieldRow("待回答", num(waiting, gold)),
				width,
			),
			twoCol(
				fieldRow("待处理", num(pending, gold)),
				fieldRow("执行中", num(executing, aqua)),
				width,
			),
			ansi.Truncate(fieldRow("执行器", modelStyled), width, "…"),
		)
		if cur.BlockedTasks > 0 {
			out = append(out, ansi.Truncate(fieldRow("阻塞任务", num(cur.BlockedTasks, gold)+"  按 7 查看"), width, "…"))
		}
		return out
	}

	// Recent sessions of the current project.
	sessionTitle := func(sess core.ChatSession) string {
		if t := one(sess.Title); t != "" {
			return t
		}
		if th := one(sess.Thread); th != "" {
			return "#" + th
		}
		return "未命名会话"
	}
	sessionAgent := func(sess core.ChatSession) (string, lipgloss.Style) {
		selected, last := one(sess.Agent), one(sess.LastAgent)
		if selected != "" && selected != "default" {
			if last != "" && last != selected {
				return selected + "  上次 " + last, aqua
			}
			return selected, aqua
		}
		if last != "" {
			return last, aqua
		}
		if selected == "default" {
			if modelName != "" {
				return "跟随项目 · " + modelName, subtle
			}
			return "跟随项目", subtle
		}
		return "未记录", subtle
	}
	sessionWhen := func(sess core.ChatSession) string {
		if sess.Updated.IsZero() {
			return "—"
		}
		return stamp(sess.Updated)
	}
	sessionRow := func(sess core.ChatSession, width int) []string {
		first := pair(aqua.Render("▌ ")+strong.Render(sessionTitle(sess)), subtle.Render(sessionWhen(sess)), width)
		agent, style := sessionAgent(sess)
		meta := style.Render(agent)
		if sess.Model != "" && sess.LastAgent != "" {
			meta += subtle.Render(" · " + one(sess.Model))
		}
		if sess.Effort != "" {
			meta += subtle.Render(" · " + one(sess.Effort))
		}
		if sess.Turns > 0 {
			meta += subtle.Render(fmt.Sprintf(" · %d 轮", sess.Turns))
		}
		second := ansi.Truncate(fieldRow("Agent", meta), width, "…")
		return []string{first, second}
	}
	sessionOneLine := func(sess core.ChatSession, width int) string {
		agent, _ := sessionAgent(sess)
		meta := agent + " · " + sessionWhen(sess)
		metaW := min(ansi.StringWidth(meta), max(10, width/2))
		meta = ansi.Truncate(meta, metaW, "…")
		return pair(aqua.Render("▌ ")+strong.Render(sessionTitle(sess)), subtle.Render(meta), width)
	}
	buildSessions := func(width, avail int, heading bool) []string {
		if avail <= 0 {
			return nil
		}
		var out []string
		if heading {
			head := violet.Render("◆ 最近会话")
			right := ""
			if len(mine) > 0 {
				right = subtle.Render(fmt.Sprintf("%d 个会话", len(mine)))
			}
			out = append(out, pair(head, right, width))
			avail--
			if avail <= 0 {
				return out
			}
		}
		if len(mine) == 0 {
			var tip []string
			if !hasProject {
				tip = strings.Split(fieldBlock(gold.Render("提示"), "新建项目后，这里会显示当前项目的最近会话。", width), "\n")
			} else {
				tip = strings.Split(fieldBlock(gold.Render("提示"), "还没有会话。按 c 开始新对话，或按 h 查看历史会话。", width), "\n")
			}
			if len(tip) > avail {
				tip = tip[:avail]
			}
			out = append(out, tip...)
			return out
		}
		if avail == 1 {
			out = append(out, sessionOneLine(mine[0], width))
			return out
		}
		shown := min(5, len(mine), avail/2)
		spacing := avail >= shown*3+1
		for i := 0; i < shown; i++ {
			if spacing {
				out = append(out, "")
			}
			out = append(out, sessionRow(mine[i], width)...)
		}
		if shown < len(mine) && avail-shown*2 >= 1 {
			out = append(out, ansi.Truncate(subtle.Render(fmt.Sprintf("还有 %d 个会话 · 按 h 查看全部", len(mine)-shown)), width, "…"))
		}
		return out
	}

	ruleH := 0
	if h >= 9 {
		ruleH = 1
	}
	mainH := h - 1 - ruleH - len(shortcutLines)
	if mainH < 0 {
		mainH = 0
	}
	var mainLines []string
	if w >= 88 {
		leftW := w * 2 / 5
		if leftW < 36 {
			leftW = 36
		}
		if leftW > 46 {
			leftW = 46
		}
		rightW := w - leftW - 2
		if mainH >= 9 {
			innerH := mainH - 2
			var leftContent []string
			if innerH >= 7 {
				leftContent = overviewDetailed(leftW - 4)
			} else {
				leftContent = overviewCompact(leftW-4, true)
			}
			rightContent := buildSessions(rightW-4, innerH, true)
			leftCard := renderCard(leftContent, leftW, mainH)
			rightCard := renderCard(rightContent, rightW, mainH)
			mainLines = joinRows(leftCard, rightCard, leftW, rightW, mainH)
		} else if mainH > 0 {
			innerH := mainH
			leftLines := overviewCompact(leftW, innerH >= 4)
			if len(leftLines) > innerH {
				leftLines = leftLines[:innerH]
			}
			rightLines := buildSessions(rightW, innerH, true)
			if len(rightLines) > innerH {
				rightLines = rightLines[:innerH]
			}
			leftBlock := strings.Split(block(strings.Join(leftLines, "\n"), leftW, innerH), "\n")
			rightBlock := strings.Split(block(strings.Join(rightLines, "\n"), rightW, innerH), "\n")
			mainLines = joinRows(leftBlock, rightBlock, leftW, rightW, innerH)
		}
	} else if mainH > 0 {
		if mainH >= 14 {
			ov := overviewDetailed(w)
			limit := mainH - 3
			if limit < 1 {
				limit = mainH
			}
			if len(ov) > limit {
				ov = ov[:limit]
			}
			mainLines = append(mainLines, ov...)
			if remaining := mainH - len(ov); remaining > 0 {
				mainLines = append(mainLines, buildSessions(w, remaining, remaining >= 2)...)
			}
		} else {
			ov := overviewCompact(w, mainH >= 7)
			if len(ov) > mainH {
				ov = ov[:mainH]
			}
			mainLines = append(mainLines, ov...)
			if remaining := mainH - len(ov); remaining > 0 {
				mainLines = append(mainLines, buildSessions(w, remaining, remaining >= 2)...)
			}
		}
	}

	all := make([]string, 0, h)
	all = append(all, heroLine)
	if ruleH == 1 {
		all = append(all, line.Render(strings.Repeat("─", w)))
	}
	all = append(all, mainLines...)
	all = append(all, shortcutLines...)
	if len(all) > h {
		all = all[:h]
	}
	for i := range all {
		all[i] = ansi.Truncate(all[i], w, "…")
	}
	return strings.Join(all, "\n")
}
