package tui

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"alwayson/internal/core"
	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	tasksDisabled   = "任务管理未启用，请使用开启 -long-work 的 AgentHost"
	taskDetailTitle = "任务详情"
)

func (p page) isTasks() bool { return p == tasks || p == readyTasks }

func taskColumns(w int) []table.Column {
	// Bubbles pads each visible column by one cell on each side.
	deps := min(24, max(4, w/5))
	id, padding := 0, 8
	if w >= 60 {
		id, padding = min(29, w/5), 10
	}
	return []table.Column{
		{Title: "状态", Width: 6}, {Title: "优先级", Width: 6},
		{Title: "依赖", Width: deps}, {Title: "任务 ID", Width: id},
		{Title: "标题", Width: w - padding - 12 - deps - id},
	}
}

func taskDependencies(t core.Task) string {
	if len(t.DependsOn) == 0 {
		return "无"
	}
	return strings.Join(t.DependsOn, ", ")
}

func waitsForWakeup(t core.Task) bool {
	return !t.VerificationPending() && t.Status == "waiting" && (t.WaitKind == "wakeup" || t.WakeupID != "")
}

func taskState(t core.Task) string {
	if waitsForWakeup(t) {
		return "等条件"
	}
	if t.VerificationPending() {
		return "验收中"
	}
	if t.Status == "waiting" && t.WaitKind == "question" {
		return "等答复"
	}
	return state(t.Status)
}

func (m *model) selectedTaskWaitsForWakeup() bool {
	i := m.grid.Cursor()
	return i >= 0 && i < len(m.data.tasks) && waitsForWakeup(m.data.tasks[i])
}

func (m *model) openTaskWakeup() tea.Cmd {
	if m.selectedTaskWaitsForWakeup() {
		m.wakeFocus = wakeupRowKey(m.data.tasks[m.grid.Cursor()].WakeupID)
	}
	return m.goTo(timers)
}

func taskDetail(t core.Task, width int) string {
	var lines []string
	add := func(label, value string) {
		if strings.TrimSpace(value) == "" {
			value = "—"
		}
		lines = append(lines, fieldBlock(label, value, width))
	}
	add("目标", t.Title)
	add("任务 ID", t.ID)
	add("状态", taskState(t))
	add("版本", strconv.Itoa(t.Version))
	add("优先级", strconv.Itoa(t.Priority))
	add("依赖", taskDependencies(t))
	add("线程", t.Thread)
	add("领取会话", t.RunID)
	add("重试", fmt.Sprintf("尝试 %d 次 · 连续未完成 %d 次", t.Attempts, t.Misses))
	if t.FailureKind != "" {
		add("失败类别", t.FailureKind)
	}
	if t.TransientFailures > 0 {
		add("临时失败", fmt.Sprintf("%d 次", t.TransientFailures))
	}
	if t.ReadyMS > 0 {
		label := "下次重试"
		if t.FailureKind != "" || t.TransientFailures > 0 {
			label = "退避至"
		}
		add(label, time.UnixMilli(t.ReadyMS).Local().Format(time.DateTime))
	}
	taskVerificationDetail(t, add)
	if waitsForWakeup(t) {
		add("唤醒规则", strings.TrimSpace(t.WakeupID+"  按 3 查看唤醒页"))
	} else if !t.VerificationPending() && (t.QuestionID != "" || t.Status == "waiting") {
		add("等待", "等人答复")
		add("问题", strings.TrimSpace(t.QuestionID+"  按 2 查看问题页"))
	}
	if t.ResumeReceiptID != "" {
		add("恢复回执", t.ResumeReceiptID)
	}
	add("描述", t.Description)
	add("验收", t.Acceptance)
	add("结果", t.Result)
	if t.Error != "" {
		add("错误", t.Error)
	}
	return strings.Join(lines, "\n")
}

type taskOpened struct {
	task core.Task
	err  error
}

func (m *model) openTask(id string) tea.Cmd {
	m.busy = true
	m.generation++ // Discard any list read started before opening the detail.
	m.loading = false
	api, path := m.api, m.loc.path("tasks/"+url.PathEscape(id))
	return func() tea.Msg {
		var t core.Task
		err := api.do(context.Background(), "GET", path, nil, &t)
		if err == nil && t.ID != id {
			err = errors.New("任务 ID 不匹配，请刷新")
		}
		return taskOpened{t, err}
	}
}

type taskAction struct {
	key, name, label string
}

// Keep the manual shortcuts and their help in sync with editTask and manualTask.
func taskActions(t core.Task) []taskAction {
	edit := taskAction{"e", "", "编辑"}
	cancel := taskAction{"x", "cancel", "取消"}
	reopen := taskAction{"y", "reopen", "重开"}
	switch t.Status {
	case "todo":
		complete := taskAction{"d", "complete", "完成"}
		if t.Verify != "" {
			complete.label = "提交验收"
		}
		return []taskAction{edit, complete, {"b", "block", "阻塞"}, cancel}
	case "blocked":
		return []taskAction{edit, reopen, cancel}
	case "done", "cancelled":
		return []taskAction{reopen}
	}
	return nil
}

func taskShortcuts(t core.Task) string {
	switch t.Status {
	case "running":
		return "执行中不可抢占"
	case "waiting":
		if t.VerificationPending() {
			return "等待 Bash 验收"
		}
		return "等人答复  按 2 查看问题页"
	}
	var parts []string
	for _, a := range taskActions(t) {
		parts = append(parts, a.key+" "+a.label)
	}
	return strings.Join(parts, "  ")
}

func (m *model) taskHelp(width int) string {
	lines := []string{"7 任务管理", "", "  Enter 详情   2 问题页   n 新建", "  f 切换全部 / 可领取（优先级从高到低）"}
	if m.data.hasTaskVerification {
		lines = append(lines, fieldBlock("验收脚本", "可填已发布且关闭自动修复的 Bash 脚本 ID，清空可解除绑定。验收通过后任务自动完成。", width))
	}
	add := func(t core.Task) {
		shortcuts := taskShortcuts(t)
		if t.Status == "todo" {
			shortcuts += "（完成结果可选）"
		}
		lines = append(lines, fieldBlock(taskState(t), shortcuts, width))
	}
	if m.loc.page.isTasks() {
		if m.selectedTaskWaitsForWakeup() {
			lines = append(lines, fieldBlock("等条件", "按 3 查看唤醒页", width))
		} else if i := m.grid.Cursor(); i >= 0 && i < len(m.data.tasks) {
			add(m.data.tasks[i])
		}
	} else {
		for _, status := range []string{"todo", "blocked", "done", "cancelled", "running", "waiting"} {
			add(core.Task{Status: status})
		}
	}
	return strings.Join(lines, "\n") + "\n  6 仍可查看长程任务记录。"
}

func (m *model) taskHint() string {
	if !m.data.hasTasks {
		return tasksDisabled
	}
	const base = "Enter 详情  n 新建"
	i := m.grid.Cursor()
	if i < 0 || i >= len(m.data.tasks) {
		return "n 新建  f 筛选"
	}
	if m.selectedTaskWaitsForWakeup() {
		return "等条件  3 唤醒页  Enter 详情  n 新建"
	}
	t := m.data.tasks[i]
	shortcuts := taskShortcuts(t)
	if t.Status == "waiting" || t.Status == "running" {
		return shortcuts + " Enter 详情 n 新建"
	}
	if ansi.StringWidth(base+"  "+shortcuts) > m.width-4 {
		return shortcuts + " ?"
	}
	return strings.TrimSpace(base + "  " + shortcuts)
}

func (m *model) taskKey(key string) tea.Cmd {
	if !m.data.hasTasks {
		m.notice = tasksDisabled
		return nil
	}
	switch key {
	case "f":
		if m.loc.page == readyTasks {
			return m.goTo(tasks)
		}
		return m.goTo(readyTasks)
	case "n":
		return m.taskForm(core.Task{})
	}
	i := m.grid.Cursor()
	if i < 0 || i >= len(m.data.tasks) {
		return nil
	}
	t := m.data.tasks[i]
	if key == "enter" {
		return m.openTask(t.ID)
	}
	if t.Status == "waiting" {
		m.notice = "任务等待答复，按 2 查看问题页"
		if waitsForWakeup(t) {
			m.notice = "任务等条件，按 3 查看唤醒页"
		} else if t.VerificationPending() {
			m.notice = "任务等待 Bash 验收，按 Enter 查看详情"
		}
		return nil
	}
	if t.Status == "running" || t.RunID != "" {
		m.notice = "任务执行中，不可抢占。按 2 查看问题页"
		return nil
	}
	if t.Version < 1 {
		m.notice = "任务版本无效，请按 r 刷新"
		return nil
	}

	// Only managed Agent sessions can claim or release a task. Manual
	// actions always carry the version the user saw, never the lease.
	var actionName, label string
	for _, a := range taskActions(t) {
		if a.key == key {
			actionName, label = a.name, a.label
			break
		}
	}
	if label == "" {
		m.notice = "当前任务状态不支持此操作，按 ? 查看帮助"
		return nil
	}
	if key == "e" {
		return m.taskForm(t)
	}
	prompt := fmt.Sprintf("%s「%s」？\n%s · v%d", label, ansi.Truncate(one(t.Title), 18, "…"), one(t.ID), t.Version)
	body := core.TaskAction{Version: t.Version}
	send := func() tea.Cmd {
		return m.post("tasks/"+url.PathEscape(t.ID)+"/"+actionName, body, m.loc, "任务已"+label)
	}
	if key == "d" {
		if t.Verify != "" {
			prompt += verificationPrompt(t.Verify)
		}
		var ok bool
		group := huh.NewGroup(
			huh.NewInput().Title("完成结果（可留空）").Value(&body.Result),
			huh.NewConfirm().Title(prompt).Affirmative("确认").Negative("返回").Value(&ok),
		)
		return m.dialog([]*huh.Group{group}, func() tea.Cmd {
			if ok {
				return send()
			}
			return nil
		})
	}
	return m.confirm(prompt, send)
}

func parseTaskPriority(value string) (int, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 || n > 100 {
		return 0, errors.New("优先级须为 0 到 100 的整数")
	}
	return n, nil
}

func parseTaskDeps(text, id string) ([]string, error) {
	ids := strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == '，' || r == '、'
	})
	// PATCH distinguishes clearing the dependency list ([]) from omitting it.
	out := make([]string, 0, len(ids))
	seen := make(map[string]bool)
	for _, dep := range ids {
		if err := validID(dep); err != nil {
			return nil, fmt.Errorf("依赖 ID 无效 · %w", err)
		}
		if dep == id {
			return nil, errors.New("任务不能依赖自身")
		}
		if !seen[dep] {
			seen[dep] = true
			out = append(out, dep)
		}
	}
	return out, nil
}

func (m *model) taskForm(t core.Task) tea.Cmd {
	spec := t.TaskSpec
	priority, deps := "", strings.Join(spec.DependsOn, ", ")
	title := "新建任务"
	var fields []huh.Field
	if t.ID == "" {
		fields = append(fields, huh.NewInput().Title("任务 ID（可留空）").Value(&spec.ID).Validate(func(s string) error {
			if s = strings.TrimSpace(s); s != "" {
				return validID(s)
			}
			return nil
		}))
	} else {
		priority = strconv.Itoa(t.Priority)
		title = fmt.Sprintf("编辑任务 · v%d · %s", t.Version, ansi.Truncate(one(t.ID), 18, "…"))
	}
	fields = append(fields,
		huh.NewInput().Title("优先级（0–100，越大越优先）").Placeholder("0").Value(&priority).Validate(func(s string) error {
			_, err := parseTaskPriority(s)
			return err
		}),
		huh.NewInput().Title("依赖 ID（逗号或空格分隔）").Value(&deps).Validate(func(s string) error {
			_, err := parseTaskDeps(s, strings.TrimSpace(spec.ID))
			return err
		}),
		field("任务目标（标题）", &spec.Title),
		huh.NewText().Title("描述").Lines(3).ExternalEditor(false).Value(&spec.Description),
		huh.NewText().Title("验收条件").Lines(3).ExternalEditor(false).Value(&spec.Acceptance),
	)
	if m.data.hasTaskVerification {
		fields = append(fields, verificationInput(&spec.Verify))
	}
	return m.dialog([]*huh.Group{huh.NewGroup(fields...).Title(title)}, func() tea.Cmd {
		spec.ID, spec.Title = strings.TrimSpace(spec.ID), strings.TrimSpace(spec.Title)
		spec.Verify = strings.TrimSpace(spec.Verify)
		spec.Priority, _ = parseTaskPriority(priority)
		spec.DependsOn, _ = parseTaskDeps(deps, spec.ID)
		if t.ID == "" {
			if spec.ID == "" {
				spec.ID = core.ID("task") // Reuse this ID if an ambiguous write is retried.
			}
			prompt := "创建「" + ansi.Truncate(one(spec.Title), 18, "…") + "」？\n" + spec.ID
			if spec.Verify != "" {
				prompt += verificationPrompt(spec.Verify)
			}
			return m.confirm(prompt, func() tea.Cmd {
				return m.post("tasks", spec, m.loc, "任务已创建")
			})
		}
		patch := core.TaskPatch{Version: t.Version, Title: &spec.Title, Priority: &spec.Priority,
			DependsOn: &spec.DependsOn, Description: &spec.Description, Acceptance: &spec.Acceptance}
		prompt := fmt.Sprintf("保存「%s」？\n%s · v%d", ansi.Truncate(one(spec.Title), 18, "…"), one(t.ID), t.Version)
		// Omit unchanged scripts to preserve the version bound at registration.
		// An explicit empty string clears the binding.
		if spec.Verify != t.Verify {
			patch.Verify = &spec.Verify
			prompt += verificationPrompt(spec.Verify)
		}
		return m.confirm(prompt, func() tea.Cmd {
			return m.send(action{"PATCH", m.loc.path("tasks/" + url.PathEscape(t.ID)), patch, m.loc, "任务已更新"})
		})
	})
}
