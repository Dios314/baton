package tui

import (
	"fmt"
	"strings"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

// GET runtime/executions deliberately exposes no environment values or tools.
type executionSettings struct {
	Revision int64                   `json:"revision"`
	Active   string                  `json:"active"`
	Profiles map[string]core.Profile `json:"items"`
	Agent    core.AgentInfo          `json:"agent"`
}

func agentDisplay(a core.AgentInfo) string {
	v := []string{one(a.Name)}
	if a.Model != "" && a.Model != a.Name {
		v = append(v, one(a.Model))
	}
	if a.Effort != "" {
		v = append(v, one(a.Effort))
	}
	return strings.Join(v, " · ")
}

func requestedExecution(x core.Execution) string {
	var parts []string
	if x.Profile != "" {
		parts = append(parts, "配置 "+one(x.Profile))
	}
	if x.Provider != "" {
		parts = append(parts, one(x.Provider))
	}
	if len(parts) == 0 {
		parts = append(parts, "跟随项目")
	}
	if x.Model != "" {
		parts = append(parts, one(x.Model))
	}
	if x.Effort != "" {
		parts = append(parts, one(x.Effort))
	}
	return strings.Join(parts, " · ")
}

func (m *model) scopeLabel(x core.Execution) string {
	if x == (core.Execution{}) {
		return "跟随项目 · " + agentDisplay(m.data.settings.Agent)
	}
	if x.Profile != "" {
		if _, found := m.data.settings.Profiles[x.Profile]; !found {
			return requestedExecution(x) + " · 配置缺失"
		}
	}
	return requestedExecution(x)
}

// Fetch only the selected CLI. Neither listing profiles nor changing a
// named profile should start five processes or wait for a remote provider.
func (m *model) executionDialog(before []*huh.Group, scope string, x *core.Execution, done func() tea.Cmd) tea.Cmd {
	p, groups := executionGroups(scope, x, m.data.agents, m.data.settings.Profiles, m.data.settings.Agent, m.width)
	pages := append(before, groups...)
	var finish func() tea.Cmd
	finish = func() tea.Cmd {
		if p.mode != executionCustom {
			return done()
		}
		b := p.baseFor(p.provider)
		if b == nil {
			return nil
		}
		show := func(data []core.Capability) tea.Cmd {
			if m.data.discovery {
				if len(data) != 1 || data[0].Name != b.agent.Name || !data[0].Available {
					m.show("底座不可用", func(int) string { return "底座已发生变化，请返回后重新选择。" })
					return nil
				}
				b.catalog = data[0]
			}
			m.live.noModels = len(b.catalog.Models) == 0
			m.live.back = func() tea.Cmd {
				cmd := m.dialog(pages, finish)
				for i := 1; i < len(pages); i++ {
					cmd = m.form.NextGroup()
				}
				return cmd
			}
			if m.data.discovery {
				m.live.reload = finish
			}
			return m.dialog(p.modelGroups(b, max(22, m.width-10)), done)
		}
		if !m.data.discovery {
			return show(nil)
		}
		return m.discover("models", p.provider, show)
	}
	return m.dialog(pages, finish)
}

func (m *model) adjustChat() tea.Cmd {
	if !m.data.chat {
		return nil
	}
	k := m.agentKey()
	x := m.selections[k]
	return m.executionDialog(nil, "当前会话", &x, func() tea.Cmd {
		m.selections[k] = x
		m.notice = "下次发送生效"
		m.layout(false)
		if m.composing {
			return m.input.Focus()
		}
		return nil
	})
}

func (m *model) adjustWork() tea.Cmd {
	i := m.grid.Cursor()
	if i < 0 || i >= len(m.data.works) {
		m.notice = "按 n 新建任务时可选择执行配置"
		return nil
	}
	w := m.data.works[i]
	switch w.State {
	case "ready", "waiting_human", "failed":
	default:
		m.notice = "该任务当前无法调整执行配置"
		return nil
	}
	x := w.Execution
	return m.executionDialog(nil, "当前任务 · "+one(w.ID), &x, func() tea.Cmd {
		if x == w.Execution {
			m.notice = "任务配置未变"
			m.layout(false)
			return nil
		}
		body := core.WorkExecutionChange{Execution: &x, ConfigVersion: &w.ConfigVersion}
		return m.send(action{"PUT", m.loc.path("work/" + w.ID + "/execution"), body, m.loc, "已调整 " + one(w.ID) + " · 下一轮生效"})
	})
}

func (m *model) adjustProject() tea.Cmd {
	s := m.data.settings
	if m.data.status.Owner != "" {
		m.notice = "项目正在执行。空闲后可调整默认配置，任务页可单独改下一轮"
		return nil
	}
	if m.data.status.Status == "frozen" {
		m.notice = "项目已冻结"
		return nil
	}
	x := core.Execution{Profile: s.Active}
	return m.executionDialog(nil, "项目默认", &x, func() tea.Cmd {
		body := map[string]any{"revision": s.Revision}
		var summary string
		switch {
		case x == (core.Execution{}):
			if s.Active == "" {
				m.notice = "已使用基础配置"
				m.layout(false)
				return nil
			}
			body["op"] = "profile.clear"
			summary = "停用 " + one(s.Active) + "，回到项目基础配置"
		case x.Profile != "":
			if x.Profile == s.Active {
				m.notice = "已启用 " + one(s.Active)
				m.layout(false)
				return nil
			}
			body["op"] = "profile.use"
			body["name"] = x.Profile
			summary = "启用 " + one(x.Profile)
		default:
			name := s.Active
			if name == "" {
				name = "manual"
				for i := 2; ; i++ {
					if _, ok := s.Profiles[name]; !ok {
						break
					}
					name = fmt.Sprintf("manual-%d", i)
				}
			}
			body["op"] = "profile.tune"
			body["name"] = name
			body["value"] = x
			summary = "更新并启用 " + one(name) + " · " + requestedExecution(x)
		}
		return m.confirm("项目 "+one(m.loc.project)+" · "+summary+"？", func() tea.Cmd {
			return m.post("runtime", body, m.loc, "项目配置已更新")
		})
	})
}
