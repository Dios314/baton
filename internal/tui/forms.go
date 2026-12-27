package tui

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

func formTheme(_ bool) *huh.Styles {
	theme := huh.ThemeCatppuccin(true)
	theme.Group.Title = violet
	theme.Group.Description = subtle
	theme.Focused.Title = strong
	theme.Focused.SelectSelector = aqua.SetString("› ")
	theme.Focused.SelectedOption = aqua
	theme.Blurred.SelectedOption = violet
	return theme
}
func (m *model) dialog(groups []*huh.Group, done func() tea.Cmd) tea.Cmd {
	m.form = huh.NewForm(groups...).WithTheme(huh.ThemeFunc(formTheme)).WithShowHelp(false)
	m.finish = done
	m.layout(false)
	return m.form.Init()
}
func (m *model) confirm(text string, yes func() tea.Cmd) tea.Cmd {
	var ok bool
	field := huh.NewConfirm().Title(text).Affirmative("确认").Negative("返回").Value(&ok)
	return m.dialog([]*huh.Group{huh.NewGroup(field)}, func() tea.Cmd {
		if ok {
			return yes()
		}
		return nil
	})
}
func required(v string) error {
	if strings.TrimSpace(v) == "" {
		return errors.New("请填写此项")
	}
	return nil
}
func field(title string, value *string) *huh.Input {
	return huh.NewInput().Title(title).Value(value).Validate(required)
}

var identifier = regexp.MustCompile("^[a-zA-Z0-9_-][a-zA-Z0-9._-]{0,63}$")

func validID(s string) error {
	if !identifier.MatchString(s) {
		return errors.New("请用 1–64 位英文、数字、下划线、短横线或非首位的点")
	}
	return nil
}
func (m *model) createProject() tea.Cmd {
	var title, goal string
	g := huh.NewGroup(field("项目名称", &title), huh.NewInput().Title("项目目标").Value(&goal).Placeholder("可留空")).Title("新建项目")
	return m.dialog([]*huh.Group{g}, func() tea.Cmd {
		id := core.ID("p")
		zone := time.Now().Location().String()
		if zone == "Local" {
			zone = "UTC"
		}
		data := map[string]string{"project_id": id, "title": strings.TrimSpace(title), "goal": goal, "timezone": zone}
		dest := chat
		if m.data.hasSessions {
			dest = dashboard
		}
		return m.send(action{"POST", "/projects", data, location{id, "main", dest}, "项目已创建"})
	})
}
func (m *model) newThread() tea.Cmd {
	var name string
	return m.dialog([]*huh.Group{huh.NewGroup(field("线程名", &name).Validate(validID).Placeholder("如 follow-up")).Title("新建或打开线程")}, func() tea.Cmd {
		for _, s := range m.data.sessions {
			if s.Thread == name {
				return m.openSession(s)
			}
		}
		if name == chatThread && m.data.chat {
			return m.openChat()
		}
		return m.navigate(m.chatAt(name))
	})
}
func (m *model) newTimer() tea.Cmd {
	thread := m.loc.thread
	if m.wakeThread != "" {
		thread = m.wakeThread
	}
	delay := "10m"
	var text string
	g := huh.NewGroup(field("多久后提醒", &delay).Description("例  30s、15m、2h").Validate(func(s string) error {
		d, err := time.ParseDuration(s)
		if err != nil || d < time.Second {
			return errors.New("请填写正数时长，至少 1s")
		}
		return nil
	}), field("跟进内容", &text)).Title("安排跟进 · #" + one(thread))
	return m.dialog([]*huh.Group{g}, func() tea.Cmd {
		d, _ := time.ParseDuration(delay)
		body := map[string]any{"key": core.ID("t"), "thread_id": thread, "instruction": text, "due_at": time.Now().Add(d)}
		return m.post("timers", body, m.loc, "已安排跟进")
	})
}
func (m *model) newWork() tea.Cmd {
	var goal, contains string
	output := core.ID("report")[:13] + ".md"
	steps := "6"
	if m.data.model == "demo" {
		contains = "DEMO_COMPLETE"
	}
	g := huh.NewGroup(field("任务目标", &goal), field("交付文件名（artifacts/ 下）", &output).Validate(validID),
		field("文件中必须包含", &contains), field("分段上限（1–100）", &steps).Validate(func(s string) error {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > 100 {
				return errors.New("请填写 1 到 100 的整数")
			}
			return nil
		})).Title("新建长程任务 · #" + m.loc.thread).Description("需要后端启用 -long-work")
	var x core.Execution
	done := func() tea.Cmd {
		n, _ := strconv.Atoi(steps)
		body := core.WorkSpec{ID: core.ID("w"), Thread: m.loc.thread, Goal: goal, Output: "artifacts/" + output, Contains: contains, MaxSteps: n, Execution: x}
		return m.post("work", body, m.loc, "长程任务已提交")
	}
	if m.data.tunable {
		return m.executionDialog([]*huh.Group{g}, "新任务", &x, done)
	}
	return m.dialog([]*huh.Group{g}, done)
}

type answerValue struct {
	single   string
	multiple []string
	text     string
}

const custom = ":text"

func (v answerValue) choice(item core.Item) core.Choice {
	c := core.Choice{ID: item.ID, Text: strings.TrimSpace(v.text)}
	switch item.Type {
	case "single":
		if v.single != custom {
			c.Text = ""
		}
		if v.single != "" && v.single != custom {
			c.Selected = []string{v.single}
		}
	case "multiple":
		c.Selected = v.multiple
	}
	return c
}
func (m *model) answer(q core.Question) tea.Cmd {
	items := q.Request.Items
	values := make([]answerValue, len(items))
	var groups []*huh.Group
	for i, item := range items {
		v := &values[i]
		title := fmt.Sprintf("%d/%d  %s", i+1, len(items), one(item.Title))
		if item.Required {
			title += "  *"
		}
		g := func(f huh.Field) *huh.Group {
			return huh.NewGroup(f).Title("回答问题 · #" + q.Thread).Description(clean(q.Request.Context))
		}
		other := item.Other == nil || *item.Other
		var options []huh.Option[string]
		for _, o := range item.Options {
			label := one(o.Label)
			if o.Recommended {
				label += "  · 推荐"
			}
			if o.Description != "" {
				label += "  " + one(o.Description)
			}
			options = append(options, huh.NewOption(label, o.ID))
		}
		text := huh.NewInput().Title(title).Description(clean(item.Description)).Value(&v.text)
		if item.Required {
			text.Validate(required)
		}
		switch item.Type {
		case "text":
			groups = append(groups, g(text))
		case "single":
			initial := "跳过此项"
			if item.Required {
				initial = "请选择一项"
			}
			options = append([]huh.Option[string]{huh.NewOption(initial, "")}, options...)
			if other {
				options = append(options, huh.NewOption("填写其他答案", custom))
			}
			selectOne := huh.NewSelect[string]().Title(title).Description(clean(item.Description)).Options(options...).Value(&v.single)
			if item.Required {
				selectOne.Validate(func(s string) error {
					if s == "" {
						return errors.New("请先选择一项")
					}
					return nil
				})
			}
			groups = append(groups, g(selectOne))
			if other {
				groups = append(groups, g(text.Validate(required)).WithHideFunc(func() bool { return v.single != custom }))
			}
		case "multiple":
			multi := huh.NewMultiSelect[string]().Title(title).Description(clean(item.Description)).Options(options...).Value(&v.multiple).Filterable(false)
			if !other && item.Required {
				multi.Validate(func(s []string) error {
					if len(s) == 0 {
						return errors.New("至少选择一项")
					}
					return nil
				})
			}
			groups = append(groups, g(multi))
			if other {
				text.Title("补充说明").Validate(func(s string) error {
					if item.Required && len(v.multiple) == 0 {
						return required(s)
					}
					return nil
				})
				groups = append(groups, g(text))
			}
		}
	}
	return m.dialog(groups, func() tea.Cmd {
		reply := core.Answer{QuestionID: q.ID, Rev: q.Rev, Choices: []core.Choice{}}
		for i, item := range items {
			c := values[i].choice(item)
			if len(c.Selected) > 0 || c.Text != "" {
				reply.Choices = append(reply.Choices, c)
			}
		}
		next := m.answerNext(q.Thread)
		if q.ChatAgent != "" && m.data.chat {
			next = location{m.loc.project, q.Thread, chatView}
			m.remember(core.ChatSession{ProjectID: m.loc.project, Thread: q.Thread, Agent: q.ChatAgent, Execution: q.Execution})
		}
		return m.post("questions/"+q.ID+"/answer", reply, next, "答复已提交")
	})
}

// selectChatAgent changes only this conversation. It never
// writes the project agent setting; an empty value follows project config.
func (m *model) selectChatAgent() tea.Cmd {
	options := []huh.Option[string]{}
	follow := "跟随项目配置"
	if m.data.model != "" {
		follow += "（" + one(m.data.model) + "）"
	}
	options = append(options, huh.NewOption(follow, ""))
	current := m.chatAgent()
	known := map[string]bool{"": true}
	for _, a := range m.data.agents {
		if !a.Available {
			continue
		}
		label := a.Name
		if a.Model != "" {
			label += "  · " + one(a.Model)
		}
		options = append(options, huh.NewOption(label, a.Name))
		known[a.Name] = true
	}
	if !known[current] {
		current = ""
	}
	sel := huh.NewSelect[string]().Title("选择 Chat Agent").Description("仅影响本会话，发送后记住选择。").Options(options...).Value(&current)
	return m.dialog([]*huh.Group{huh.NewGroup(sel)}, func() tea.Cmd {
		if m.selections == nil {
			m.selections = map[string]core.Execution{}
		}
		m.selections[m.agentKey()] = core.Execution{Provider: current}
		m.notice = "当前会话 · " + m.chatAgentLabel()
		m.layout(false)
		return nil
	})
}

func (m *model) selectAgent() tea.Cmd {
	if len(m.data.agents) < 2 {
		m.notice = "当前是演示服务，请连接本机 CLI 后端"
		return nil
	}
	var options []huh.Option[string]
	for _, a := range m.data.agents {
		if a.Available {
			label := a.Name
			if a.Model != "" {
				label += "  · " + one(a.Model)
			}
			options = append(options, huh.NewOption(label, a.Name))
		}
	}
	if len(options) == 0 {
		m.notice = "未找到已安装的 CLI"
		return nil
	}
	name := m.data.model
	sel := huh.NewSelect[string]().Title("选择当前项目的 CLI").Description("下一次运行使用新会话，项目材料和待答问题保留。").Options(options...).Value(&name)
	return m.dialog([]*huh.Group{huh.NewGroup(sel)}, func() tea.Cmd {
		return m.send(action{"PUT", m.loc.path("agent"), map[string]string{"agent": name}, m.loc, "已切换到 " + name})
	})
}

func wakeupTaskIDs(text string) ([]string, error) {
	ids, err := parseTaskDeps(text, "")
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, errors.New("请至少填写一个任务 ID")
	}
	return ids, nil
}

func parseWakeupExpiry(text string) (int64, *time.Time, error) {
	text = strings.TrimSpace(text)
	if d, err := time.ParseDuration(text); err == nil && d >= time.Second && d%time.Second == 0 {
		return int64(d / time.Second), nil, nil
	}
	if at, err := time.Parse(time.RFC3339, text); err == nil && at.After(time.Now()) {
		return 0, &at, nil
	}
	return 0, nil, errors.New("请填正整数秒时长或未来 RFC3339 时间")
}

func wakeupExpiryField(value *string) *huh.Input {
	return field("截止时间（如 24h 或 RFC3339）", value).Validate(func(s string) error {
		_, _, err := parseWakeupExpiry(s)
		return err
	})
}

func (m *model) newWakeup() tea.Cmd {
	var key, taskIDs, instruction string
	thread := m.wakeThread
	if thread == "" {
		thread = m.chatLoc().thread
	}
	expiry := "24h"
	var blocked bool
	timeout := "wake"
	group := huh.NewGroup(
		field("规则 key", &key).Validate(validID),
		field("已有 Chat 线程 ID", &thread).Validate(validID),
		field("任务 ID（逗号或空格分隔）", &taskIDs).Validate(func(s string) error {
			_, err := wakeupTaskIDs(s)
			return err
		}),
		field("全部完成后的指令", &instruction),
		wakeupExpiryField(&expiry),
		huh.NewConfirm().Title("阻塞或取消时提前唤醒？").Affirmative("是").Negative("否").Value(&blocked),
		huh.NewSelect[string]().Title("超时处理").Options(huh.NewOption("唤醒并汇报", "wake"), huh.NewOption("结束", "end")).Value(&timeout),
	).Title("新建任务完成跟进")
	return m.dialog([]*huh.Group{group}, func() tea.Cmd {
		ids, err := wakeupTaskIDs(taskIDs)
		if err != nil {
			m.notice = err.Error()
			return nil
		}
		seconds, at, err := parseWakeupExpiry(expiry)
		if err != nil {
			m.notice = err.Error()
			return nil
		}
		spec := core.WakeupSpec{
			Key: key, Thread: thread, Target: core.WakeupTarget{Kind: "chat"},
			Trigger: core.WakeupTrigger{Kind: "until", Match: "current", Condition: &core.WakeupCondition{Type: "tasks", IDs: ids, All: "done", WakeOnBlocked: blocked}},
			Mode:    "once", Instruction: strings.TrimSpace(instruction), ExpiresIn: seconds, ExpiresAt: at, OnTimeout: timeout,
		}
		return m.confirm("创建跟进？可能立即唤醒\n"+one(key)+" → #"+one(thread), func() tea.Cmd {
			return m.post("wakeups", spec, m.loc, "已登记任务跟进")
		})
	})
}

func (m *model) editWakeup(r core.Wakeup) tea.Cmd {
	var expiry string
	g := huh.NewGroup(wakeupExpiryField(&expiry)).Title("调整截止时间 · " + one(r.Key))
	if d := wakeupDeadline(r); d != nil {
		g.Description("当前 " + d.Local().Format(time.RFC3339))
	}
	return m.dialog([]*huh.Group{g}, func() tea.Cmd {
		seconds, at, err := parseWakeupExpiry(expiry)
		if err != nil {
			m.notice = err.Error()
			return nil
		}
		body := wakeupUpdate{r.WakeupSpec, wakeupRevision{r.Revision}}
		body.ExpiresIn, body.ExpiresAt = seconds, at
		prompt := fmt.Sprintf("调整为 %s？\n%s · v%d", one(expiry), one(r.Key), r.Revision)
		if repeating(r.WakeupSpec) {
			prompt += "\n新版本可能立即唤醒"
		}
		return m.confirm(prompt, func() tea.Cmd {
			return m.send(action{"PUT", m.loc.path("wakeups/" + url.PathEscape(r.Key)), body, m.loc, "已调整截止时间"})
		})
	})
}
