package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	strong = lipgloss.NewStyle().Bold(true)
	violet = strong.Foreground(lipgloss.Color("#A497FB"))
	aqua   = strong.Foreground(lipgloss.Color("#39C6B4"))
	gold   = strong.Foreground(lipgloss.Color("#EBA84F"))
	subtle = lipgloss.NewStyle().Foreground(lipgloss.Color("#8593A9"))
	line   = lipgloss.NewStyle().Foreground(lipgloss.Color("#48536A"))
	active = strong.Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#5847BF"))
	badge  = strong.Foreground(lipgloss.Color("#14142A")).Background(lipgloss.Color("#65D8C2"))
)

const helpText = `导航

  1–6         对话、问题、跟进、文件、运行、长程任务
  8           Outbox 项目通知，Enter 查看投递状态与回执
  0           回到仪表盘。仪表盘按 c 新对话，Enter 继续最近会话
  b           仪表盘绑定或解除当前项目的本机工作区
  h           历史会话，Tab 切换全部 / 当前项目，/ 搜索，空格详情，Enter 继续
  c           打开 Chat，n 新对话，输入 /resume 或 /new，Esc 返回
  Tab / ← →   切换页面
  p / t       项目列表、线程列表
  n           在列表中新建项目、线程、跟进或长程任务
  ↑ ↓ / j k   移动或滚动，Enter 打开
  Esc         返回，或放弃当前输入

工作

  i / Enter   在对话中写消息，Enter 发送
  m           Chat 切换 Markdown / Mermaid 预览和原文
  Ctrl+O      Chat 选图，空格多选，Enter 添加，Ctrl+O 确认多选
  Ctrl+V      粘贴 PNG 截图，也可拖入本机图片路径
  Ctrl+X      移除最后一张待发送图片，Esc 放弃整条消息
  v           查看对话图片，n / p 翻页，Esc 返回
  u           读取 Codex / agy 的 5 小时和每周剩余额度，r 重新读取
  g           调整底座、模型和推理强度。首页改项目，Chat 改会话，6 改任务
  Ctrl+G      在输入消息时调整本会话配置，保留草稿
  d           触发离线报价演示
  a           在对话中回答本线程的问题
  2           查看全部问题，选中后按 a 或 Enter 回答
  Space       切换多选项，Enter 确认
  x           关闭选中问题，取消选中跟进或长程任务
  s           暂停或恢复当前项目
  y           核实外部操作后，重试失败的普通事件或长程任务
  r           刷新，提交失败时使用原请求重试
  q / Ctrl+C  退出终端，后端继续运行`

func pair(left, right string, w int) string {
	n := w - ansi.StringWidth(right)
	if n < 8 {
		return ansi.Truncate(left, w, "…")
	}
	left = ansi.Truncate(left, n-1, "…")
	return left + strings.Repeat(" ", max(0, n-ansi.StringWidth(left))) + right
}
func block(s string, w, h int) string {
	return lipgloss.NewStyle().Width(w).Height(h).MaxWidth(w).MaxHeight(h).Render(s)
}
func (m *model) side() bool {
	return m.width >= 104 && (m.loc.page == chat || m.loc.page == chatView) && m.title == "" && m.form == nil
}
func (m *model) layout(reset bool) {
	w, h := max(32, m.width-4), max(6, m.height-6)
	if m.form != nil {
		m.form.WithWidth(w).WithHeight(h)
		return
	}
	if m.title == "" && m.logs != nil {
		m.buildLogTable(w, h, reset)
		return
	}
	if m.title == "" && m.loc.page == dashboard {
		return
	}
	if m.title == "" && m.loc.page == sessionList {
		m.buildSessions(w, h)
		return
	}
	if m.title == "" && m.loc.page != chat && m.loc.page != chatView {
		m.buildTable(w, h, reset)
		return
	}
	bottom := m.scroll.AtBottom()
	if m.side() {
		w -= 34
	}
	if m.title == "" {
		h -= 2
	}
	m.scroll.SetWidth(w)
	m.scroll.SetHeight(h)
	switch {
	case m.file != nil:
		m.scroll.SetContent(fileText(*m.file, w))
	case m.title != "":
		m.scroll.SetContent(ansi.Hardwrap(clean(m.detail(w)), w, true))
	case m.loc.page == chatView:
		m.scroll.SetContent(m.chatContent(w))
	default:
		m.scroll.SetContent(conversation(m.data.thread, w, m.data.model == "demo"))
	}
	if reset {
		m.scroll.GotoTop()
	}
	if m.title == "" && (reset || bottom) {
		m.scroll.GotoBottom()
	}
}
func (m *model) summary(h int) string {
	s := m.data
	p := s.status
	next := "暂无安排"
	if p.Next != nil {
		next = stamp(*p.Next)
	}
	goal := one(s.goal)
	if goal == "" {
		goal = "尚未填写目标"
	}
	goal = ansi.Wrap(ansi.Truncate(goal, 104, "…"), 27, "")
	rows := []string{violet.Render("项目目标"), goal, "", line.Render(strings.Repeat("─", 27)),
		strong.Render("运行状态"),
		fieldRow("待处理", fmt.Sprint(p.PendingTotal())),
		fieldRow("待回答", fmt.Sprint(p.Waiting)),
		fieldRow("失败", fmt.Sprint(p.Failed))}
	if p.BlockedTasks > 0 {
		rows = append(rows, fieldRow("阻塞任务", fmt.Sprint(p.BlockedTasks)))
	}
	rows = append(rows, fieldRow("版本", fmt.Sprint(p.Revision)),
		"", strong.Render("下次跟进"), fieldRow("时间", next), "", strong.Render("交付文件")+"   "+subtle.Render("文件"))
	n := 0
	for _, f := range s.docs {
		if strings.HasPrefix(f.Path, "artifacts/") {
			rows = append(rows, aqua.Render("↳ ")+ansi.Truncate(strings.TrimPrefix(f.Path, "artifacts/"), 24, "…"))
			n++
			if n == 3 {
				break
			}
		}
	}
	if n == 0 {
		rows = append(rows, subtle.Render("暂无文件"))
	}
	return lipgloss.NewStyle().BorderLeft(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(lipgloss.Color("#48536A")).PaddingLeft(2).Render(block(strings.Join(rows, "\n"), 29, h))
}
func (m *model) body(w, h int) string {
	if m.images.picker != nil {
		return m.images.selection(w)
	}
	if m.live.cancel != nil && m.title == "" {
		return "\n" + aqua.Render("正在读取 "+one(m.live.provider)+" 的实时配置…")
	}
	if m.form != nil {
		return m.form.View()
	}
	if m.title != "" {
		return m.scroll.View()
	}
	if !m.ready {
		if m.problem != "" {
			return "\n" + gold.Render("无法连接后端") + "\n\n" + ansi.Hardwrap(one(m.problem), w, false) + "\n\n" + subtle.Render("保持此窗口，服务恢复后会自动重连。")
		}
		return subtle.Render("正在连接…")
	}
	if len(m.data.projects) == 0 && m.loc.page != dashboard {
		return "\n" + strong.Render("从一个项目开始") + "\n\n选择新建项目，填写名称和目标。"
	}
	if m.loc.page == dashboard {
		return dashboardBody(m.data, m.data.sessions, w, h)
	}
	if m.loc.page == sessionList {
		return m.historyBody(w, h)
	}
	if m.loc.page == chat || m.loc.page == chatView {
		var title string
		if m.loc.page == chatView {
			title = violet.Render("# ") + strong.Render(one(m.loc.thread)) + subtle.Render("  Agent ") + gold.Render(m.chatAgentLabel())
		} else {
			title = violet.Render("# ") + strong.Render(m.loc.thread)
		}
		s := m.data.status
		status := aqua.Render("● 就绪")
		if m.loc.page == chatView && !m.data.chat {
			status = gold.Render("● Chat 未启用")
		} else {
			switch {
			case s.Status != "active":
				status = gold.Render(state(s.Status))
			case m.activeChatRun() != "":
				status = aqua.Render("● 回复中")
			case s.Owner != "":
				status = aqua.Render("● 执行中")
			case s.Waiting > 0:
				status = gold.Render(fmt.Sprintf("● %d 个待答  查看问题", s.Waiting))
			case s.BlockedTasks > 0 && m.data.hasTasks:
				status = gold.Render(fmt.Sprintf("● %d 项阻塞  查看任务", s.BlockedTasks))
			case s.Failed > 0:
				status = gold.Render("有失败记录  查看运行")
			}
		}
		main := pair(title, status, m.scroll.Width()) + "\n\n" + m.scroll.View()
		if !m.side() {
			return main
		}
		return lipgloss.JoinHorizontal(lipgloss.Top, block(main, w-34, h), "  ", m.summary(h))
	}
	if len(m.keys) == 0 {
		if m.loc.page.isTasks() {
			switch {
			case !m.data.hasTasks:
				return "\n" + ansi.Hardwrap(tasksDisabled, w, true)
			case m.loc.page == readyTasks:
				return "\n暂无可领取任务。可切换到全部任务。"
			default:
				return "\n暂无任务。选择新建。"
			}
		}
		if m.loc.page == timers && m.data.hasWakeups {
			text := "还没有跟进安排。按 w 新建任务跟进，选择新建定时。"
			if m.data.hasSubscriptions {
				text += "新建文件、信号或检查订阅。"
			}
			return "\n" + ansi.Hardwrap(text, w, true)
		}
		if m.loc.page == work && m.data.longWork {
			return "\n暂无长程任务。选择新建。"
		}
		empty := map[page]string{questions: "没有待答问题或历史答复。", timers: "还没有跟进安排。选择新建。", files: "暂无项目文件。", runs: "还没有执行记录。", outbox: "Outbox · 暂无项目通知。", work: "暂无长程任务。后端启用 -long-work 后，选择新建。"}
		return "\n" + ansi.Wrap(empty[m.loc.page], w, "")
	}
	if m.loc.page == timers && m.data.hasWakeups && m.data.wakeupTableWidth(w) < 72 {
		i := m.grid.Cursor()
		var route, condition string
		if i < len(m.data.wakeups) {
			r := m.data.wakeups[i]
			route, condition = wakeupSource(r)+" → "+wakeupTarget(r), wakeupCondition(r.Trigger)
			if m.data.hasSubscriptions && m.data.wakeupTableWidth(w) == w {
				condition = subscriptionMode(r) + " " + condition
			}
		} else {
			t := m.data.timers[i-len(m.data.wakeups)]
			route, condition = "定时 #"+t.Thread+" "+t.ScriptID, t.Instruction
		}
		return m.grid.View() + "\n" + subtle.Render(ansi.Truncate(fieldRow("来源去向", one(route)), w, "…")) + "\n" + ansi.Truncate(fieldRow("条件", one(condition)), w, "…")
	}
	return m.grid.View()
}
func (m *model) nav(w int) string {
	if m.title != "" {
		return violet.Render(ansi.Truncate(one(m.title), w, "…"))
	}
	if m.form != nil {
		if m.loc.page.isTasks() {
			return violet.Render("任务管理")
		}
		if m.data.tunable {
			switch m.loc.page {
			case dashboard:
				return violet.Render("项目设置")
			case chatView:
				return violet.Render("Chat · " + one(m.loc.thread))
			case work:
				return violet.Render("长程任务")
			}
		}
		return violet.Render("填写信息")
	}
	tabs := []struct {
		key, label string
		pg         page
	}{
		{"0", "首页", dashboard}, {"c", "Chat", chatView}, {"h", "会话", sessionList}, {"1", "对话", chat}, {"2", "问题", questions}, {"3", "跟进", timers},
		{"4", "文件", files}, {"5", "运行", runs}, {"6", "长程", work}, {"7", "任务", tasks}, {"8", "Outbox", outbox}, {"p", "项目", projects}, {"t", "线程", threads},
	}
	full, compact := 106, 80
	if m.data.hasTasks {
		full, compact = 114, 86
	}
	var items []string
	for _, tab := range tabs {
		if tab.pg == tasks {
			if !m.data.hasTasks {
				continue
			}
			if m.loc.page == readyTasks {
				tab.pg, tab.label = readyTasks, "可领"
			}
		}
		label := tab.label
		if tab.pg == projects && m.subscriptionSelected() {
			tab.key = "P"
		}
		if tab.pg == timers && m.data.hasWakeups {
			label = "唤醒"
		}
		if tab.pg == questions && m.data.status.Waiting > 0 && w >= 80 {
			label += fmt.Sprintf(" %d", min(999, m.data.status.Waiting))
		}
		item := " " + tab.key + " " + label + " "
		if w < full {
			item = tab.key + label + " "
		}
		if w < compact && tab.pg != m.loc.page {
			item = tab.key + " "
		}
		if tab.pg == m.loc.page {
			item = active.Render(item)
		} else {
			item = subtle.Render(item)
		}
		items = append(items, item)
	}
	return strings.Join(items, "")
}
func (m *model) hint() string {
	if m.images.picker != nil {
		return "空格 多选   Enter 添加或进入目录   Ctrl+O 确认   ← 上级   Esc 返回"
	}
	switch {
	case m.live.cancel != nil:
		return "Esc 取消读取"
	case m.title == overviewTitle && m.data.environment != 0:
		return "e 环境变量  r 刷新  ↑↓ 滚动  Esc 返回"
	case m.title == quotaTitle || m.title == overviewTitle:
		return "r 重新读取   ↑↓ 滚动   Esc 返回"
	case m.busy:
		return gold.Render("正在提交请求…")
	case m.retry != nil:
		return gold.Render("r 重试  Esc 放弃  ·  " + one(m.notice))
	case m.problem != "":
		return gold.Render("连接异常 · 自动重试中  " + one(m.problem))
	case m.form != nil:
		if errs := m.form.Errors(); len(errs) > 0 {
			return gold.Render(one(errs[0].Error()))
		}
		switch m.form.GetFocusedField().(type) {
		case *huh.MultiSelect[string]:
			return "↑↓ 选择   空格 多选   Enter 确认   Shift+Tab 上一步"
		case *huh.Select[string]:
			return "↑↓ 选择   Enter 确认   Shift+Tab 上一步"
		case *huh.Confirm:
			return "← → 选择   Enter 确认"
		case *huh.Text:
			return "Enter 下一项   Ctrl+J 换行   Shift+Tab 上一步"
		}
		return "Enter 确认   Shift+Tab 上一步"
	case m.title == taskDetailTitle:
		if m.selectedTaskWaitsForWakeup() {
			return "↑↓ 滚动   3 唤醒页   Esc 返回"
		}
		if m.selectedTaskWaitsForVerification() {
			return "↑↓ 滚动   Esc 返回"
		}
		return "↑↓ 滚动   2 问题页   Esc 返回"
	case m.title != "":
		return "↑↓ 滚动   PgUp/PgDn 翻页   Esc 返回"
	case m.composing:
		return m.input.View()
	case m.notice == taskRunRetry && m.width-6 < ansi.StringWidth(taskRunRetry):
		return "调度器自动重试 7 任务页 阻塞重开"
	case m.notice != "" && m.loc.page != chatView:
		return aqua.Render("› ") + one(m.notice)
	case !m.ready:
		return subtle.Render(m.api.base)
	case len(m.data.projects) == 0:
		return "n 新建项目"
	case m.loc.page == dashboard:
		if !m.data.chat {
			return "1 对话   p 项目   n 新建项目"
		}
		for _, s := range m.data.sessions {
			if s.ProjectID == m.loc.project {
				return aqua.Render("Enter 继续最近会话") + "   " + subtle.Render("#"+one(s.Thread))
			}
		}
		return aqua.Render("Enter 开始本项目的第一次对话")
	case m.loc.page == sessionList:
		if m.history.searching {
			return m.history.filter.View()
		}
		if m.width < 54 {
			return "Enter 继续  / 搜索  Esc 返回"
		}
		return aqua.Render("Enter 继续") + "  / 搜索  空格 详情  Tab 范围  c 新对话  Esc 返回"
	case m.loc.page == chatView:
		if !m.data.chat {
			return gold.Render("› ") + "Agent Chat 未启用 · 后端 /health 需返回 chat: true"
		}
		toggle := "m 原文"
		if m.rawChat {
			toggle = "m 预览"
		}
		prompt := aqua.Render("› ") + strong.Render("i / Enter 聊天") + "   " + toggle
		if m.width >= 44 {
			prompt += "   g 配置"
		} else {
			prompt += "  g 选择"
		}
		if m.width >= 62 {
			prompt += "   h 会话   n 新建   a 答复   Esc 返回"
		}
		if m.width >= 82 {
			if m.data.images {
				prompt += "   v 看图"
			} else if m.data.hasTasks {
				prompt += "   7 任务   4 文件"
			} else {
				prompt += "   6 任务   4 文件"
			}
		}
		if m.notice != "" {
			prompt += "   " + aqua.Render(one(m.notice))
		}
		return ansi.Truncate(prompt, m.width-4, "…")
	}
	switch m.loc.page {
	case chat:
		h := aqua.Render("i 写消息") + "   2 看问题   a 回答"
		if m.data.model == "demo" {
			h += "   d 报价演示"
		} else {
			h += "   g 项目配置"
		}
		if m.width >= 76 {
			h += "   ↑↓ 滚动   s 暂停/恢复"
		}
		return h
	case projects:
		return "n 新建项目   ↑↓ 选择   Enter 打开"
	case threads:
		return "n 新建或打开线程   ↑↓ 选择   Enter 进入"
	case questions:
		return "a 或 Enter 回答或查看   x 关闭问题"
	case timers:
		if m.data.hasWakeups {
			if i := m.grid.Cursor(); i >= 0 && i < len(m.data.wakeups) {
				r := m.data.wakeups[i]
				hint := "Enter 解释  v 历史"
				subscription := m.subscriptionSelected()
				paused := subscription && r.State == "paused"
				if subscription && m.width < 46 && (r.State == "armed" || paused) {
					action := "暂停"
					if paused {
						action = "恢复"
					}
					return "回车详情 v 历史 p " + action + " x 取消"
				}
				if subscription && r.State == "armed" {
					hint += "  p 暂停"
				} else if paused {
					hint += "  p 恢复"
				}
				if r.State == "armed" || r.State == "fired" || paused {
					hint += "  x 取消"
				}
				if r.State == "armed" {
					hint += "  ! 复核"
				}
				if (r.State == "armed" || paused) && r.Target.Kind != "task" && (r.Trigger.Kind != "at" || wakeupDeadline(r) != nil) {
					hint += "  e 截止时间"
				}
				return hint
			}
			return "n 定时  w 任务跟进  Enter 详情  x 取消跟进"
		}
		return "n 添加跟进   Enter 详情   x 取消跟进"
	case files:
		return "↑↓ 选择   Enter 预览文件"
	case outbox:
		return "↑↓ 选择   Enter 通知详情与回执   r 刷新   最近 100 条"
	case runs:
		if i := m.grid.Cursor(); i >= 0 && i < len(m.data.runs) && m.data.runs[i].TaskID != "" {
			if runNeedsRetry(m.data.runs[i]) {
				if m.width < 44 {
					return "调度器自动重试 7 任务页"
				}
				return "调度器自动重试  7 任务页  Enter 详情"
			}
			return "Enter 运行详情  7 任务页"
		}
		return "↑↓ 选择   Enter 查看运行详情   y 重试失败事件"
	case tasks, readyTasks:
		return m.taskHint()
	case work:
		if !m.data.longWork {
			return "长程任务未启用 · 启动后端时加 -long-work"
		}
		if m.data.tunable {
			return "n 新建长程任务   g 调整任务   Enter 进度   x 取消   y 重试"
		}
		return "n 新建长程任务   Enter 进度   x 取消任务   y 重试失败任务"
	}
	return ""
}
func (m *model) View() tea.View {
	w, h := m.width-4, m.height-6
	if w < 32 || h < 6 {
		v := tea.NewView("请放大终端至 36 × 12 以上")
		v.AltScreen = true
		return v
	}
	if m.env != nil {
		return m.environmentView(w, m.height)
	}
	if m.logs != nil {
		return m.logView(w)
	}
	modelName := one(m.data.model)
	if modelName == "demo" {
		modelName = "离线演示"
	}
	link := aqua.Render("● 在线")
	if m.problem != "" {
		link = gold.Render("● 离线")
	} else if !m.ready {
		link = subtle.Render("连接中")
	}
	brand := badge.Render(" Baton（接力） ")
	title := strong.Render(one(m.data.status.Title))
	if m.loc.page == dashboard {
		if m.data.tunable && w >= 70 {
			modelName = agentDisplay(m.data.settings.Agent)
		}
		title = strong.Render("工作台")
	}
	if m.loc.page == sessionList && !m.history.projectOnly {
		title = strong.Render("会话浏览器")
		modelName = ""
	}
	if m.loc.page == chatView {
		modelName = "开发 · " + modelName
	}
	header := pair(brand+"  "+title, subtle.Render(modelName)+"  "+link, w)
	help := "Tab 切换   ? 帮助   q 退出"
	if w < 51 {
		help = "? 帮助  q 退出"
	}
	foot := "p 项目   t 线程"
	if w >= 76 {
		foot += "   r 刷新"
	}
	if w >= 94 && m.data.model == "demo" {
		foot += "     演示模式 · 普通消息仅回显"
	}
	if m.loc.page == chatView && m.data.chat && m.data.images && m.title == "" {
		foot = "Ctrl+O 选图   Ctrl+V 粘图"
		if w >= 80 && m.data.hasTasks {
			foot += "   7 任务   4 文件"
		} else if w >= 80 {
			foot += "   6 任务   4 文件"
		}
	}
	if m.data.hasWakeups && m.title == "" {
		switch m.loc.page {
		case chatView:
			foot = "w 本线程唤醒   " + foot
		case timers:
			foot = "n 定时  w 跟进"
			if m.data.hasSubscriptions {
				foot = "b 订阅  " + foot
			}
			if m.wakeThread != "" {
				foot = "f 全部  #" + one(m.wakeThread) + "   " + foot
			}
			if w < 54 {
				if m.data.hasSubscriptions {
					foot = "b订阅 w跟进 n定时"
					if m.wakeThread != "" {
						foot = "f全部 " + foot
					}
				}
				help = "? 帮助"
				if i := m.grid.Cursor(); i >= 0 && i < len(m.data.wakeups) {
					r := m.data.wakeups[i]
					if r.State == "armed" {
						help = "!复核 ?"
						if r.Target.Kind != "task" && (r.Trigger.Kind != "at" || wakeupDeadline(r) != nil) {
							help = "!复核 e截止 ?"
						}
					} else if r.State == "paused" && m.subscriptionSelected() {
						help = "e截止 ?"
					}
				}
			}
		}
	}
	if m.loc.page.isTasks() && m.data.hasTasks && m.title == "" {
		foot = "f 只看可领  2 问题"
		if m.loc.page == readyTasks {
			foot = "f 查看全部  2 问题"
		}
	}
	if m.loc.page.isTasks() && m.selectedTaskWaitsForWakeup() {
		foot = "3 唤醒  f 筛选"
	}
	if m.loc.page == dashboard {
		foot = "2 待答   5 运行   6 长程   r 刷新"
		if m.data.tunable {
			foot = "g 项目配置   2 待答   5 运行   6 长程"
			if m.data.discovery {
				foot = "g 项目配置   u 额度   2 待答   5 运行   6 长程"
			}
		}
	}
	if m.loc.page == work && m.data.tunable && m.title == "" {
		if i := m.grid.Cursor(); i >= 0 && i < len(m.data.works) {
			foot = "执行配置  " + m.scopeLabel(m.data.works[i].Execution)
		}
	}
	if m.loc.page == sessionList {
		foot = "↑↓ 选择   0 仪表盘"
		help = "? 帮助   q 退出"
	}
	if m.composing {
		foot = "Enter 发送   Esc 放弃"
		if m.loc.page == chatView && m.data.images {
			foot = m.images.status()
		}
		help = "Ctrl+C 退出"
	}
	if m.composing && m.loc.page == chatView && m.data.tunable {
		foot = "Ctrl+G 配置  " + foot
	}
	if m.form != nil || m.retry != nil {
		foot = "Esc 取消"
		if m.live.reload != nil {
			foot += "   Ctrl+R 重新读取"
		}
		help = "Ctrl+C 退出"
	}
	if m.images.picker != nil {
		foot = "PNG  JPEG  GIF  WebP"
		help = "最多 4 张"
	}
	if m.title == quotaTitle {
		foot = "5 小时 / 每周剩余额度"
		help = "本地时间"
	}
	if m.title == overviewTitle {
		foot = "当前项目"
		help = "本地时间"
	}
	if m.live.cancel != nil {
		foot = "正在读取"
		help = "Ctrl+C 退出"
	}
	return m.frame(header, m.nav(w), m.body(w, h), m.hint(), pair(foot, help, w))
}

func (m *model) frame(header, nav, body, hint, foot string) tea.View {
	w, h := m.width-4, m.height-6
	rule := line.Render(strings.Repeat("─", w))
	all := strings.Join([]string{header, nav, rule, block(body, w, h), rule, ansi.Truncate(hint, w, "…"), subtle.Render(foot)}, "\n")
	v := tea.NewView(lipgloss.NewStyle().Padding(0, 2).MaxWidth(m.width).MaxHeight(m.height).Render(all))
	v.AltScreen = true
	return v
}
