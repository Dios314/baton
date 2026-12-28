package tui

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestTaskRunSchedulerRetry(t *testing.T) {
	for _, status := range []string{"failed", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			m, s := taskTestModel(t, true)
			m.loc.page = runs
			run := core.Run{ID: "run-a", TaskID: "task-qa", EventID: "ev-a", State: status, Drafts: []string{"artifacts/交付-QA.md"}}
			m.data.runs = []core.Run{run}
			m.layout(true)
			if hint := m.hint(); strings.Contains(hint, "y 重试") || !strings.Contains(hint, "7") {
				t.Errorf("task run hint: %s", hint)
			}
			if cmd := pressKey(m, keyRune('y')); cmd != nil || m.form != nil || m.busy || len(s.writes) != 0 {
				t.Fatal("task run offered an event retry")
			}
			for _, text := range []string{m.notice, runDetail(run, 96)} {
				for _, want := range []string{"调度器", "自动重试", "任务页", "最新状态", "阻塞", "重开"} {
					if !strings.Contains(text, want) || strings.Contains(text, "按 y 重试") {
						t.Fatalf("missing %q or misleading retry: %s", want, text)
					}
				}
			}
			m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
			assertDashboardBounds(t, m.View().Content, 36, 12)
			detail := runDetail(run, 32)
			if !strings.Contains(detail, fieldRow("任务 ID", run.TaskID)) || !strings.Contains(detail, "交付-QA.md") {
				t.Fatal(detail)
			}
			for _, line := range strings.Split(detail, "\n") {
				if ansi.StringWidth(line) > 32 {
					t.Fatalf("detail overflow: %q", line)
				}
			}
			taskPress(t, m, keyRune('7'))
			if m.loc.page != tasks || m.data.tasks[0].Version != 7 {
				t.Fatal("7 did not load current tasks")
			}
		})
	}
}

// Retry POSTs have no JSON body. Delegate the follow-up reads to taskTransport.
type retryTransport struct{ *taskTransport }

func (s retryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == "POST" {
		s.writes = append(s.writes, r.Method+" "+r.URL.Path)
	} else if r.URL.Path != "/api/projects/p/runs" {
		return s.taskTransport.RoundTrip(r)
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("[]"))}, nil
}

func TestNonTaskRetryConfirmation(t *testing.T) {
	for _, pg := range []page{runs, work} {
		m, s := taskTestModel(t, true)
		m.api.http.Transport = retryTransport{s}
		m.loc.page = pg
		m.data.runs = []core.Run{{ID: "run-a", State: "failed", EventID: "ev-a"}}
		m.data.works = []core.Work{{WorkSpec: core.WorkSpec{ID: "legacy"}, State: "failed", FailedEvent: "ev-a"}}
		m.layout(true)
		pressKey(m, keyRune('y'))
		if m.form == nil || len(s.writes) != 0 {
			t.Fatalf("missing confirmation on page %v", pg)
		}
		driveForm(m, pressKey(m, keyRune('y')))
		if len(s.writes) != 1 || s.writes[0] != "POST /api/projects/p/events/ev-a/retry" {
			t.Fatal(s.writes)
		}
	}
}

func TestTaskStateKeysAndHints(t *testing.T) {
	labels := map[rune]string{'e': "e 编辑", 'd': "d 完成", 'b': "b 阻塞", 'y': "y 重开", 'x': "x 取消"}
	for status, allowed := range map[string]string{
		"todo": "edbx", "blocked": "eyx", "done": "y", "cancelled": "y",
		"running": "", "waiting": "", "unknown": "",
	} {
		t.Run(status, func(t *testing.T) {
			m, s := taskTestModel(t, true)
			s.list[0].Status = status
			taskPress(t, m, keyRune('7'))
			hint := m.hint()
			pressKey(m, keyRune('?'))
			help := m.detail(96)
			taskPress(t, m, keySpecial(tea.KeyEscape))
			for key, label := range labels {
				want := strings.ContainsRune(allowed, key)
				if strings.Contains(hint, label) != want || strings.Contains(help, label) != want {
					t.Errorf("wrong hint or help for %c: %s\n%s", key, hint, help)
				}
				cmd := pressKey(m, keyRune(key))
				if (m.form != nil) != want || (!want && cmd != nil) || len(s.writes) > 0 {
					t.Fatalf("key %c: expected form=%t, notice=%s", key, want, m.notice)
				}
				if want {
					pressKey(m, keySpecial(tea.KeyEscape))
				} else if status == "waiting" && !strings.Contains(m.notice, "问题页") {
					t.Fatal("waiting task needs a link to the question page")
				}
			}
			m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
			assertDashboardBounds(t, m.View().Content, 36, 12)
		})
	}
}

func TestBlockedTaskReopen(t *testing.T) {
	m, s := taskTestModel(t, true)
	s.list[0].Status = "blocked"
	taskPress(t, m, keyRune('7'))
	pressKey(m, keyRune('y'))
	taskConfirm(t, m, s)
	if s.writes[0] != "POST /api/projects/p/tasks/a/reopen" || !strings.Contains(string(s.bodies[0]), `"version":7`) {
		t.Fatal(s.writes, string(s.bodies[0]))
	}
}
