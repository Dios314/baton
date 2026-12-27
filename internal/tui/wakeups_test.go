package tui

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type wakeupTransport struct {
	t             *testing.T
	enabled       bool
	subscriptions bool
	rule          core.Wakeup
	paths, writes []string
	body          []byte
}

func (s *wakeupTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	path := req.URL.RequestURI()
	s.paths = append(s.paths, path)
	var response any
	if req.Method != "GET" {
		s.writes = append(s.writes, req.Method+" "+path)
		if req.Body != nil {
			s.body, _ = io.ReadAll(req.Body)
		}
		response = s.rule
	} else {
		switch path {
		case "/api/health":
			response = map[string]bool{"wakeups": s.enabled, "wakeup_subscriptions": s.subscriptions, "tasks": true, "chat": true}
		case "/api/projects":
			response = []core.Status{dashStatus("p", "测试 Test", "active", 0, 0, "")}
		case "/api/projects/p/timers":
			response = []core.Timer{{ID: "watch", Thread: "main", Schedule: core.Schedule{Version: 6, Instruction: "旧定时", Due: time.Unix(1800000000, 0)}, State: "armed"}}
		case "/api/projects/p/wakeups":
			response = []core.Wakeup{s.rule}
		case "/api/projects/p/wakeups/watch/explain":
			response = core.WakeupExplanation{Rule: s.rule, Detail: "缺少 qa，待复核\x1b[2J", Observed: map[string]any{"qa": "pending"}}
		case "/api/projects/p/wakeups/watch/receipts":
			response = []core.WakeupReceipt{{Key: "watch", ID: "wr-1", Revision: 2, RunID: "run-3", Reason: "condition_met", State: "claimed", Observed: map[string]any{"dev": "done"}}, {ID: "wr-2", Reason: "timeout", State: "failed"}}
		default:
			s.t.Fatalf("unexpected GET %s", path)
		}
	}
	b, err := json.Marshal(response)
	if err != nil {
		s.t.Fatal(err)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}, nil
}

func wakeupTestModel(t *testing.T, enabled bool) (*model, *wakeupTransport) {
	t.Helper()
	at := time.Date(2035, 1, 10, 1, 2, 3, 0, time.UTC)
	s := &wakeupTransport{t: t, enabled: enabled, rule: core.Wakeup{
		WakeupSpec: core.WakeupSpec{
			Key: "watch", Thread: "chat", SourceRunID: "run-1", Instruction: strings.Repeat("核实 QA details ", 10),
			Mode: "once", Target: core.WakeupTarget{Kind: "chat"}, OnTimeout: "wake", ExpiresIn: 3600,
			Trigger: core.WakeupTrigger{Kind: "until", Match: "next", Condition: &core.WakeupCondition{Type: "tasks", IDs: []string{"dev", "qa"}, All: "done", WakeOnBlocked: true}},
		},
		State: "armed", Revision: 4, Deadline: &at, DueMS: at.UnixMilli(), LastError: "最近失败",
	}}
	m := New("http://test.invalid").(*model)
	m.api.http.Transport = s
	m.loc = location{"p", "main", timers}
	loadChat(t, m)
	return m, s
}

func TestWakeupTimersCompatibility(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		m, s := wakeupTestModel(t, enabled)
		if slices.Contains(s.paths, "/api/projects/p/wakeups") != enabled || strings.Contains(ansi.Strip(m.nav(96)), "唤醒") != enabled {
			t.Fatal(s.paths, m.nav(96))
		}
		if enabled {
			if !slices.Equal(m.keys, []string{"w:watch", "watch"}) {
				t.Fatal(m.keys)
			}
			pressKey(m, keySpecial(tea.KeyDown))
		} else if pressKey(m, keyRune('w')) != nil || m.form != nil {
			t.Fatal("legacy creation")
		}
		taskPress(t, m, keyRune('r'))
		pressKey(m, keySpecial(tea.KeyEnter))
		if !strings.Contains(m.detail(32), "旧定时") {
			t.Fatal(m.detail(32))
		}
		taskPress(t, m, keySpecial(tea.KeyEscape))
		pressKey(m, keyRune('x'))
		driveForm(m, pressKey(m, keyRune('y')))
		if !slices.Equal(s.writes, []string{"DELETE /api/projects/p/timers/watch?version=6"}) {
			t.Fatal(s.writes)
		}
		pressKey(m, keyRune('n'))
		if m.form == nil || !strings.Contains(m.form.View(), "多久后提醒") {
			t.Fatal("missing timer form")
		}
	}
}

func TestWakeupViews(t *testing.T) {
	m, s := wakeupTestModel(t, true)
	for _, width := range []int{36, 44, 60, 75, 76, 80, 98, 132} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
		assertDashboardBounds(t, m.View().Content, width, 12)
		assertDashboardBounds(t, m.grid.View(), width-4, 6)
		view := ansi.Strip(m.View().Content)
		for _, want := range []string{"watch", "待触发", "run-1", "Chat", "dev"} {
			if !strings.Contains(view, want) {
				t.Fatalf("missing %s at %d\n%s", want, width, view)
			}
		}
	}
	for _, tc := range []struct {
		key  tea.KeyPressMsg
		want []string
	}{
		{keySpecial(tea.KeyEnter), []string{"未满足", "缺少 qa", "下次复核", "最近失败", "pending", "run-1", "阻塞", "下次 dev"}},
		{keyRune('v'), []string{"wr-1", "wr-2", "run-3", "condition_met", "timeout", "done", "claimed"}},
	} {
		taskPress(t, m, tc.key)
		text := m.detail(32)
		for _, want := range tc.want {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %s in %s", want, text)
			}
		}
		for _, line := range strings.Split(text, "\n") {
			if ansi.StringWidth(line) > 32 || strings.Contains(line, "\x1b") {
				t.Fatal(line)
			}
		}
		taskPress(t, m, keySpecial(tea.KeyEscape))
	}
	if len(s.writes) > 0 {
		t.Fatal(s.writes)
	}
}

func TestWakeupActions(t *testing.T) {
	for key, action := range map[rune]string{'!': "check", 'x': "cancel", 'e': "edit"} {
		t.Run(action, func(t *testing.T) {
			m, s := wakeupTestModel(t, true)
			pressKey(m, keyRune(key))
			pressKey(m, keySpecial(tea.KeyEscape))
			if len(s.writes) > 0 || m.form != nil {
				t.Fatal("Esc submitted")
			}
			pressKey(m, keyRune(key))
			if key == 'e' {
				for _, r := range "2036-01-01T00:00:00Z" {
					pressKey(m, keyRune(r))
				}
				driveForm(m, pressKey(m, keySpecial(tea.KeyEnter)))
			}
			m.data.wakeups[0].Revision++
			if len(s.writes) > 0 || m.form == nil {
				t.Fatal("expected confirmation")
			}
			driveForm(m, pressKey(m, keyRune('y')))
			if key == 'e' {
				var got wakeupUpdate
				want := wakeupUpdate{s.rule.WakeupSpec, wakeupRevision{4}}
				at := time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC)
				want.ExpiresAt, want.ExpiresIn = &at, 0
				if !slices.Equal(s.writes, []string{"PUT /api/projects/p/wakeups/watch"}) || json.Unmarshal(s.body, &got) != nil || !reflect.DeepEqual(got, want) || bytes.Contains(s.body, []byte("expires_in_seconds")) {
					t.Fatal(s.writes, string(s.body))
				}
			} else if !slices.Equal(s.writes, []string{"POST /api/projects/p/wakeups/watch/" + action}) || string(s.body) != `{"revision":4}` {
				t.Fatal(s.writes, string(s.body))
			}
		})
	}
}

func TestWakeupCreate(t *testing.T) {
	m, s := wakeupTestModel(t, true)
	m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
	pressKey(m, keyRune('w'))
	for _, value := range []string{"follow", "", "dev，qa dev", "核实结果", "", ""} {
		assertDashboardBounds(t, m.View().Content, 36, 12)
		taskInput(t, m, value)
	}
	driveForm(m, pressKey(m, keySpecial(tea.KeyEnter)))
	if m.form == nil || len(s.writes) > 0 {
		t.Fatal("missing confirmation")
	}
	driveForm(m, pressKey(m, keyRune('y')))
	var spec core.WakeupSpec
	if !slices.Equal(s.writes, []string{"POST /api/projects/p/wakeups"}) || json.Unmarshal(s.body, &spec) != nil || spec.Key != "follow" || spec.Thread != "chat" || spec.SourceRunID != "" || spec.Target.Kind != "chat" || spec.Trigger.Kind != "until" || spec.Trigger.Condition == nil || spec.Trigger.Condition.All != "done" || !slices.Equal(spec.Trigger.Condition.IDs, []string{"dev", "qa"}) || spec.Instruction != "核实结果" || spec.ExpiresIn != 86400 || spec.OnTimeout != "wake" {
		t.Fatal(s.writes, string(s.body), m.hint())
	}
}

func TestWakeupTaskAndChat(t *testing.T) {
	m, s := wakeupTestModel(t, true)
	m.loc.page = chatView
	m.loc.thread = "chat"
	taskPress(t, m, keyRune('w'))
	if len(m.keys) != 1 || len(m.data.timers) != 0 {
		t.Fatal(m.keys)
	}
	taskPress(t, m, keyRune('f'))
	if len(m.keys) != 2 {
		t.Fatal(m.keys)
	}
	s.rule.State = "fired"
	taskPress(t, m, keyRune('r'))
	for _, k := range "e!" {
		if pressKey(m, keyRune(k)) != nil || m.form != nil {
			t.Fatal("changed a terminal rule")
		}
	}
	task := core.Task{Status: "waiting", WaitKind: "wakeup", WakeupID: "watch"}
	detail := taskDetail(task, 32)
	if !strings.Contains(detail, "等条件") || !strings.Contains(detail, "watch") || strings.Contains(detail, "问题") {
		t.Fatal(detail)
	}
	task = core.Task{Status: "todo", ResumeReceiptID: "wr-1"}
	if !strings.Contains(taskDetail(task, 32), "wr-1") {
		t.Fatal("missing resume receipt")
	}
	chat := conversation(core.Thread{Events: []core.Entry{{Event: core.Event{Type: "wakeup.fired", Payload: map[string]any{"wakeup": core.WakeupReceipt{Key: "watch", Reason: "timeout"}}}}}}, 64, false)
	if !strings.Contains(chat, "Baton · 唤醒") || !strings.Contains(chat, "timeout") {
		t.Fatal(chat)
	}
}

func TestWakeupThreadTimerAndValidation(t *testing.T) {
	m, s := wakeupTestModel(t, true)
	m.loc.page = chatView
	m.loc.thread = "review"
	taskPress(t, m, keyRune('w'))
	if len(m.keys) != 0 {
		t.Fatal("other thread leaked", m.keys)
	}
	pressKey(m, keyRune('n'))
	taskInput(t, m, "")
	pressKey(m, keyRune('A'))
	driveForm(m, pressKey(m, keySpecial(tea.KeyEnter)))
	if !slices.Equal(s.writes, []string{"POST /api/projects/p/timers"}) || !bytes.Contains(s.body, []byte(`"thread_id":"review"`)) {
		t.Fatal(s.writes, string(s.body))
	}
	for _, text := range []string{"", ", ，", "../bad"} {
		if _, err := wakeupTaskIDs(text); err == nil {
			t.Fatal(text)
		}
	}
	for _, text := range []string{"0s", "-1m", "2020-01-01T00:00:00Z", "bad"} {
		if _, _, err := parseWakeupExpiry(text); err == nil {
			t.Fatal(text)
		}
	}
}
