package tui

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
)

// Exercise the real HTTP client without opening a socket.
type taskTransport struct {
	t            *testing.T
	enabled      bool
	verification bool
	list         []core.Task
	paths        []string
	writes       []string
	bodies       [][]byte
}

func (s *taskTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	path := r.URL.RequestURI()
	s.paths = append(s.paths, path)
	var data any
	if r.Method != "GET" {
		b, err := io.ReadAll(r.Body)
		if err != nil || !json.Valid(b) || r.Header.Get("Content-Type") != "application/json" {
			s.t.Fatalf("bad request body %q: %v", b, err)
		}
		s.writes = append(s.writes, r.Method+" "+path)
		s.bodies = append(s.bodies, b)
		data = core.Task{Version: 1}
	} else {
		switch path {
		case "/api/health":
			health := map[string]bool{"long_work": true}
			if s.enabled {
				health["tasks"] = true
			}
			if s.verification {
				health["task_verification"] = true
			}
			data = health
		case "/api/projects":
			data = []core.Status{dashStatus("p", "采购 QA", "active", 2, 0, "")}
		case "/api/projects/p/outbox":
			data = []core.Message{{ID: "m", Text: "已保存", Thread: "main", State: "delivered", Receipt: "local/m"}}
		case "/api/projects/p/work":
			data = []core.Work{{WorkSpec: core.WorkSpec{ID: "legacy", Goal: "历史任务"}}}
		case "/api/projects/p/tasks":
			data = s.list
		case "/api/projects/p/tasks?ready=true":
			data = []core.Task{s.list[0]}
		case "/api/projects/p/tasks/a":
			detail := s.list[0]
			detail.Version++
			detail.Result = "结果 OK"
			data = detail
		case "/api/projects/p/questions":
			data = []core.Question{}
		default:
			s.t.Fatalf("unexpected GET %s", path)
		}
	}
	b, err := json.Marshal(data)
	if err != nil {
		s.t.Fatal(err)
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(b))}, nil
}

func taskTestModel(t *testing.T, enabled bool) (*model, *taskTransport) {
	t.Helper()
	s := &taskTransport{t: t, enabled: enabled, list: []core.Task{
		{TaskSpec: core.TaskSpec{
			ID: "a", Thread: "thread-a", Title: "验收 QA", Description: "第一行\nLine two",
			Acceptance: "测试 OK", Priority: 87, DependsOn: []string{"dep"},
		}, Status: "todo", Version: 7, Attempts: 3, Misses: 2},
		{TaskSpec: core.TaskSpec{ID: "b", Title: "正在执行"}, Status: "running", RunID: "run-b", Version: 1},
	}}
	m := New("http://tasks.invalid").(*model)
	m.api.http.Transport = s
	m.loc.page = dashboard
	m.Update(m.refresh()())
	if !m.ready {
		t.Fatal(m.problem)
	}
	return m, s
}

func taskPress(t *testing.T, m *model, key tea.KeyPressMsg) {
	t.Helper()
	cmd := pressKey(m, key)
	if cmd == nil {
		t.Fatalf("missing command for %s: %s", key.String(), m.hint())
	}
	m.Update(cmd())
	if m.problem != "" {
		t.Fatal(m.problem)
	}
}

func TestTasksCapabilityNavigation(t *testing.T) {
	m, s := taskTestModel(t, false)
	if strings.Contains(ansi.Strip(m.View().Content), "7 任务") {
		t.Fatal("legacy server shows task page")
	}
	if cmd := pressKey(m, keyRune('7')); cmd != nil || m.loc.page != dashboard {
		t.Fatal("tasks opened without capability")
	}
	taskPress(t, m, keyRune('6'))
	if m.loc.page != work || !strings.Contains(ansi.Strip(m.View().Content), "历史任务") {
		t.Fatal("lost legacy work page")
	}
	taskPress(t, m, keySpecial(tea.KeyTab))
	if m.loc.page != outbox || !slices.Equal(m.keys, []string{"m"}) {
		t.Fatal("missing Outbox on host without Tasks")
	}
	pressKey(m, keySpecial(tea.KeyTab))
	if m.loc.page != chat {
		t.Fatal("legacy tab order changed")
	}
	s.enabled = true
	taskPress(t, m, keyRune('0'))
	if !strings.Contains(ansi.Strip(m.View().Content), "7 任务管理") {
		t.Fatal(m.View().Content)
	}
	taskPress(t, m, keyRune('6'))
	taskPress(t, m, keySpecial(tea.KeyTab))
	if m.loc.page != tasks || len(m.keys) != 2 {
		t.Fatal(m.loc, m.keys)
	}
	taskPress(t, m, keyRune('f'))
	if !slices.Equal(m.keys, []string{"a"}) || !strings.HasSuffix(s.paths[len(s.paths)-1], "/tasks?ready=true") {
		t.Fatal(s.paths)
	}
	taskPress(t, m, keyRune('f'))
	if len(m.keys) != 2 {
		t.Fatal("filter not cleared")
	}
	s.enabled = false
	s.paths = nil
	taskPress(t, m, keyRune('r'))
	if m.data.hasTasks || len(m.keys) != 0 || pressKey(m, keyRune('n')) != nil || strings.Contains(strings.Join(s.paths, " "), "/tasks") {
		t.Fatal("capability loss ignored", s.paths)
	}
}

func TestTasksDetailHelpAndLayout(t *testing.T) {
	m, s := taskTestModel(t, true)
	task := &s.list[0]
	task.Status, task.RunID, task.QuestionID = "waiting", "run-7", "q-9"
	task.Description += "\n\x1b[2J" + strings.Repeat("中文 details", 15)
	task.ReadyMS = 1798269000000
	taskPress(t, m, keyRune('7'))
	for _, w := range []int{36, 48, 64, 72, 76, 84, 98, 104, 132} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 14})
		view := m.View().Content
		assertDashboardBounds(t, view, w, 14)
		assertDashboardBounds(t, m.grid.View(), w-4, 8)
		if ansi.StringWidth(m.nav(w-4)) > w-4 {
			t.Fatalf("nav too wide at %d: %s", w, m.nav(w-4))
		}
		for _, want := range []string{"状态", "优先级", "依赖", "标题", "等答复", "87", "dep", "验收", "问题页"} {
			if !strings.Contains(ansi.Strip(view), want) {
				t.Fatalf("missing %q at %d:\n%s", want, w, view)
			}
		}
	}
	taskPress(t, m, keySpecial(tea.KeyEnter))
	if m.title != taskDetailTitle || m.detail == nil {
		t.Fatal(m.title, m.notice)
	}
	for _, w := range []int{32, 54, 86} {
		detail := m.detail(w)
		for _, want := range []string{
			fieldRow("版本", "8"), fieldRow("领取会话", "run-7"), fieldRow("重试", "尝试 3 次"),
			"下次重试", "q-9", "按 2 查看问题页", fieldRow("描述", "第一行") + "\n          Line two",
			fieldRow("验收", "测试 OK"), fieldRow("结果", "结果 OK"),
		} {
			if !strings.Contains(detail, want) {
				t.Fatalf("missing %q:\n%s", want, detail)
			}
		}
		for _, line := range strings.Split(detail, "\n") {
			if ansi.StringWidth(line) > w || strings.Contains(line, "\x1b") {
				t.Fatalf("unsafe or overflowing detail %q", line)
			}
		}
	}
	taskPress(t, m, keyRune('2'))
	if m.loc.page != questions {
		t.Fatal("detail shortcut did not open questions")
	}
	pressKey(m, keyRune('?'))
	for _, want := range []string{"7 任务管理", "n 新建", "e 编辑", "d 完成", "b 阻塞", "y 重开", "x 取消", "6 仍可查看长程任务记录"} {
		if !strings.Contains(m.detail(72), want) {
			t.Fatal(want)
		}
	}
}

// Drive the focused Huh field, skipping asynchronous cursor blink commands.
func taskInput(t *testing.T, m *model, value string) {
	t.Helper()
	if m.form == nil {
		t.Fatal("missing task form")
	}
	for _, r := range value {
		pressKey(m, keyRune(r))
	}
	cmd := pressKey(m, keySpecial(tea.KeyEnter))
	pumpPickerCmd(t, m.form, cmd, 0)
	if len(m.form.Errors()) > 0 {
		t.Fatal(m.form.Errors())
	}
}

func taskConfirm(t *testing.T, m *model, s *taskTransport) {
	t.Helper()
	if m.form == nil || len(s.writes) != 0 {
		t.Fatalf("missing confirmation, writes %v", s.writes)
	}
	if _, ok := m.form.GetFocusedField().(*huh.Confirm); !ok {
		t.Fatal(m.form.View())
	}
	driveForm(m, pressKey(m, keyRune('y')))
	if len(s.writes) != 1 || m.form != nil || m.loc.page != tasks {
		t.Fatalf("writes %v, page %v", s.writes, m.loc)
	}
}

func TestTaskManualActions(t *testing.T) {
	for key, name := range map[rune]string{'d': "complete", 'b': "block", 'y': "reopen", 'x': "cancel"} {
		t.Run(name, func(t *testing.T) {
			m, s := taskTestModel(t, true)
			if name == "reopen" {
				s.list[0].Status = "blocked"
			}
			taskPress(t, m, keyRune('7'))
			pressKey(m, keyRune(key))
			pressKey(m, keySpecial(tea.KeyEscape))
			if m.form != nil || len(s.writes) > 0 {
				t.Fatal("Esc submitted action")
			}
			pressKey(m, keyRune(key))
			result := ""
			if key == 'd' {
				result = "验证 OK"
				taskInput(t, m, result)
			}
			// A read arriving during confirmation must not silently upgrade the version.
			m.data.tasks[0].Version++
			taskConfirm(t, m, s)
			var body core.TaskAction
			if json.Unmarshal(s.bodies[0], &body) != nil || body != (core.TaskAction{Version: 7, Result: result}) || s.writes[0] != "POST /api/projects/p/tasks/a/"+name {
				t.Fatal(s.writes, string(s.bodies[0]))
			}
		})
	}
}

func TestTaskRunningCannotBeTakenOver(t *testing.T) {
	m, s := taskTestModel(t, true)
	taskPress(t, m, keyRune('7'))
	pressKey(m, keySpecial(tea.KeyDown))
	for _, key := range "edbyx" {
		if pressKey(m, keyRune(key)) != nil || m.form != nil || !strings.Contains(m.notice, "不可抢占") || !strings.Contains(m.notice, "问题页") {
			t.Fatal(string(key), m.notice)
		}
	}
	if len(s.writes) != 0 {
		t.Fatal(s.writes)
	}
}

func TestTaskClaimedBetweenListAndDetail(t *testing.T) {
	m, s := taskTestModel(t, true)
	taskPress(t, m, keyRune('7'))
	stale := m.refresh()()
	s.list[0].Status, s.list[0].RunID = "running", "run-8"
	taskPress(t, m, keySpecial(tea.KeyEnter))
	m.Update(stale)
	// Close the detail but leave the new list request in flight.
	pressKey(m, keySpecial(tea.KeyEscape))
	if m.data.tasks[0].Version != 8 || pressKey(m, keyRune('e')) != nil || m.form != nil || len(s.writes) != 0 {
		t.Fatalf("edit allowed after claim: %+v", m.data.tasks[0])
	}
}

func TestTaskCreateAndPatch(t *testing.T) {
	m, s := taskTestModel(t, true)
	taskPress(t, m, keyRune('7'))
	m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
	pressKey(m, keyRune('n'))
	for _, value := range []string{"qa-1", "100", "a，b a", "测试 Test", "说明 ABC"} {
		assertDashboardBounds(t, m.View().Content, 36, 12)
		taskInput(t, m, value)
	}
	for _, r := range "验收" {
		pressKey(m, keyRune(r))
	}
	driveForm(m, pressKey(m, keySpecial(tea.KeyEnter)))
	taskConfirm(t, m, s)
	var spec core.TaskSpec
	if json.Unmarshal(s.bodies[0], &spec) != nil || s.writes[0] != "POST /api/projects/p/tasks" ||
		spec.ID != "qa-1" || spec.Thread != "" || spec.Title != "测试 Test" || spec.Description != "说明 ABC" ||
		spec.Priority != 100 || spec.Acceptance != "验收" || !slices.Equal(spec.DependsOn, []string{"a", "b"}) {
		t.Fatal(s.writes, string(s.bodies[0]))
	}
	s.bodies, s.writes = nil, nil
	pressKey(m, keyRune('e'))
	for _, length := range []int{2, 3} {
		for range length {
			pressKey(m, keySpecial(tea.KeyBackspace))
		}
		taskInput(t, m, "")
	}
	taskInput(t, m, "2")
	taskInput(t, m, "")
	driveForm(m, pressKey(m, keySpecial(tea.KeyEnter)))
	taskConfirm(t, m, s)
	var patch core.TaskPatch
	if json.Unmarshal(s.bodies[0], &patch) != nil || s.writes[0] != "PATCH /api/projects/p/tasks/a" ||
		patch.Version != 7 || patch.Priority == nil || *patch.Priority != 0 ||
		patch.DependsOn == nil || len(*patch.DependsOn) != 0 ||
		patch.Title == nil || *patch.Title != "验收 QA2" ||
		patch.Description == nil || *patch.Description != "第一行\nLine two" ||
		patch.Acceptance == nil || *patch.Acceptance != "测试 OK" {
		t.Fatal(s.writes, string(s.bodies[0]))
	}
}

func TestTaskInputValidation(t *testing.T) {
	for _, value := range []string{"-1", "101", "1.2", "foo"} {
		if _, err := parseTaskPriority(value); err == nil {
			t.Fatal(value)
		}
	}
	for _, value := range []string{"a,my-task", "a,../bad"} {
		if _, err := parseTaskDeps(value, "my-task"); err == nil {
			t.Fatal(value)
		}
	}
}
