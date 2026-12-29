package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
)

// Terminal owns physical input. Only a selected action can invoke a command
// in the underlying page controller. Text fields continue to own typed text.
func Terminal(base tea.Model) tea.Model {
	return &terminal{model: base.(*model)}
}

type region int

const (
	bodyRegion region = iota
	pagesRegion
	actionsRegion
)

type terminal struct {
	*model
	focus region
	index int
}

func (t *terminal) modal() bool {
	m := t.model
	return m.env != nil || m.logs != nil || m.form != nil || m.title != "" || m.composing || m.history.searching || m.images.picker != nil || m.retry != nil || m.live.cancel != nil
}

func (t *terminal) pages() ([]cursorAction, int) {
	m := t.model
	var items []cursorAction
	current := 0
	add := func(label, key string, p page) {
		if m.loc.page == p || p == tasks && m.loc.page == readyTasks {
			current = len(items)
		}
		items = append(items, cursorAction{label, key})
	}
	add("首页", "0", dashboard)
	if len(m.data.projects) > 0 {
		if m.data.chat {
			add("Chat", "c", chatView)
		}
		if m.data.hasSessions {
			add("会话", "h", sessionList)
		}
		add("对话", "1", chat)
		add("问题", "2", questions)
		add("唤醒", "3", timers)
		add("文件", "4", files)
		add("运行", "5", runs)
		if m.data.longWork {
			add("分段", "6", work)
		}
		if m.data.hasTasks {
			add("任务", "7", tasks)
		}
		add("Outbox", "8", outbox)
		add("项目", "P", projects)
		add("线程", "t", threads)
	}
	items = append(items, cursorAction{"退出", "quit"})
	return items, current
}

type button struct{ start, end, index int }

// Use the same terminal cell coordinates for drawing and mouse hit testing.
func strip(items []cursorAction, selected int, focused bool, w int) (string, []button) {
	if len(items) == 0 {
		return "", nil
	}
	selected = min(max(0, selected), len(items)-1)
	width := func(i int) int { return ansi.StringWidth(items[i].label) + 3 }
	start, end := selected, selected+1
	left := w - 4 - width(selected)
	for start > 0 || end < len(items) {
		if start > 0 && (end == len(items) || selected-start <= end-selected) && width(start-1) <= left {
			start--
			left -= width(start)
			continue
		}
		if end < len(items) && width(end) <= left {
			left -= width(end)
			end++
			continue
		}
		break
	}
	var b strings.Builder
	var hits []button
	x := 0
	write := func(s string, i int) {
		n := ansi.StringWidth(s)
		hits = append(hits, button{x, x + n, i})
		b.WriteString(s)
		x += n
	}
	if start > 0 {
		write(violet.Render("‹ "), -1)
	}
	for i := start; i < end; i++ {
		label := " " + items[i].label + " "
		if i == selected && focused {
			label = active.Render("›" + items[i].label + " ")
		} else if i == selected {
			label = violet.Render(label)
		} else {
			label = strong.Render(label)
		}
		write(label, i)
		b.WriteByte(' ')
		x++
	}
	if end < len(items) {
		write(violet.Render(" ›"), -2)
	}
	return b.String(), hits
}

func (t *terminal) bar(r region) (string, []button) {
	items, current := t.pages()
	if r == actionsRegion {
		items, current = t.actions(), 0
	}
	if t.focus == r {
		current = t.index
	}
	return strip(items, current, t.focus == r, t.width-4)
}
func (t *terminal) actions() []cursorAction {
	a := t.cursorActions()
	if t.form != nil {
		a = []cursorAction{{"确认", "enter"}, {"上一步", "shift+tab"}, {"取消", "esc"}}
		switch t.form.GetFocusedField().(type) {
		case *huh.MultiSelect[string]:
			a = append(a, cursorAction{"选择 / 取消", "space"})
		case *huh.Select[string]:
			a = append(a, cursorAction{"搜索", "/"})
		case *huh.Confirm:
			a = []cursorAction{{"取消", "esc"}, {"确认", "y"}, {"否", "n"}}
		case *huh.Text:
			a = append(a, cursorAction{"换行", "ctrl+j"})
		}
		if t.live.reload != nil {
			a = append(a, cursorAction{"重新读取", "ctrl+r"})
		}
	}
	if !t.modal() && t.loc.page == dashboard && len(t.data.projects) > 0 && t.data.hasTasks && t.data.chat {
		if len(a) > 0 && a[0].key == "c" {
			a = a[1:]
		}
		a = append([]cursorAction{{"新对话", "c"}, {"长程开发", "plan"}}, a...)
	}
	return a
}

func (t *terminal) View() tea.View {
	m := t.model
	v := m.View()
	v.MouseMode = tea.MouseModeCellMotion
	if m.width < 36 || m.height < 12 {
		return v
	}
	rows := strings.Split(v.Content, "\n")
	if len(rows) < m.height {
		return v
	}
	w := m.width - 4
	row := func(i int, s string) { rows[i] = "  " + ansi.Truncate(s, w, "…") }
	if !t.modal() {
		nav, _ := t.bar(pagesRegion)
		row(1, nav)
	}
	if t.modal() && m.env == nil && m.logs == nil && m.title == "" {
		title := "操作"
		switch {
		case m.images.picker != nil:
			title = "添加图片"
		case m.form != nil:
			title = "填写信息"
		case m.history.searching:
			title = "搜索会话"
		case m.composing:
			title = "编辑消息"
			if m.activeChatRun() != "" {
				title = "Enter 之后发送 · Tab 选择插话"
			}
		case m.live.cancel != nil:
			title = "读取配置"
		case m.retry != nil:
			title = "请求未完成"
		}
		row(1, violet.Render(title))
	}
	bar, _ := t.bar(actionsRegion)

	hint := "← → 选择页面   ↑ ↓ 移动   Tab 操作   Enter 确认   Esc 返回"
	if w < 60 {
		hint = "←→ 页面  Tab 操作  Enter 确认"
	}
	switch {
	case m.env != nil:
		for i := 0; i < len(m.env.envHints(w)); i++ {
			row(m.height-1-i, "")
		}
		hint = one(m.env.notice)
		if m.env.uncertain {
			hint = "结果未知，请先刷新核实"
		}
		if hint == "" {
			hint = "↑ ↓ 移动   Enter 确认   Tab 操作   Esc 返回"
		}
	case m.problem != "":
		hint = gold.Render(one(m.problem))
	case m.busy:
		hint = "正在提交…"
	case m.form != nil:
		hint = "方向键选择   Enter 确认   Tab 操作   Esc 返回"
		if errs := m.form.Errors(); len(errs) > 0 {
			hint = gold.Render(one(errs[0].Error()))
		}
	case m.images.picker != nil:
		hint = "方向键选择图片   Enter 添加   Tab 操作"
	case m.composing:
		hint = m.input.View()
		if len(m.images.files) > 0 {
			hint = "已附图片  " + hint
		}
		if m.images.hint != "" {
			hint = one(m.images.hint) + "  " + hint
		}
	case m.history.searching:
		hint = m.history.filter.View()
	case m.notice != "":
		hint = one(m.notice)
	case t.modal():
		hint = "↑ ↓ 移动   Tab 操作   Enter 确认   Esc 返回"
	}
	if t.focus != bodyRegion && !m.composing {
		hint = "← → 移动   Enter 确认   Esc 返回"
	}
	row(m.height-2, hint)
	row(m.height-1, bar)
	v.Content = strings.Join(rows, "\n")
	return v
}

func (t *terminal) forward(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := t.model.Update(msg)
	return t, cmd
}
func actionKey(s string) tea.KeyPressMsg {
	special := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEsc, "tab": tea.KeyTab, "space": tea.KeySpace, "up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown}
	if code, ok := special[s]; ok {
		return tea.KeyPressMsg{Code: code}
	}
	if s == "shift+tab" {
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	}
	if strings.HasPrefix(s, "ctrl+") {
		return tea.KeyPressMsg{Code: rune(s[5]), Mod: tea.ModCtrl}
	}
	if s == "P" {
		return tea.KeyPressMsg{Code: 'p', Text: "P", Mod: tea.ModShift}
	}
	return tea.KeyPressMsg{Code: []rune(s)[0], Text: s}
}
func (t *terminal) activate(r region, i int) (tea.Model, tea.Cmd) {
	items, _ := t.pages()
	if r == actionsRegion {
		items = t.actions()
	}
	if i < 0 || i >= len(items) {
		return t, nil
	}
	t.focus, t.index = bodyRegion, 0
	key := items[i].key
	if r == pagesRegion {
		if t.modal() {
			return t, nil
		}
		switch key {
		case "quit":
			return t, tea.Quit
		case "c":
			return t, t.openChat()
		case "h":
			return t, t.openHistory()
		case "t":
			return t, t.goTo(threads)
		case "P":
			t.projectHome = true
			return t, t.goTo(projects)
		case "7":
			return t, t.goTo(tasks)
		case "8":
			return t, t.goTo(outbox)
		case "1", "2", "3", "4", "5", "6":
			return t, t.goTo(page(key[0] - '1'))
		}
	}
	switch key {
	case "chat-steer":
		if run := t.activeChatRun(); run != "" && !t.images.reading {
			return t, t.chatSendTo(run)
		}
		return t, nil
	case "queue-cancel":
		return t, t.chooseQueuedMessage("cancel")
	case "queue-now":
		return t, t.chooseQueuedMessage("now")
	case "plan":
		cmd := t.beginChat(t.loc.project)
		t.input.SetValue("请在当前项目用 Baton 管理长程开发，拆分任务和依赖，设置验收，完成或阻塞时唤醒本会话汇报。目标是")
		t.input.CursorEnd()
		return t, cmd
	}

	return t.forward(actionKey(key))
}
func (t *terminal) focusBar(r region) {
	t.focus, t.index = r, 0
	if r == pagesRegion {
		_, t.index = t.pages()
	}
}
func (t *terminal) pointer(v tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if v.Button != tea.MouseLeft {
		return t, nil
	}
	m := t.model
	if v.Y == m.height-1 || v.Y == 1 && !t.modal() {
		r := actionsRegion
		if v.Y == 1 {
			r = pagesRegion
		}
		_, hits := t.bar(r)
		for _, h := range hits {
			if v.X-2 < h.start || v.X-2 >= h.end {
				continue
			}
			if h.index >= 0 {
				return t.activate(r, h.index)
			}
			t.focus = r
			if h.index == -1 {
				t.index = hits[1].index - 1
			} else {
				t.index = hits[len(hits)-2].index + 1
			}
			break
		}
		return t, nil
	}
	t.focus = bodyRegion
	if v.Y < 3 || v.Y >= m.height-3 {
		return t, nil
	}
	if m.form != nil {
		if field, ok := m.form.GetFocusedField().(*huh.Select[string]); ok && !field.GetFiltering() {
			rows := strings.Split(ansi.Strip(m.form.View()), "\n")
			if v.Y-3 >= len(rows) || strings.TrimSpace(rows[v.Y-3]) == "" {
				return t, nil
			}
			for y, line := range rows {
				if strings.HasPrefix(strings.TrimSpace(line), "› ") {
					delta := v.Y - 3 - y
					if delta == 0 {
						return t.forward(actionKey("enter"))
					}
					dir := "down"
					if delta < 0 {
						dir = "up"
						delta = -delta
					}
					// A click moves the highlight, confirmation remains explicit.
					for range delta {
						m.Update(actionKey(dir))
					}
					return t, nil
				}
			}
		}
		if _, ok := m.form.GetFocusedField().(*huh.Confirm); ok {
			lines := strings.Split(m.form.View(), "\n")
			if v.Y-3 < len(lines) {
				line := ansi.Strip(lines[v.Y-3])
				for _, choice := range []struct{ name, key string }{{"确认", "y"}, {"返回", "n"}, {"是", "y"}, {"否", "n"}} {
					pos := strings.Index(line, " "+choice.name+" ")
					if pos >= 0 {
						x := ansi.StringWidth(line[:pos])
						if v.X-2 >= x && v.X-2 < x+ansi.StringWidth(choice.name)+2 {
							return t.forward(actionKey(choice.key))
						}
					}
				}
			}
		}
		return t, nil
	}
	if m.env != nil {
		e := m.env
		if e.form != nil || e.confirm != "" || e.preview != nil || e.pending != "" {
			return t, nil
		}
		rows := strings.Split(ansi.Strip(t.View().Content), "\n")
		for i, row := range rows {
			if strings.HasPrefix(strings.TrimSpace(row), "› ") {
				idx := e.cursor + v.Y - i
				if idx >= 0 && idx < len(e.rows) && strings.Contains(rows[v.Y], e.rows[idx].Key) {
					e.cursor = idx
					e.visible = false
					return t, nil
				}
			}
		}
		return t, nil
	}
	if m.title != "" || m.composing || m.history.searching || m.images.picker != nil || !m.ready {
		return t, nil
	}
	if m.logs == nil && m.loc.page == dashboard {
		rows := strings.Split(ansi.Strip(t.View().Content), "\n")
		hit := func(s string) bool {
			at := strings.Index(rows[v.Y], s)
			if at < 0 {
				return false
			}
			x := ansi.StringWidth(rows[v.Y][:at])
			return v.X >= x && v.X < x+ansi.StringWidth(s)
		}
		if v.Y == 3 && m.data.hasOverview && hit("项目摘要") {
			return t.forward(actionKey("o"))
		}
		if v.Y >= m.height-7 && !strings.Contains(rows[v.Y], "│") && !strings.Contains(rows[v.Y], "▌") {
			for _, a := range []cursorAction{{"切换项目", "P"}, {"新对话", "c"}, {"历史会话", "h"}, {"新建项目", "n"}, {"Outbox", "8"}, {"任务管理", "7"}, {"日志", "l"}, {"环境变量", "e"}, {"工作区", "b"}} {
				if hit(a.label) {
					return t.forward(actionKey(a.key))
				}
			}
		}
		return t, nil
	}
	if m.logs == nil && (m.loc.page == chat || m.loc.page == chatView) {
		return t, nil
	}
	top := 3
	if m.loc.page == sessionList && m.logs == nil {
		top++
	}
	if v.Y <= top {
		return t, nil
	}
	// Bubbles renders the selected row in the same style as the active page.
	selected := strings.Split(active.Render("X"), "X")[0]
	lines := strings.Split(m.grid.View(), "\n")
	if v.Y-top >= len(lines) || strings.TrimSpace(ansi.Strip(lines[v.Y-top])) == "" {
		return t, nil
	}
	for y, row := range lines {
		if y > 0 && strings.Contains(row, selected) {
			delta := v.Y - top - y
			if delta < 0 {
				m.grid.MoveUp(-delta)
			} else if delta > 0 {
				m.grid.MoveDown(delta)
			}
			return t.forward(actionKey("enter"))
		}
	}
	return t, nil
}

func (t *terminal) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m := t.model
	switch ev := msg.(type) {
	case loaded:
		// A poll can insert or remove Chat actions while the cursor is on
		// the bar. Keep the selected action, not its old column.
		if t.focus == actionsRegion && m.loc.page == chatView && m.form == nil {
			items := t.actions()
			if t.index >= 0 && t.index < len(items) {
				key := items[t.index].key
				_, cmd := t.forward(ev)
				t.index = slices.IndexFunc(t.actions(), func(a cursorAction) bool { return a.key == key })
				if t.index < 0 {
					t.focusBar(bodyRegion)
				}
				return t, cmd
			}
		}
	case tea.MouseWheelMsg:
		if ev.Button == tea.MouseWheelUp {
			return t.Update(actionKey("up"))
		}
		if ev.Button == tea.MouseWheelDown {
			return t.Update(actionKey("down"))
		}
		return t, nil
	case tea.MouseClickMsg:
		if m.busy || m.width < 36 || m.height < 12 {
			return t, nil
		}
		return t.pointer(ev)
	case tea.MouseMsg:
		return t, nil
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return t.forward(msg)
	}
	k := key.String()
	if k == "esc" && (m.width < 36 || m.height < 12) {
		return t, tea.Quit
	}
	if m.busy || m.width < 36 || m.height < 12 {
		return t, nil
	}
	if t.focus == pagesRegion && t.modal() {
		t.focus = bodyRegion
	}
	if k == "tab" || k == "shift+tab" {
		switch t.focus {
		case bodyRegion:
			t.focusBar(actionsRegion)
		case actionsRegion:
			if t.modal() {
				t.focus = bodyRegion
			} else {
				t.focusBar(pagesRegion)
			}
		case pagesRegion:
			t.focus = bodyRegion
		}
		return t, nil
	}
	if t.focus != bodyRegion {
		items, _ := t.pages()
		if t.focus == actionsRegion {
			items = t.actions()
		}
		if len(items) == 0 {
			t.focus = bodyRegion
			return t, nil
		}
		switch k {
		case "left":
			t.index = (t.index + len(items) - 1) % len(items)
		case "right":
			t.index = (t.index + 1) % len(items)
		case "home":
			t.index = 0
		case "end":
			t.index = len(items) - 1
		case "enter":
			return t.activate(t.focus, t.index)
		case "esc", "up", "down":
			t.focus = bodyRegion
		}
		return t, nil
	}
	if k == "esc" {

		if t.modal() || m.loc.page == sessionList || m.loc.page == timers && m.wakeThread != "" {
			return t.forward(msg)
		}
		if m.loc.page == dashboard {
			t.focusBar(pagesRegion)
			return t, nil
		}
		if m.loc.page == chatView {
			return t.forward(msg)
		}
		return t.forward(actionKey("0"))
	}

	editing := m.composing && m.images.picker == nil || m.history.searching || m.env != nil && m.env.form != nil && m.env.confirm == ""
	if m.form != nil {
		switch m.form.GetFocusedField().(type) {
		case *huh.Input, *huh.Text:
			editing = true
		}
		if s, ok := m.form.GetFocusedField().(*huh.Select[string]); ok {
			editing = s.GetFiltering()
		}
	}
	if editing {
		if key.Mod&tea.ModCtrl != 0 {
			return t, nil
		}
		return t.forward(msg)
	}
	if !t.modal() && (k == "left" || k == "right" || k == "home" || k == "end") {
		t.focusBar(pagesRegion)
		return t.Update(msg)
	}
	if !t.modal() && m.loc.page == dashboard {
		switch k {
		case "down":
			t.focusBar(actionsRegion)
		case "up":
			t.focusBar(pagesRegion)
		case "enter":
			return t.activate(actionsRegion, 0)
		}
		return t, nil
	}
	if m.env != nil && m.env.confirm != "" {
		if k == "left" || k == "right" || k == "up" || k == "down" {
			t.focusBar(actionsRegion)
		}
		return t, nil
	}
	switch k {
	case "up", "down", "left", "right", "enter", "pgup", "pgdown", "home", "end", "space", " ":
		return t.forward(msg)
	}
	return t, nil
}
