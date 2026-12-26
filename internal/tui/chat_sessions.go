package tui

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"alwayson/internal/core"
	"charm.land/bubbles/v2/table"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// A session is keyed by project and thread. Resuming it is a read, never an
// event replay. Only a subsequent send schedules another provider run.
func NewDashboard(server string) tea.Model {
	m := New(server).(*model)
	m.loc.page = dashboard
	return m
}

// Resume opens the session picker, or validates a specific conversation before
// starting the terminal. A typo cannot accidentally create another thread.
func Resume(server, project, thread string) (tea.Model, error) {
	m := NewDashboard(server).(*model)
	m.history.back = m.loc
	if project == "" && thread == "" {
		m.loc.page = sessionList
		return m, nil
	}
	if validID(project) != nil || validID(thread) != nil {
		return nil, fmt.Errorf("请指定有效项目和会话 ID")
	}
	loc := location{project, thread, chatView}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var s core.ChatSession
	if err := m.api.do(ctx, "GET", loc.path("chat/sessions/"+url.PathEscape(thread)), nil, &s); err != nil {
		return nil, fmt.Errorf("无法打开会话 %s/%s · %w", project, thread, err)
	}
	if s.ProjectID != project || s.Thread != thread {
		return nil, fmt.Errorf("返回的会话与请求不匹配")
	}
	m.loc = loc
	m.chatBack = location{project, "main", dashboard}
	m.remember(s)
	return m, nil
}

type historyView struct {
	back        location
	projectOnly bool
	cursorKey   string
	filter      textinput.Model
	searching   bool
	visible     []core.ChatSession
}

func sessionKey(project, thread string) string {
	// The original #chat selection used the bare project key.
	if thread == chatThread {
		return project
	}
	return project + "/" + thread
}
func (m *model) agentKey() string { return sessionKey(m.loc.project, m.loc.thread) }

func (m *model) remember(s core.ChatSession) {
	if m.currentChat == nil {
		m.currentChat = map[string]string{}
	}
	m.currentChat[s.ProjectID] = s.Thread
	if m.selections == nil {
		m.selections = map[string]core.Execution{}
	}
	x := s.Execution
	if s.Agent != "" && s.Agent != "default" {
		x.Provider = s.Agent
	}
	m.selections[sessionKey(s.ProjectID, s.Thread)] = x
}

func (m *model) openSession(s core.ChatSession) tea.Cmd {
	if !m.data.chat {
		m.notice = "此服务未启用 Chat"
		return nil
	}
	if m.loc.page != chatView {
		m.chatBack = m.loc
		if m.loc.page == sessionList {
			m.chatBack.project = s.ProjectID
			m.chatBack.thread = "main"
		}
	}
	m.remember(s)
	return m.navigate(location{s.ProjectID, s.Thread, chatView})
}

func (m *model) beginChat(project string) tea.Cmd {
	if !m.data.chat {
		return m.openChat()
	}
	// Nothing is persisted until the first message is accepted.
	thread := core.ID("chat")[:17]
	cmd := m.openSession(core.ChatSession{ProjectID: project, Thread: thread})
	m.startTyping = true
	return cmd
}

func (m *model) recentChat() tea.Cmd {
	for _, s := range m.data.sessions {
		if s.ProjectID == m.loc.project {
			return m.openSession(s)
		}
	}
	return m.beginChat(m.loc.project)
}

func (m *model) openHistory() tea.Cmd {
	if m.loc.page == sessionList {
		return nil
	}
	if !m.data.hasSessions {
		m.notice = "请连接支持会话列表的本机 Agent 服务"
		return nil
	}
	m.history = historyView{back: m.loc, projectOnly: m.loc.page == chatView}
	if m.loc.page == chatView {
		m.history.cursorKey = m.agentKey()
	}
	return m.navigate(location{m.loc.project, "main", sessionList})
}
func (m *model) fromHistory() tea.Cmd {
	dest := m.history.back
	if dest.project == "" || dest.page == sessionList {
		dest = location{m.loc.project, "main", dashboard}
	}
	if dest.page == chatView && m.chatBack.page == sessionList {
		m.chatBack = location{dest.project, "main", dashboard}
	}
	return m.navigate(dest)
}
func (m *model) selectedSession() (core.ChatSession, bool) {
	i := m.grid.Cursor()
	if i < 0 || i >= len(m.history.visible) {
		return core.ChatSession{}, false
	}
	return m.history.visible[i], true
}
func agentName(s core.ChatSession) string {
	if s.LastAgent != "" {
		return one(s.LastAgent)
	}
	if s.Agent != "" && s.Agent != "default" {
		return one(s.Agent)
	}
	return "跟随项目"
}
func sessionState(s string) string {
	switch s {
	case "ready":
		return "可继续"
	case "pending":
		return "排队中"
	}
	return state(s)
}

func detailLines(h int) int {
	if h < 10 {
		return 2
	}
	return 5
}
func (m *model) buildSessions(w, h int) {
	hist := &m.history
	hist.filter.SetWidth(max(8, w-10))
	selection := hist.cursorKey
	if s, ok := m.selectedSession(); ok && selection == "" {
		selection = sessionKey(s.ProjectID, s.Thread)
	}
	projectNames := map[string]string{}
	for _, p := range m.data.projects {
		projectNames[p.ID] = one(p.Title)
	}
	query := strings.ToLower(strings.TrimSpace(hist.filter.Value()))
	hist.visible = nil
	var rows []table.Row
	var cols []table.Column
	col := func(name string, width int) { cols = append(cols, table.Column{Title: name, Width: width}) }
	titleWidth := w - 14
	if w >= 46 {
		titleWidth -= 10
	}
	if w >= 64 {
		titleWidth -= 13
	}
	if w >= 84 {
		titleWidth -= 20
	}
	if w >= 111 {
		titleWidth -= 23
	}
	col("会话标题", titleWidth)
	if w >= 84 {
		col("项目", 18)
	}
	col("Agent", 10)
	if w >= 111 {
		col("模型", 21)
	}
	if w >= 46 {
		col("状态", 8)
	}
	if w >= 64 {
		col("最近活动", 11)
	}
	selected := 0
	for _, s := range m.data.sessions {
		if hist.projectOnly && s.ProjectID != m.loc.project {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(strings.Join([]string{s.Title, s.Thread, s.ProjectID, projectNames[s.ProjectID], s.LastAgent, s.Agent, s.Model, s.Session}, " ")), query) {
			continue
		}
		if selection == sessionKey(s.ProjectID, s.Thread) {
			selected = len(rows)
		}
		hist.visible = append(hist.visible, s)
		row := table.Row{one(s.Title)}
		if w >= 84 {
			row = append(row, projectNames[s.ProjectID])
		}
		row = append(row, agentName(s))
		if w >= 111 {
			row = append(row, one(s.Model))
		}
		if w >= 46 {
			row = append(row, sessionState(s.State))
		}
		if w >= 64 {
			row = append(row, stamp(s.Updated))
		}
		for i, v := range row {
			row[i] = ansi.Truncate(v, cols[i].Width, "…")
		}
		rows = append(rows, row)
	}
	styles := table.DefaultStyles()
	styles.Header = violet.Padding(0, 1)
	styles.Selected = active
	m.grid = table.New(table.WithColumns(cols), table.WithRows(rows), table.WithStyles(styles), table.WithFocused(true), table.WithWidth(w), table.WithHeight(max(2, h-1-detailLines(h))))
	m.grid.SetCursor(selected)
	hist.cursorKey = ""
}

func (m *model) historyBody(w, h int) string {
	all := "全部项目"
	if m.history.projectOnly {
		all = "当前项目"
	}
	title := fmt.Sprintf("历史会话  ·  %s  ·  %d", all, len(m.history.visible))
	if q := one(m.history.filter.Value()); q != "" {
		title += "    / " + q
	}
	head := violet.Render(ansi.Truncate(title, w, "…"))
	if !m.data.hasSessions {
		return head + "\n\n当前服务未启用会话列表。"
	}
	s, ok := m.selectedSession()
	if !ok {
		return head + "\n\n" + subtle.Render("暂无匹配会话。按 c 开始新对话，Tab 切换范围。")
	}
	d := detailLines(h)
	native := one(s.Session)
	if native == "" {
		native = "未上报"
	}
	last := agentName(s)
	if s.Model != "" && s.Model != last {
		last += "  ·  " + one(s.Model)
	}
	if s.Effort != "" {
		last += "  ·  " + one(s.Effort)
	}
	x := s.Execution
	if s.Agent != "" && s.Agent != "default" {
		x.Provider = s.Agent
	}
	next := requestedExecution(x)
	details := []string{
		fieldRow("项目", one(s.ProjectID)+"   ·   "+fmt.Sprint(s.Turns)+" 轮"),
		fieldRow("会话", "#"+one(s.Thread)),
		fieldRow("上轮执行", last),
		fieldRow("原生会话", native),
		fieldRow("下轮使用", next),
	}
	for i, v := range details {
		details[i] = ansi.Truncate(v, w, "…")
	}
	return head + "\n" + block(m.grid.View(), w, h-1-d) + "\n" + strings.Join(details[:d], "\n")
}

func (m *model) historyKeys(k string, key tea.KeyPressMsg) tea.Cmd {
	hist := &m.history
	s, ok := m.selectedSession()
	switch k {
	case "enter":
		if ok {
			hist.cursorKey = sessionKey(s.ProjectID, s.Thread)
			return m.openSession(s)
		}
	case "c", "n":
		p := m.loc.project
		if ok {
			p = s.ProjectID
		}
		return m.beginChat(p)
	case "esc":
		if hist.filter.Value() != "" {
			hist.filter.Reset()
			m.layout(false)
			return nil
		}
		return m.fromHistory()
	case "tab", "shift+tab":
		hist.projectOnly = !hist.projectOnly
		m.layout(false)
	case "/":
		hist.filter = textinput.New()
		hist.filter.Prompt = "搜索 › "
		hist.filter.Placeholder = "项目、会话、Agent 或模型"
		hist.filter.CharLimit = 160
		hist.filter.SetVirtualCursor(true)
		hist.searching = true
		m.layout(false)
		return hist.filter.Focus()
	case " ", "space":
		if ok {
			m.show("会话详情", func(width int) string {
				fields := [][2]string{{"标题", s.Title}, {"项目", s.ProjectID}, {"会话", s.Thread}, {"上轮执行", agentName(s)}, {"模型", s.Model}, {"推理强度", s.Effort}, {"原生会话", s.Session}, {"运行", s.RunID}, {"轮次", fmt.Sprint(s.Turns)}, {"状态", sessionState(s.State)}, {"最近活动", s.Updated.Local().Format(time.DateTime)}}
				lines := []string{}
				for _, f := range fields {
					if f[1] != "" {
						lines = append(lines, fieldBlock(f[0], one(f[1]), width))
					}
				}
				return strings.Join(lines, "\n")
			})
		}
	default:
		m.grid, _ = m.grid.Update(key)
	}
	return nil
}

func (m *model) searchInput(msg tea.Msg) tea.Cmd {
	hist := &m.history
	if key, ok := msg.(tea.KeyPressMsg); ok && (key.String() == "esc" || key.String() == "enter") {
		if key.String() == "esc" {
			hist.filter.Reset()
		}
		hist.searching = false
		hist.filter.Blur()
		m.layout(false)
		return nil
	}
	var cmd tea.Cmd
	hist.filter, cmd = hist.filter.Update(msg)
	m.layout(false)
	return cmd
}
