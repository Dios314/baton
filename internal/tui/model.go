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
	api                  client
	loc                  location
	data                 snapshot
	width, height        int
	generation           uint64
	loading, ready, busy bool
	problem, notice      string
	input                textinput.Model
	composing            bool
	grid                 table.Model
	keys                 []string
	scroll               viewport.Model
	form                 *huh.Form
	finish               func() tea.Cmd
	detail, title        string
	file                 *document
	retry                *action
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
		input: input, scroll: viewport.New(),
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
	m.ready = false
	m.keys = nil
	m.title, m.detail = "", ""
	m.file = nil
	m.loc = where
	return m.refresh()
}
func (m *model) goTo(p page) tea.Cmd {
	l := m.loc
	l.page = p
	return m.navigate(l)
}
func (m *model) chatAt(thread string) location {
	return location{m.loc.project, thread, chat}
}
func (m *model) send(op action) tea.Cmd {
	if m.busy {
		return nil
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
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		m.input.SetWidth(max(12, m.width-10))
		m.layout(false)
		return m, nil
	case poll:
		if m.busy || m.loading || m.form != nil || m.title != "" {
			return m, tick()
		}
		return m, tea.Batch(m.refresh(), tick())
	case settled:
		if v.loc == m.loc && !m.busy && m.form == nil && m.title == "" {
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
		if len(v.data.projects) == 0 {
			m.loc = location{thread: "main", page: projects}
		} else if m.loc.project == "" {
			m.loc.project = v.data.status.ID
		}
		m.layout(first)
		return m, nil
	case result:
		m.busy = false
		if v.err != nil {
			m.notice = "提交失败 · " + v.err.Error()
			if strings.Contains(v.err.Error(), "-long-work") {
				m.notice = "此服务未开启长程任务 · 启动后端时加 -long-work"
			}
			// Retrying an ambiguous write must reuse the original idempotency
			// key, timer version and question revision.
			m.retry = &v.op
			return m, m.refresh()
		}
		m.notice = v.op.note
		m.input.Reset()
		return m, tea.Batch(m.navigate(v.op.next), tea.Tick(350*time.Millisecond, func(time.Time) tea.Msg { return settled{v.op.next} }))
	case opened:
		m.busy = false
		if v.err != nil {
			m.notice = v.err.Error()
			return m, m.refresh()
		}
		m.file = &v.doc
		m.show(v.doc.File.Path, "")
		return m, nil
	}
	key, pressed := msg.(tea.KeyPressMsg)
	if pressed && key.String() == "ctrl+c" {
		return m, tea.Quit
	}
	if m.busy {
		return m, nil
	}
	if m.form != nil {
		if pressed && key.String() == "esc" {
			m.form, m.finish = nil, nil
			m.layout(false)
			return m, nil
		}
		_, cmd := m.form.Update(msg)
		if m.form.State == huh.StateCompleted {
			done := m.finish
			m.form, m.finish = nil, nil
			return m, done()
		}
		return m, cmd
	}
	if m.composing {
		if pressed {
			switch key.String() {
			case "enter":
				return m, m.event(false)
			case "esc":
				m.composing = false
				m.input.Blur()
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
		if k == "esc" || k == "enter" || k == "?" {
			m.title, m.detail, m.file = "", "", nil
			m.layout(true)
			return m, m.refresh()
		}
		m.scroll, _ = m.scroll.Update(key)
		return m, nil
	}
	m.notice = ""
	switch k {
	case "?":
		m.show("键盘操作", helpText)
		return m, nil
	case "r":
		return m, m.refresh()
	case "p":
		return m, m.goTo(projects)
	}
	if !m.ready {
		return m, nil
	}
	if len(m.data.projects) == 0 {
		if k == "n" || k == "enter" {
			return m, m.createProject()
		}
		return m, nil
	}
	switch k {
	case "1", "2", "3", "4", "5", "6":
		return m, m.goTo(page(k[0] - '1'))
	case "tab", "right":
		return m, m.goTo((m.loc.page + 1) % 6)
	case "shift+tab", "left":
		return m, m.goTo((m.loc.page + 5) % 6)
	case "esc":
		return m, m.goTo(chat)
	case "t":
		return m, m.goTo(threads)
	case "g":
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
			if run.State != "failed" && run.State != "interrupted" && run.Outcome != "repaired_waiting_retry" {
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
		if m.loc.page == chat {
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
			return m, m.newWork()
		}
	}
	if m.loc.page == chat {
		switch k {
		case "i", "enter":
			m.composing = true
			return m, m.input.Focus()
		case "d":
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

func (m *model) show(title, text string) {
	m.title, m.detail = title, text
	m.layout(true)
}

func (m *model) choose(key string) tea.Cmd {
	i := m.grid.Cursor()
	if i < 0 || i >= len(m.keys) {
		return nil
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
		return m.navigate(location{m.keys[i], "main", chat})
	case threads:
		return m.navigate(m.chatAt(m.keys[i]))
	case files:
		return m.openFile(m.data.docs[i])
	case questions:
		q := m.data.questions[i]
		if q.State == "open" {
			return m.answer(q)
		}
		m.show("问题记录 · #"+q.Thread, questionText(q))
	case timers:
		t := m.data.timers[i]
		m.show("定时跟进 · #"+t.Thread, t.Instruction+"\n\n"+t.Due.Local().Format(time.DateTime)+"  "+state(t.State))
	case runs:
		run := m.data.runs[i]
		m.show("运行记录 · #"+run.Thread, runDetail(run))
	case work:
		w := m.data.works[i]
		m.show("长程任务 · #"+w.Thread, fmt.Sprintf("%s\n\n%s  %d / %d 步\n%s\n\n交付  %s\n验收条件  包含 %s\n摘要  %s\n%s", w.Goal, state(w.State), w.Version, w.MaxSteps, w.Progress, w.Output, w.Contains, w.Evidence, w.Error))
	}
	return nil
}

const runLabelWidth = 8

func runField(label, value string) string {
	gap := runLabelWidth - ansi.StringWidth(label) + 2
	return label + strings.Repeat(" ", max(2, gap)) + value
}

func runDetail(run core.Run) string {
	lines := []string{fmt.Sprintf("%s  %s  %s", run.At.Local().Format(time.DateTime), state(run.State), state(run.Outcome)), ""}
	add := func(label, value string) {
		lines = append(lines, runField(label, value))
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
		lines = append(lines, "若此事件仍失败，核实外部操作后可从最新记录按 y 重试。")
	}
	if run.RestoredFrom != "" {
		add("草稿来源", run.RestoredFrom)
	}
	lines = append(lines, runField("运行", run.ID), runField("事件", run.EventID), "", run.Error)
	return strings.Join(lines, "\n")
}

func (m *model) cancel(title, path string) tea.Cmd {
	return m.confirm(title, func() tea.Cmd {
		return m.send(action{"DELETE", m.loc.path(path), nil, m.loc, "已取消"})
	})
}
