package tui

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
)

const (
	envListing   = "正在读取键名…"
	envUnlocking = "正在解锁项目变量…"
	envSaving    = "正在保存…"

	envDrop   = "放弃未保存的修改并返回？"
	envReload = "放弃未保存的修改并刷新？"
	envCancel = "放弃本次输入？"
	envQuit   = "放弃所有修改并退出终端？"
	envDelete = "删除这项变量？"
	envEmpty  = "用空值替换当前变量？"
	envPlain  = "批量编辑将显示全部明文，继续？"
)

type environment struct {
	project string
	legacy  bool
	envMetadata
	rows, original               []envEntry
	cursor                       int
	unlocked, visible, uncertain bool
	pending, confirm, notice     string
	help                         bool
	form                         *envForm
	preview                      *viewport.Model
}

func (e *environment) dirty() bool {
	return e.unlocked && !slices.Equal(e.rows, e.original)
}

func compareEnvKeys(a, b envEntry) int { return strings.Compare(a.Key, b.Key) }

func (m *model) clearEnvironment() {
	if m.env != nil {
		*m.env = environment{}
		m.env = nil
	}
}

func (m *model) openEnvironment() tea.Cmd {
	if m.data.environment == 0 || !m.api.localServer() {
		m.notice = "环境变量需要支持项目配置的本机服务"
		return nil
	}
	if !m.ready || validID(m.loc.project) != nil || m.data.status.ID != m.loc.project {
		m.notice = "请先选择项目"
		return nil
	}
	// Invalidate an outstanding dashboard poll. Resume normal reads on exit.
	m.loading, m.notice = false, ""
	m.clearEnvironment()
	m.env = &environment{project: m.loc.project, legacy: m.data.environment == envLegacy}
	return m.readEnvironment(false)
}

func (m *model) closeEnvironment() tea.Cmd {
	m.clearEnvironment()
	if m.title == overviewTitle {
		return m.openOverview()
	}
	return m.refresh()
}

func (m *model) acceptEnvironment(r envResult) {
	e := m.env
	if r.gen != m.generation || e.pending == "" {
		return
	}
	if r.problem != "" {
		e.pending, e.notice, e.uncertain = "", r.problem, r.uncertain
		return
	}
	next := environment{project: e.project, legacy: e.legacy, envMetadata: r.envMetadata, rows: r.rows}
	if len(e.rows) != 0 {
		for i, row := range r.rows {
			if row.Key == e.rows[e.cursor].Key {
				next.cursor = i
				break
			}
		}
	}
	switch e.pending {
	case envUnlocking:
		next.unlocked = true
		next.original = slices.Clone(r.rows)
	case envSaving:
		next.notice = "已保存 · 下次运行生效"
	}
	*e = next
}

// The editor owns its keys, including q, s and r inside text fields. Keep the
// poll timer alive without letting dashboard reads overwrite an open draft.
func (m *model) updateEnvironment(msg tea.Msg) tea.Cmd {
	e := m.env
	if e.project != m.loc.project || e.project != m.data.status.ID || m.loc.page != dashboard {
		m.clearEnvironment()
		m.notice = "当前项目已变化，变量编辑已关闭"
		return nil
	}
	var k string
	switch v := msg.(type) {
	case poll:
		return tick()
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		m.input.SetWidth(max(12, m.width-10))
		m.layout(false)
		if m.width < 36 || m.height < 12 {
			e.visible = false
		}
		m.resizeEnvironment()
		return nil
	case envResult:
		m.acceptEnvironment(v)
		return nil
	case tea.BlurMsg:
		e.visible, e.preview = false, nil
		if e.form != nil && e.form.mode == envBulk {
			e.form.blurred = true
		}
		return nil
	case tea.FocusMsg:
		if e.form != nil {
			e.form.blurred = false
		}
		return nil
	case tea.KeyPressMsg:
		k = v.String()
	case tea.PasteMsg:
		if e.form == nil || e.confirm != "" || e.pending != "" {
			return nil
		}
	default:
		return nil
	}
	if e.pending == envSaving {
		return nil
	}
	// Allow backing out, but never edit, confirm or save a hidden draft.
	hidden := m.width < 36 || m.height < 12 || e.form != nil && e.form.blurred
	back := k == "esc" || k == "ctrl+c" || k == "q" && e.form == nil
	if hidden && !back {
		return nil
	}
	if e.confirm != "" {
		action := e.confirm
		switch k {
		case "n", "esc":
			e.confirm = ""
		case "y":
			e.confirm = ""
			return m.confirmEnvironment(action)
		}
		return nil
	}
	if k == "ctrl+c" {
		if e.dirty() || e.form != nil && e.form.changed() {
			e.visible, e.preview, e.confirm = false, nil, envQuit
			return nil
		}
		m.clearEnvironment()
		return tea.Quit
	}
	if e.help {
		if k == "?" || k == "esc" || k == "enter" {
			e.help = false
		}
		return nil
	}
	if e.form != nil {
		if k == "esc" {
			e.visible = false
			if e.form.changed() {
				e.confirm = envCancel
			} else {
				e.form, e.notice = nil, ""
			}
			return nil
		}
		return m.editEnvForm(msg, k)
	}

	return m.environmentKey(k, msg)
}

func (m *model) environmentKey(k string, msg tea.Msg) tea.Cmd {
	e := m.env
	if e.preview != nil && (k == "pgup" || k == "pgdown") {
		*e.preview, _ = e.preview.Update(msg)
		return nil
	}
	if k != "v" {
		e.visible, e.preview = false, nil
	}
	if k == "esc" || k == "q" {
		if e.dirty() {
			e.confirm = envDrop
			return nil
		}
		return m.closeEnvironment()
	}
	if e.pending != "" {
		return nil
	}
	e.notice = ""
	switch k {
	case "?":
		e.help = true
	case "r":
		if e.dirty() {
			e.confirm = envReload
			return nil
		}
		return m.openEnvironment()
	case "up", "k":
		e.cursor = max(0, e.cursor-1)
	case "down", "j":
		e.cursor = max(0, min(len(e.rows)-1, e.cursor+1))
	case "home":
		e.cursor = 0
	case "end":
		e.cursor = max(0, len(e.rows)-1)
	default:
		if e.Revision <= 0 {
			e.notice = "请按 r 重新读取键名"
			return nil
		}
		if !e.legacy && !e.unlocked {
			if k == "enter" {
				return m.readEnvironment(true)
			}
			e.notice = "请按 Enter 解锁并读取项目值"
			return nil
		}
		switch k {
		case "n":
			m.startEnvForm(envNew)
		case "enter":
			if len(e.rows) > 0 {
				m.startEnvForm(envEdit)
			} else {
				e.notice = "按 n 新增变量"
			}
		case "d":
			if len(e.rows) > 0 {
				e.confirm = envDelete
			}
		case "v", "b":
			if e.legacy {
				e.notice = envUpgrade
			} else if k == "b" {
				e.confirm = envPlain
			} else if len(e.rows) != 0 {
				e.visible = !e.visible
				m.resizeEnvironment()
			}
		case "s", "ctrl+s":
			return m.saveEnvDraft()
		}
	}
	return nil
}

func (m *model) confirmEnvironment(action string) tea.Cmd {
	e := m.env
	switch action {
	case envQuit:
		m.clearEnvironment()
		return tea.Quit
	case envDrop:
		return m.closeEnvironment()
	case envReload:
		return m.openEnvironment()
	case envCancel:
		e.form, e.notice = nil, ""
	case envPlain:
		m.startEnvForm(envBulk)
	case envEmpty:
		return m.writeEnvironment("env.set", e.rows[e.cursor].Key, "")
	case envDelete:
		if e.legacy {
			return m.writeEnvironment("env.unset", e.rows[e.cursor].Key, nil)
		}
		e.rows = slices.Delete(e.rows, e.cursor, e.cursor+1)
		e.cursor = max(0, min(e.cursor, len(e.rows)-1))
	}
	return nil
}

func (m *model) saveEnvDraft() tea.Cmd {
	e := m.env
	if !e.dirty() {
		e.notice = "没有待保存的修改"
		return nil
	}
	if err := validateEnvRows(e.rows); err != nil {
		e.notice = err.Error()
		return nil
	}
	values := make(map[string]string, len(e.rows))
	for _, row := range e.rows {
		values[row.Key] = row.Value
	}
	return m.writeEnvironment("env.replace", "", values)
}
