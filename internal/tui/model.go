package tui

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"alwayson/internal/core"
	"charm.land/bubbles/v2/table"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
)

type model struct {
	live                  discoveryView
	history               historyView
	currentChat           map[string]string
	projectHome           bool
	startTyping           bool
	images                imageDraft
	thumbs                thumbnails
	api                   client
	env                   *environment
	logs                  *logBrowser
	loc                   location
	data                  snapshot
	width, height         int
	generation            uint64
	loading, ready, busy  bool
	problem, notice       string
	input                 textinput.Model
	composing             bool
	grid                  table.Model
	keys                  []string
	scroll                viewport.Model
	form                  *huh.Form
	finish                func() tea.Cmd
	title                 string
	detail                func(int) string
	file                  *document
	retry                 *action
	selections            map[string]core.Execution
	wakeThread, wakeFocus string
	chatBack              location
	rawChat               bool
	chatCache             map[chatRenderKey]string
}

type poll struct{}
type settled struct{ loc location }
type loaded struct {
	gen  uint64
	data snapshot
	err  error
}
type action struct {
	method, path string
	body         any
	next         location
	note         string
}
type result struct {
	op  action
	err error
}
type opened struct {
	doc document
	err error
}

func New(server string) tea.Model {
	input := textinput.New()
	input.Prompt = "› "
	input.Placeholder = "输入消息，Enter 发送"
	input.CharLimit = 16000
	input.SetVirtualCursor(true)
	return &model{
		api: client{strings.TrimRight(server, "/"), &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}},
		loc: location{thread: "main"}, width: 80, height: 24,
		input: input, scroll: viewport.New(), selections: map[string]core.Execution{},
	}
}
func tick() tea.Cmd {
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return poll{} })
}
func (m *model) Init() tea.Cmd { return tea.Batch(m.refresh(), tick()) }

func (m *model) refresh() tea.Cmd {
	m.generation++
	m.loading = true
	gen, where, api := m.generation, m.loc, m.api
	return func() tea.Msg {
		s, err := api.read(where)
		return loaded{gen, s, err}
	}
}
func (m *model) navigate(where location) tea.Cmd {
	m.clearEnvironment()
	m.logs = nil
	if where.page != timers || where.project != m.loc.project {
		m.wakeThread, m.wakeFocus = "", ""
	}
	m.ready = false
	m.keys = nil
	m.title, m.detail = "", nil
	m.file = nil
	if where.project != m.loc.project || where.thread != m.loc.thread || where.page != chatView {
		m.rawChat = false
		m.chatCache = nil
		m.thumbs = thumbnails{}
		m.images = imageDraft{}
	}
	m.startTyping = false
	if where.page == sessionList {
		m.history.visible = nil
	}
	m.loc = where
	return m.refresh()
}
func (m *model) goTo(p page) tea.Cmd {
	l := m.loc
	if l.page == chatView {
		l.thread = m.chatBack.thread
		if l.thread == "" || m.chatBack.project != l.project {
			l.thread = "main"
		}
	}
	l.page = p
	return m.navigate(l)
}
func (m *model) chatAt(thread string) location {
	return location{m.loc.project, thread, chat}
}
func (m *model) openChat() tea.Cmd {
	if m.loc.page != chatView {
		m.chatBack = m.loc
	}
	return m.navigate(m.chatLoc())
}
func (m *model) chatLoc() location {
	thread := m.currentChat[m.loc.project]
	if m.loc.page == chatView {
		thread = m.loc.thread
	}
	if thread == "" {
		thread = chatThread
	}
	return location{m.loc.project, thread, chatView}
}
func (m *model) chatAgent() string { return m.selections[m.agentKey()].Provider }
func (m *model) chatAgentLabel() string {
	if m.data.tunable {
		return m.scopeLabel(m.selections[m.agentKey()])
	}
	if a := m.chatAgent(); a != "" {
		return one(a)
	}
	if m.data.model != "" {
		return "跟随项目 · " + one(m.data.model)
	}
	return "跟随项目"
}
func (m *model) answerNext(thread string) location {
	if m.loc.page == chatView || (m.data.chat && (thread == chatThread || m.currentChat[m.loc.project] == thread)) {
		return location{m.loc.project, thread, chatView}
	}
	return m.chatAt(thread)
}

func (m *model) chatSend() tea.Cmd {
	return m.chatSendTo("")
}

func (m *model) chatSendTo(steerRun string) tea.Cmd {
	if m.data.status.Status == "frozen" {
		m.images.hint = "项目已冻结"
		return nil
	}
	if !m.data.chat {
		m.composing = false
		m.input.Blur()
		m.notice = "当前后端未启用 Agent Chat · GET /health 未返回 chat: true"
		return nil
	}
	text := strings.TrimSpace(m.input.Value())
	if text == "" && len(m.images.files) == 0 {
		return nil
	}
	if len(m.images.files) == 0 && (text == "/resume" || text == "/sessions" || text == "/new") {
		m.composing = false
		m.input.Blur()
		m.input.Reset()
		if text == "/new" {
			return m.beginChat(m.loc.project)
		}
		return m.openHistory()
	}
	body := core.ChatInput{Thread: m.chatLoc().thread, Key: core.ID("chat"), Text: text, SteerRun: steerRun}
	body.Execution = m.selections[m.agentKey()]
	body.Agent = body.Execution.Provider
	body.Execution.Provider = ""
	m.composing = false
	m.input.Blur()
	note := "已发送"
	if steerRun != "" {
		note = "已请求插话"
	} else if m.activeChatRun() != "" {
		note = "已提交，等待发送"
	}
	if len(m.images.files) > 0 {
		post := imagePost{chat: body, files: m.images.files}
		m.images.files = nil
		return m.post("chat", post, m.chatLoc(), note)
	}
	return m.post("chat", body, m.chatLoc(), note)
}
func (m *model) send(op action) tea.Cmd {
	if m.busy {
		return nil
	}
	switch op.body.(type) {
	case core.WakeupSpec, wakeupUpdate, wakeupRevision:
		if !m.data.hasSubscriptions && subscriptionWrite(op) {
			m.retry = nil
			m.notice = "当前后端未启用订阅"
			return nil
		}
		if !m.data.hasWakeups {
			m.retry = nil
			m.notice = "当前后端未启用唤醒"
			return nil
		}
	case core.TaskSpec, core.TaskPatch, core.TaskAction:
		if !m.data.hasTasks {
			m.retry = nil
			m.notice = tasksDisabled
			return nil
		}
		if !m.data.hasTaskVerification && verificationWrite(op.body) {
			m.retry = nil
			m.notice = "当前后端未启用 Bash 验收，请刷新"
			return nil
		}
	}
	if m.data.status.Status == "frozen" && op.path != "/projects" {
		m.notice = "项目已冻结，请先在控制台核实并接管"
		return nil
	}
	m.busy = true
	m.generation++ // ignore reads started before this write
	m.loading = false
	m.retry = nil
	api := m.api
	return func() tea.Msg {
		if post, ok := op.body.(imagePost); ok {
			return result{op, api.postImages(op.next, post)}
		}
		err := api.do(context.Background(), op.method, op.path, op.body, nil)
		return result{op, err}
	}
}
func (m *model) post(tail string, body any, next location, note string) tea.Cmd {
	return m.send(action{"POST", m.loc.path(tail), body, next, note})
}
func (m *model) event(demo bool) tea.Cmd {
	e := core.Event{Source: "tui", Thread: m.loc.thread, Key: core.ID("msg"), Type: "user.message", Payload: map[string]any{}}
	if demo {
		if m.data.model != "demo" {
			return nil
		}
		e.Type = "demo.quote"
	} else {
		text := strings.TrimSpace(m.input.Value())
		if text == "" {
			return nil
		}
		e.Payload["text"] = text
		m.composing = false
		m.input.Blur()
	}
	return m.post("events", e, m.loc, "已投递")
}
func (m *model) openFile(doc core.Document) tea.Cmd {
	m.busy = true
	path := m.loc.path("file?path=" + url.QueryEscape(doc.Path))
	api := m.api
	return func() tea.Msg {
		var f document
		err := api.do(context.Background(), "GET", path, nil, &f)
		if err == nil && (doc.Revision != f.File.Revision || doc.SHA != f.File.SHA) {
			err = fmt.Errorf("文件版本有变，请刷新后重试")
		}
		return opened{f, err}
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.env != nil {
		return m, m.updateEnvironment(msg)
	}
	if _, resize := msg.(tea.WindowSizeMsg); m.logs != nil && !resize {
		return m, m.updateLogs(msg)
	}
	switch v := msg.(type) {
	case discoveryResult:
		return m, m.discovered(v)
	case stagedImages:
		m.images.finish(v)
		return m, nil
	case galleryDone:
		if v.err != nil {
			m.notice = one(v.err.Error())
		}
		return m, m.refresh()
	case thumbsReady:
		if v.loc == m.loc && v.width == m.thumbs.width {
			m.thumbs.loading = false
			if m.thumbs.cards == nil {
				m.thumbs.cards = map[string]string{}
			}
			for id, body := range v.cards {
				m.thumbs.cards[id] = body
			}
			m.layout(false)
			return m, m.previewImages()
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		m.input.SetWidth(max(12, m.width-10))
		if m.images.picker != nil {
			m.images.picker.SetHeight(max(2, m.height-11))
		}
		m.layout(false)
		return m, m.previewImages()
	case poll:
		if m.live.cancel != nil || m.busy || m.loading || m.form != nil || m.title != "" {
			return m, tick()
		}
		return m, tea.Batch(m.refresh(), tick())
	case settled:
		if m.live.cancel == nil && v.loc == m.loc && !m.busy && m.form == nil && m.title == "" {
			return m, m.refresh()
		}
		return m, nil
	case loaded:
		if v.gen != m.generation {
			return m, nil
		}
		m.loading = false
		if v.err != nil {
			m.problem = v.err.Error()
			return m, nil
		}
		first := !m.ready
		m.data, m.ready, m.problem = v.data, true, ""
		if !m.data.hasWakeups {
			m.wakeThread, m.wakeFocus = "", ""
		}
		if m.loc.page == timers && m.wakeThread != "" {
			m.data.wakeups = slices.DeleteFunc(m.data.wakeups, func(r core.Wakeup) bool { return r.Thread != m.wakeThread })
			m.data.timers = slices.DeleteFunc(m.data.timers, func(t core.Timer) bool { return t.Thread != m.wakeThread })
		}
		if first && m.loc.page == chatView {
			if _, ok := m.selections[m.agentKey()]; !ok {
				for _, e := range v.data.thread.Events {
					if e.Source == "chat" && e.ChatAgent != "" {
						m.remember(core.ChatSession{ProjectID: m.loc.project, Thread: m.loc.thread, Agent: e.ChatAgent, Execution: e.Execution})
						break
					}
				}
			}
		}
		if len(v.data.projects) == 0 && m.loc.page != dashboard {
			m.loc = location{thread: "main", page: projects}
		} else if m.loc.project == "" {
			m.loc.project = v.data.status.ID
		}
		m.layout(first)
		if m.startTyping && m.loc.page == chatView && m.data.chat {
			m.startTyping = false
			m.composing = true
			m.input.Placeholder = "输入消息，/resume 查看会话，Esc 返回"
			return m, m.input.Focus()
		}
		return m, m.previewImages()
	case result:
		m.busy = false
		if v.err != nil {
			// Queue mutations have no idempotency key. Re-read the thread
			// before offering actions on messages that may have moved on.
			if _, ok := v.op.body.(chatQueueRequest); ok {
				m.notice = "请核对消息队列 · " + one(v.err.Error())
				return m, m.navigate(m.loc)
			}
			m.notice = "提交失败 · " + v.err.Error()
			if strings.Contains(v.err.Error(), "-long-work") {
				m.notice = "此服务未开启长程任务 · 启动后端时加 -long-work"
			}
			// Retrying an ambiguous write must reuse the original idempotency
			// key, timer version and question revision.
			m.retry = &v.op
			return m, m.refresh()
		}
		if v.op.next.page == timers && m.data.hasWakeups {
			switch body := v.op.body.(type) {
			case core.WakeupSpec:
				m.wakeFocus = wakeupRowKey(body.Key)
				if m.wakeThread != body.Thread {
					m.wakeThread = ""
				}
			case map[string]any:
				m.wakeFocus, _ = body["key"].(string)
			default:
				if i := m.grid.Cursor(); i >= 0 && i < len(m.keys) {
					m.wakeFocus = m.keys[i]
				}
			}
		}
		m.notice = v.op.note
		m.input.Reset()
		m.input.Placeholder = "输入消息，Enter 发送"
		return m, tea.Batch(m.navigate(v.op.next), tea.Tick(350*time.Millisecond, func(time.Time) tea.Msg { return settled{v.op.next} }))
	case wakeupOpened:
		m.busy = false
		if v.err != nil {
			m.notice = one(v.err.Error())
			return m, m.refresh()
		}
		if v.history {
			m.show("唤醒历史 · "+one(v.key), func(w int) string { return wakeupHistory(v.receipts, w) })
		} else {
			// Use the revision just displayed even before the next poll finishes.
			if i := slices.Index(m.keys, wakeupRowKey(v.key)); i >= 0 && i < len(m.data.wakeups) {
				m.data.wakeups[i] = v.explanation.Rule
			}
			m.show("唤醒详情 · "+one(v.key), func(w int) string { return wakeupDetail(v.explanation, w) })
		}
		return m, nil
	case overviewOpened:
		m.busy = false
		if v.err != nil {
			m.title, m.detail = "", nil
			m.notice = one(v.err.Error())
			return m, m.refresh()
		}
		m.show(overviewTitle, v.data.detail)
		return m, nil
	case taskOpened:
		m.busy = false
		if v.err != nil {
			m.notice = one(v.err.Error())
			return m, m.refresh()
		}
		// Keep the version and lease shown in the detail until the list
		// refresh completes, even if the user immediately starts an edit.
		if i := slices.Index(m.keys, v.task.ID); i >= 0 && i < len(m.data.tasks) {
			m.data.tasks[i] = v.task
		}
		m.show(taskDetailTitle, func(w int) string { return taskDetail(v.task, w) })
		return m, nil
	case opened:
		m.busy = false
		if v.err != nil {
			m.notice = v.err.Error()
			return m, m.refresh()
		}
		m.file = &v.doc
		m.show(v.doc.File.Path, nil)
		return m, nil
	}
	key, pressed := msg.(tea.KeyPressMsg)
	if pressed && key.String() == "ctrl+c" {
		m.stopDiscovery()
		return m, tea.Quit
	}
	if m.live.cancel != nil {
		if pressed && (key.String() == "esc" || key.String() == "q") {
			m.stopDiscovery()
			if m.title == quotaTitle {
				m.title, m.detail = "", nil
			}
			m.layout(false)
			if m.composing {
				return m, m.input.Focus()
			}
		}
		return m, nil
	}
	if m.busy {
		return m, nil
	}
	if m.form != nil {
		if pressed && m.live.back != nil {
			field := m.form.GetFocusedField().GetKey()
			if key.String() == "ctrl+r" && m.live.reload != nil {
				reload := m.live.reload
				m.live.back, m.live.reload = nil, nil
				m.form, m.finish = nil, nil
				m.layout(false)
				return m, reload()
			}
			if key.String() == "shift+tab" && (field == "model-list" || field == "model-input" && m.live.noModels) {
				back := m.live.back
				m.live.back, m.live.reload = nil, nil
				return m, back()
			}
		}
		if pressed && key.String() == "esc" {
			m.live.back, m.live.reload = nil, nil
			m.form, m.finish = nil, nil
			m.layout(false)
			return m, nil
		}
		_, cmd := m.form.Update(msg)
		if m.form.State == huh.StateCompleted {
			done := m.finish
			m.live.back, m.live.reload = nil, nil
			m.form, m.finish = nil, nil
			if m.loc.page.isTasks() || m.loc.page == timers {
				m.layout(false)
			}
			return m, done()
		}
		return m, cmd
	}
	if m.loc.page == sessionList && m.history.searching && m.title == "" {
		return m, m.searchInput(msg)
	}
	if m.composing && m.loc.page == chatView && pressed && key.String() == "ctrl+g" && m.images.picker == nil && !m.images.reading && m.data.tunable {
		return m, m.withAgents(m.adjustChat)
	}
	if m.composing && m.loc.page == chatView && pressed && key.String() == "ctrl+r" && m.input.Value() == "" && len(m.images.files) == 0 && !m.images.reading && m.images.picker == nil {
		m.composing = false
		m.input.Blur()
		return m, m.openHistory()
	}
	if cmd, handled := m.imageKeys(msg); handled {
		return m, cmd
	}
	if m.composing {
		if pressed {
			switch key.String() {
			case "enter":
				if m.loc.page == chatView {
					return m, m.chatSend()
				}
				return m, m.event(false)
			case "esc":
				m.composing = false
				m.input.Blur()
				m.input.Placeholder = "输入消息，Enter 发送"
				m.input.Reset()
				return m, nil
			}
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	if !pressed {
		return m, nil
	}
	k := key.String()
	if k == "q" {
		return m, tea.Quit
	}
	if m.retry != nil {
		switch k {
		case "r":
			return m, m.send(*m.retry)
		case "esc":
			m.retry = nil
			m.notice = ""
			m.input.Reset()
		}
		return m, nil
	}
	if m.title != "" {
		if m.loc.page == runs && m.data.hasTasks && k == "7" {
			return m, m.goTo(tasks)
		}
		if m.title == taskDetailTitle && k == "3" && m.data.hasWakeups {
			return m, m.openTaskWakeup()
		}
		if m.title == taskDetailTitle && k == "2" {
			return m, m.goTo(questions)
		}
		if m.title == quotaTitle && k == "r" {
			return m, m.discover("quota", "", nil)
		}
		if m.title == overviewTitle && m.loc.page == dashboard && k == "r" {
			return m, m.openOverview()
		}
		if m.title == overviewTitle && m.loc.page == dashboard && k == "e" {
			return m, m.openEnvironment()
		}
		if k == "esc" || k == "enter" || k == "?" {
			m.title, m.detail, m.file = "", nil, nil
			m.layout(!m.loc.page.isTasks() && m.loc.page != timers)
			return m, m.refresh()
		}
		m.scroll, _ = m.scroll.Update(key)
		return m, nil
	}
	m.notice = ""
	switch k {
	case "u":
		if m.ready && m.data.discovery {
			return m, m.discover("quota", "", nil)
		}
		m.notice = "当前后端未开启实时发现"
		return m, nil
	case "?":
		m.show("键盘操作", func(w int) string {
			help := helpText
			if m.data.hasWakeups {
				if m.data.hasSubscriptions {
					help = subscriptionHelp + "\n\n" + help
				}
				help = wakeupHelp + "\n\n" + help
			}
			if m.data.hasTasks {
				help = m.taskHelp(w) + "\n\n" + help
			}
			if m.data.hasOverview && m.loc.project != "" {
				help = "仪表盘按 o 查看当前项目摘要，r 刷新，Esc 返回。\n\n" + help
			}
			if m.data.environment != 0 && m.loc.project != "" {
				help = environmentHelp(m.data.environment) + "\n\n" + help
			}
			if m.data.logsAvailable() {
				help = m.data.logHelp() + "\n\n" + help
			}
			return help
		})
		return m, nil
	case "r":
		m.thumbs = thumbnails{}
		return m, m.refresh()
	case "p", "P":
		if k == "p" && m.ready && m.subscriptionSelected() {
			return m, m.wakeupKey(k)
		}
		m.projectHome = m.loc.page == dashboard || m.loc.page == sessionList
		return m, m.goTo(projects)
	case "0":
		return m, m.navigate(location{m.loc.project, "main", dashboard})
	}
	if !m.ready {
		return m, nil
	}
	if m.loc.page == dashboard && k == "l" && m.data.logsAvailable() {
		m.logs = &logBrowser{system: !m.data.projectLogs()}
		return m, m.readLogs(0)
	}
	if len(m.data.projects) == 0 {
		if k == "n" || k == "enter" || k == "c" {
			return m, m.createProject()
		}
		return m, nil
	}
	if k == "8" {
		return m, m.goTo(outbox)
	}
	if k == "7" {
		if !m.data.hasTasks {
			m.notice = tasksDisabled
			return m, nil
		}
		return m, m.goTo(tasks)
	}
	if m.loc.page == sessionList {
		return m, m.historyKeys(k, key)
	}
	if m.data.hasWakeups {
		switch m.loc.page {
		case chatView:
			if k == "w" {
				m.wakeThread = m.loc.thread
				return m, m.goTo(timers)
			}
		case timers:
			switch k {
			case "b":
				if m.data.hasSubscriptions {
					return m, m.newSubscription()
				}
				return m, nil
			case "w":
				return m, m.newWakeup()
			case "esc":
				if m.wakeThread != "" {
					return m, m.navigate(location{m.loc.project, m.wakeThread, chatView})
				}
			case "f":
				m.wakeThread = ""
				return m, m.goTo(timers)
			case "e", "!", "v":
				return m, m.wakeupKey(k)
			}
		case tasks, readyTasks:
			if k == "3" {
				return m, m.openTaskWakeup()
			}
		}
	}
	if m.loc.page.isTasks() {
		switch k {
		case "enter", "f", "n", "e", "d", "b", "y", "x":
			return m, m.taskKey(k)
		}
	}
	if k == "h" || k == "ctrl+r" {
		return m, m.openHistory()
	}
	if m.loc.page == dashboard {
		switch k {
		case "e":
			return m, m.openEnvironment()
		case "o":
			return m, m.openOverview()
		case "b":
			return m, m.configureWorkspace()
		case "c":
			return m, m.beginChat(m.loc.project)
		case "enter":
			return m, m.recentChat()
		case "n":
			return m, m.createProject()
		case "esc":
			return m, nil
		}
	}
	switch k {
	case "1", "2", "3", "4", "5", "6":
		return m, m.goTo(page(k[0] - '1'))
	case "c":
		return m, m.openChat()
	case "m":
		if m.loc.page == chatView && m.data.chat {
			m.rawChat = !m.rawChat
			m.layout(false)
			return m, m.previewImages()
		}
		return m, nil
	case "tab", "right", "shift+tab", "left":
		order := []page{chat, chatView, questions, timers, files, runs, work}
		if m.data.hasTasks {
			order = append(order, tasks)
		}
		order = append(order, outbox)
		at := slices.Index(order, m.loc.page)
		if m.loc.page == readyTasks {
			at = slices.Index(order, tasks)
		}
		step := 1
		if k == "shift+tab" || k == "left" {
			step = -1
		}
		if at < 0 {
			at = 0
		}
		next := order[(at+step+len(order))%len(order)]
		if next == chatView {
			return m, m.openChat()
		}
		return m, m.goTo(next)
	case "esc":
		if m.loc.page == projects && m.projectHome {
			return m, m.navigate(location{m.loc.project, "main", dashboard})
		}
		if m.loc.page == chatView {
			m.retry = nil
			back := m.chatBack
			if back.project != m.loc.project || back.page == chatView || back.project == "" {
				back = location{m.loc.project, "main", chat}
			}
			return m, m.navigate(back)
		}
		return m, m.goTo(chat)
	case "t":
		return m, m.goTo(threads)
	case "g":
		if m.data.tunable {
			switch m.loc.page {
			case chatView:
				return m, m.withAgents(m.adjustChat)
			case work:
				return m, m.withAgents(m.adjustWork)
			case projects:
				m.notice = "先按 Enter 打开项目，再调整配置"
				return m, nil
			default:
				return m, m.withAgents(m.adjustProject)
			}
		}
		if m.loc.page == chatView {
			if !m.data.chat {
				m.notice = "Agent Chat 未启用"
				return m, nil
			}
			return m, m.selectChatAgent()
		}
		return m, m.selectAgent()
	case "s":
		if m.data.status.ID == "" {
			return m, nil
		}
		path, label := "pause", "暂停"
		if m.data.status.Status == "paused" {
			path, label = "resume", "恢复"
		}
		return m, m.confirm(label+"项目「"+one(m.data.status.Title)+"」？", func() tea.Cmd {
			return m.post(path, nil, m.loc, "项目已"+label)
		})
	case "y":
		if m.loc.page == runs && len(m.keys) > 0 {
			i := m.grid.Cursor()
			run := m.data.runs[i]
			if !runNeedsRetry(run) {
				return m, nil
			}
			if run.TaskID != "" {
				m.notice = taskRunRetry
				return m, nil
			}
			for _, newer := range m.data.runs[:i] {
				if newer.EventID == run.EventID {
					m.notice = "此事件已有更新的运行记录"
					return m, nil
				}
			}
			return m, m.confirm("已核实外部操作，使用当前执行器重试此事件？", func() tea.Cmd {
				return m.post("events/"+run.EventID+"/retry", nil, m.loc, "已请求重试")
			})
		}
		if m.loc.page == work && len(m.keys) > 0 {
			w := m.data.works[m.grid.Cursor()]
			if w.State == "failed" && w.FailedEvent != "" {
				return m, m.confirm("核实外部操作后，重试此任务？", func() tea.Cmd {
					return m.post("events/"+w.FailedEvent+"/retry", nil, m.loc, "已请求重试")
				})
			}
		}
	case "a":
		if m.loc.page == chat || m.loc.page == chatView {
			for _, q := range m.data.thread.Questions {
				if q.State == "open" {
					return m, m.answer(q)
				}
			}
		}
		if m.loc.page == questions {
			return m, m.choose("enter")
		}
		return m, m.goTo(questions)
	case "n":
		if m.loc.page == chatView && m.data.chat {
			return m, m.beginChat(m.loc.project)
		}
		switch m.loc.page {
		case projects:
			return m, m.createProject()
		case threads:
			return m, m.newThread()
		case timers:
			return m, m.newTimer()
		case work:
			if !m.data.longWork {
				m.notice = "后端未启用长程任务，启动服务时加 -long-work"
				return m, nil
			}
			return m, m.withAgents(m.newWork)
		}
	}
	if m.loc.page == chat || m.loc.page == chatView {
		switch k {
		case "i", "enter":
			if m.loc.page == chatView && !m.data.chat {
				m.notice = "当前后端未启用 Agent Chat · 无法发送"
				return m, nil
			}
			m.composing = true
			return m, m.input.Focus()
		case "d":
			if m.loc.page != chat {
				m.scroll, _ = m.scroll.Update(key)
				return m, nil
			}
			return m, m.event(true)
		default:
			m.scroll, _ = m.scroll.Update(key)
		}
		return m, nil
	}
	if k == "enter" || k == "x" {
		return m, m.choose(k)
	}
	if len(m.keys) > 0 {
		m.grid, _ = m.grid.Update(key)
	}
	return m, nil
}

func (m *model) show(title string, text func(int) string) {
	m.title, m.detail = title, text
	m.layout(true)
}

func (m *model) choose(key string) tea.Cmd {
	i := m.grid.Cursor()
	if i < 0 || i >= len(m.keys) {
		return nil
	}
	if m.loc.page == timers {
		if i < len(m.data.wakeups) {
			return m.wakeupKey(key)
		}
		i -= len(m.data.wakeups)
	}
	if key == "x" {
		switch m.loc.page {
		case questions:
			q := m.data.questions[i]
			if q.State == "open" {
				return m.confirm("关闭问题「"+one(q.Request.Items[0].Title)+"」？", func() tea.Cmd {
					return m.post("questions/"+q.ID+"/dismiss", map[string]string{"reason": "用户关闭"}, m.loc, "问题已关闭")
				})
			}
		case timers:
			t := m.data.timers[i]
			if t.State == "armed" {
				return m.cancel("取消跟进「"+one(t.Instruction)+"」？", fmt.Sprintf("timers/%s?version=%d", t.ID, t.Version))
			}
		case work:
			w := m.data.works[i]
			if w.State == "ready" || w.State == "waiting_human" {
				return m.cancel("取消任务「"+one(w.Goal)+"」？", "work/"+w.ID)
			}
		}
		return nil
	}
	switch m.loc.page {
	case projects:
		if m.projectHome {
			return m.navigate(location{m.keys[i], "main", dashboard})
		}
		return m.navigate(location{m.keys[i], "main", chat})
	case threads:
		for _, s := range m.data.sessions {
			if s.Thread == m.keys[i] {
				return m.openSession(s)
			}
		}
		if m.keys[i] == chatThread && m.data.chat {
			return m.openChat()
		}
		return m.navigate(m.chatAt(m.keys[i]))
	case files:
		return m.openFile(m.data.docs[i])
	case questions:
		q := m.data.questions[i]
		if q.State == "open" {
			return m.answer(q)
		}
		m.show("问题记录 · #"+q.Thread, func(width int) string { return questionText(q, width) })
	case timers:
		t := m.data.timers[i]
		m.show("定时跟进 · #"+t.Thread, func(width int) string { return timerDetail(t, width) })
	case outbox:
		msg := m.data.messagesOut[i]
		m.show("Outbox · 通知详情", func(width int) string { return outboxDetail(msg, width) })
	case runs:
		run := m.data.runs[i]
		m.show("运行记录 · #"+run.Thread, func(width int) string { return runDetail(run, width) })
	case work:
		w := m.data.works[i]
		m.show("长程任务 · #"+w.Thread, func(width int) string { return workDetail(w, width) })
	}
	return nil
}

// Fixed-width label column shared by detail pages, the sidebar and key-value
// pairs: labels align to an 8-cell left-aligned column using display width
// (ansi.StringWidth), followed by a 2-cell gap. Longer labels keep the gap.
const (
	labelWidth = 8
	labelGap   = 2
)

func fieldRow(label, value string) string {
	gap := labelWidth - ansi.StringWidth(label) + labelGap
	return label + strings.Repeat(" ", max(labelGap, gap)) + value
}

func timerDetail(t core.Timer, width int) string {
	return strings.Join([]string{
		clean(t.Instruction),
		"",
		fieldBlock("定时 ID", t.ID, width),
		fieldBlock("线程", t.Thread, width),
		fieldBlock("状态", state(t.State), width),
		fieldBlock("时间", t.Due.Local().Format(time.DateTime), width),
	}, "\n")
}

func workDetail(w core.Work, width int) string {
	lines := []string{
		clean(w.Goal),
		"",
		fieldBlock("状态", state(w.State), width),
		fieldBlock("步骤", fmt.Sprintf("%d / %d", w.Version, w.MaxSteps), width),
	}
	add := func(label, value string) {
		if clean(value) != "" {
			lines = append(lines, fieldBlock(label, clean(value), width))
		}
	}
	add("执行配置", requestedExecution(w.Execution))
	add("进度", w.Progress)
	add("交付", w.Output)
	add("验收条件", "包含 "+w.Contains)
	add("证据", w.Evidence)
	if w.State == "completed" {
		add("回执", "工作已完成，交付文件通过验收")
	}
	add("错误", w.Error)
	return strings.Join(lines, "\n")
}

const taskRunRetry = "调度器自动重试。到任务页查看最新状态，阻塞时选择重开。"

func runNeedsRetry(run core.Run) bool {
	return run.State == "failed" || run.State == "interrupted" || run.Outcome == "repaired_waiting_retry"
}

func runDetail(run core.Run, width int) string {
	lines := []string{fmt.Sprintf("%s  %s  %s", run.At.Local().Format(time.DateTime), state(run.State), state(run.Outcome)), ""}
	add := func(label, value string) {
		lines = append(lines, fieldBlock(label, value, width))
	}
	if run.TaskID != "" {
		add("任务 ID", one(run.TaskID))
		if runNeedsRetry(run) {
			add("重试", taskRunRetry)
		}
	}
	if run.Agent == "" {
		add("模型", run.Model)
	} else {
		add("执行器", run.Agent)
		if run.Model != run.Agent {
			add("模型", run.Model)
		}
	}
	if run.Session != "" {
		add("会话", run.Session)
	}
	if run.Effort != "" {
		add("推理强度", run.Effort)
	}
	if rt := run.Runtime; rt != nil {
		if rt.Profile != "" {
			add("会话配置", clean(rt.Profile))
		}
		if len(rt.Env) > 0 {
			add("环境变量", clean(strings.Join(rt.Env, ", ")))
		}
		if len(rt.Skills) > 0 {
			add("Skill", clean(strings.Join(slices.Sorted(maps.Keys(rt.Skills)), ", ")))
		}
		if len(rt.MCP) > 0 {
			add("MCP", clean(strings.Join(slices.Sorted(maps.Keys(rt.MCP)), ", ")))
		}
	}
	if run.ScriptID != "" {
		add("脚本", fmt.Sprintf("%s v%d  %s", run.ScriptID, run.ScriptVersion, run.Phase))
		if run.ExitCode != nil {
			add("退出码", fmt.Sprint(*run.ExitCode))
		}
		if run.Truncated {
			lines = append(lines, "输出已截断")
		}
		if run.Stdout != "" {
			lines = append(lines, "标准输出", clean(run.Stdout))
		}
		if run.Stderr != "" {
			lines = append(lines, "标准错误", clean(run.Stderr))
		}
	}
	if run.Tokens > 0 || run.UsageReported {
		add("Token", fmt.Sprint(run.Tokens))
	} else if run.External {
		add("Token", "无记录")
	}
	if len(run.Drafts) > 0 {
		add("失败草稿", strings.Join(run.Drafts, "、"))
		if run.TaskID == "" {
			lines = append(lines, "若此事件仍失败，核实外部操作后可从最新记录重试。")
		}
	}
	if run.RestoredFrom != "" {
		add("草稿来源", run.RestoredFrom)
	}
	lines = append(lines, fieldBlock("运行", run.ID, width), fieldBlock("事件", run.EventID, width), "", run.Error)
	return strings.Join(lines, "\n")
}

func (m *model) cancel(title, path string) tea.Cmd {
	return m.confirm(title, func() tea.Cmd {
		return m.send(action{"DELETE", m.loc.path(path), nil, m.loc, "已取消"})
	})
}
