package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestTaskVerificationDetailAndWaiting(t *testing.T) {
	m, s := taskTestModel(t, true)
	s.verification = true
	task := &s.list[0]
	task.Status, task.WaitKind, task.WakeupID = "waiting", "wakeup", "wait-17"
	task.Verify, task.VerifyAttempts, task.VerifyEventID = "check-qa", 2, "ev-check"
	taskPress(t, m, keyRune('7'))
	m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
	if !strings.Contains(ansi.Strip(m.grid.View()), "验收中") || !strings.Contains(m.hint(), "验收") || strings.Contains(m.hint(), "问题") {
		t.Fatal(m.grid.View(), m.hint())
	}
	for _, key := range "edbyx" {
		if pressKey(m, keyRune(key)) != nil || m.form != nil || !strings.Contains(m.notice, "验收") || len(s.writes) != 0 {
			t.Fatal("waiting task allowed a write", m.notice)
		}
	}
	pressKey(m, keyRune('?'))
	if help := m.detail(64); !strings.Contains(help, "等待 Bash 验收") || strings.Contains(help, "等人答复") {
		t.Fatal(help)
	}
	taskPress(t, m, keySpecial(tea.KeyEscape))
	taskPress(t, m, keySpecial(tea.KeyEnter))
	assertDashboardBounds(t, m.View().Content, 36, 12)
	detail := m.detail(32)
	for _, want := range []string{
		fieldRow("验收脚本", "Bash · check-qa"), fieldRow("验收次数", "2 次"), fieldRow("验收事件", "ev-check"),
		fieldRow("验收结果", "等待 Bash 验收"), "结果 OK",
	} {
		if !strings.Contains(detail, want) {
			t.Fatalf("missing %q:\n%s", want, detail)
		}
	}
	if strings.Contains(detail+m.hint(), "问题页") || strings.Contains(detail, "等人答复") {
		t.Fatal(detail, m.hint())
	}
	task.VerifyReceiptID = "wr-17"
	if taskState(*task) != "等条件" {
		t.Fatal("a previous verification must not hide a new explicit wait")
	}
	task.WakeupID = ""
	task.WaitKind, task.QuestionID = "question", "q-2"
	if taskState(*task) != "等答复" || !strings.Contains(taskDetail(*task, 32), "q-2") {
		t.Fatal("past verification hid a new question")
	}
	task.WaitKind, task.QuestionID, task.Status = "", "", "done"
	if !strings.Contains(taskDetail(*task, 32), fieldRow("验收结果", "已通过")) {
		t.Fatal(taskDetail(*task, 32))
	}
}

func TestTaskFailureBackoffAndVerificationEvidence(t *testing.T) {
	task := core.Task{TaskSpec: core.TaskSpec{ID: "a", Verify: "qa"}, Status: "todo",
		FailureKind: "transient", TransientFailures: 2, ReadyMS: 1798269000000,
		VerifyAttempts: 1, VerifyEventID: "ev-fail", Error: "\x1b[2J失败\n" + strings.Repeat("中文 test", 30)}
	for _, w := range []int{32, 48, 96} {
		detail := taskDetail(task, w)
		for _, want := range []string{
			fieldRow("失败类别", "transient"), fieldRow("临时失败", "2 次"),
			fieldRow("退避至", time.UnixMilli(task.ReadyMS).Local().Format(time.DateTime)),
			fieldRow("验收结果", "未通过"), fieldRow("错误", "失败") + "\n          中文 test",
		} {
			if !strings.Contains(detail, want) || strings.Contains(detail, "\x1b") {
				t.Fatalf("missing %q or unsafe detail:\n%s", want, detail)
			}
		}
		assertDashboardBounds(t, detail, w, 60)
	}
}

func TestTaskVerificationForm(t *testing.T) {
	for _, tc := range []struct {
		name, old, input string
		create, omit     bool
	}{
		{"create", "", "  qa-1  ", true, false},
		{"optional", "", "", true, true},
		{"set", "", "qa-2", false, false},
		{"replace", "qa", "new-check", false, false},
		{"clear", "qa", "", false, false},
		{"preserve", "qa", "qa", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, s := taskTestModel(t, true)
			s.verification = true
			s.list[0].Verify = tc.old
			taskPress(t, m, keyRune('7'))
			m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
			if tc.create {
				pressKey(m, keyRune('n'))
				taskInput(t, m, "new-qa")
			} else {
				pressKey(m, keyRune('e'))
			}
			for _, v := range []string{"", "", "目标 QA", "", ""} {
				taskInput(t, m, v)
			}
			assertDashboardBounds(t, m.View().Content, 36, 12)
			if !strings.Contains(ansi.Strip(m.View().Content), "验收脚本") {
				t.Fatal(m.View().Content)
			}
			if tc.input != tc.old {
				for range tc.old {
					pressKey(m, keySpecial(tea.KeyBackspace))
				}
				for _, ch := range tc.input {
					pressKey(m, keyRune(ch))
				}
			}
			driveForm(m, pressKey(m, keySpecial(tea.KeyEnter)))
			frame := m.View().Content
			assertDashboardBounds(t, frame, 36, 12)
			if !tc.omit && !strings.Contains(ansi.Strip(frame), "Bash 验收") {
				t.Fatal("missing verification change in confirmation", frame)
			}
			taskConfirm(t, m, s)
			var body map[string]any
			if err := json.Unmarshal(s.bodies[0], &body); err != nil {
				t.Fatal(err)
			}
			got, present := body["verify"]
			if present == tc.omit || (present && got != strings.TrimSpace(tc.input)) {
				t.Fatal(string(s.bodies[0]))
			}
			if tc.create {
				if s.writes[0] != "POST /api/projects/p/tasks" || body["task_id"] != "new-qa" {
					t.Fatal(s.writes, body)
				}
			} else if s.writes[0] != "PATCH /api/projects/p/tasks/a" || body["version"] != float64(7) {
				t.Fatal(s.writes, body)
			}
		})
	}
}

func TestTaskVerificationRejectsScriptPath(t *testing.T) {
	m, s := taskTestModel(t, true)
	s.verification = true
	taskPress(t, m, keyRune('7'))
	pressKey(m, keyRune('e'))
	for range 5 {
		taskInput(t, m, "")
	}
	for _, ch := range "../qa.sh" {
		pressKey(m, keyRune(ch))
	}
	driveForm(m, pressKey(m, keySpecial(tea.KeyEnter)))
	if m.form == nil || len(m.form.Errors()) == 0 || len(s.writes) != 0 {
		t.Fatal("script path accepted as an ID")
	}
	pressKey(m, keySpecial(tea.KeyEscape))
	if m.form != nil || len(s.writes) != 0 {
		t.Fatal("cancel submitted a task edit")
	}
}

func TestTaskVerificationCompletionAndCapabilityLoss(t *testing.T) {
	m, s := taskTestModel(t, true)
	s.verification = true
	s.list[0].Verify = "qa"
	taskPress(t, m, keyRune('7'))
	if !strings.Contains(m.hint(), "提交验收") {
		t.Fatal(m.hint())
	}
	pressKey(m, keyRune('d'))
	taskInput(t, m, "交付")
	taskConfirm(t, m, s)
	if s.writes[0] != "POST /api/projects/p/tasks/a/complete" || !strings.Contains(m.notice, "提交验收") || strings.Contains(m.notice, "已完成") {
		t.Fatal(s.writes, m.notice)
	}
	s.verification = false
	taskPress(t, m, keyRune('r'))
	clear := ""
	for _, body := range []any{core.TaskSpec{Verify: "qa"}, core.TaskPatch{Verify: &clear}} {
		m.retry = &action{body: body}
		if pressKey(m, keyRune('r')) != nil || m.retry != nil || m.busy || len(s.writes) != 1 || !strings.Contains(m.notice, "未启用") {
			t.Fatal("verification write retried after downgrade", s.writes, m.notice)
		}
	}
}
