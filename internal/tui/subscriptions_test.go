package tui

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func subscriptionModel(t *testing.T, status string) (*model, *wakeupTransport) {
	t.Helper()
	m, s := wakeupTestModel(t, true)
	s.subscriptions = true
	s.rule.State = status
	s.rule.Mode = "edge"
	s.rule.Fires, s.rule.MaxFires, s.rule.Cooldown = 3, 10, 300
	s.rule.CheckState, s.rule.CheckSummary, s.rule.CheckFingerprint = "unknown", "等待 CI \x1b[2J"+strings.Repeat("混排 text", 20), "build.45"
	s.rule.Trigger = core.WakeupTrigger{Kind: "until", Condition: &core.WakeupCondition{Type: "check", CheckID: "probe", Interval: 60}}
	loadChat(t, m)
	if !m.data.hasSubscriptions {
		t.Fatal("missing subscription capability")
	}
	return m, s
}

func TestSubscriptionCapability(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		m, s := wakeupTestModel(t, enabled)
		if pressKey(m, keyRune('b')) != nil || m.form != nil {
			t.Fatal("new form on old server")
		}
		pressKey(m, keyRune('?'))
		if strings.Contains(m.detail(80), "订阅") {
			t.Fatal("unexpected help")
		}
		taskPress(t, m, keySpecial(tea.KeyEscape))
		taskPress(t, m, keyRune('p'))
		if m.loc.page != projects || len(s.writes) > 0 {
			t.Fatal("lost project navigation")
		}
	}
	m, s := subscriptionModel(t, "armed")
	pressKey(m, keyRune('?'))
	if !strings.Contains(m.detail(80), "b 新建") || !strings.Contains(m.detail(80), "p 暂停") {
		t.Fatal(m.detail(80))
	}
	taskPress(t, m, keySpecial(tea.KeyEscape))
	pressKey(m, keyRune('w'))
	if m.form == nil || !strings.Contains(m.form.View(), "任务完成跟进") {
		t.Fatal("task form replaced")
	}
	pressKey(m, keySpecial(tea.KeyEscape))
	taskPress(t, m, keyRune('P'))
	if m.loc.page != projects || len(s.writes) > 0 {
		t.Fatal("lost project navigation")
	}
}

func TestSubscriptionActions(t *testing.T) {
	for _, tc := range []struct {
		status string
		key    rune
		action string
	}{
		{"armed", 'p', "pause"}, {"paused", 'p', "resume"}, {"armed", '!', "check"}, {"paused", 'x', "cancel"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			m, s := subscriptionModel(t, tc.status)
			pressKey(m, keyRune(tc.key))
			if m.form == nil || len(s.writes) > 0 {
				t.Fatal("missing confirmation")
			}
			pressKey(m, keySpecial(tea.KeyEscape))
			if m.form != nil || len(s.writes) > 0 {
				t.Fatal("esc wrote")
			}
			pressKey(m, keyRune(tc.key))
			m.data.wakeups[0].Revision++
			driveForm(m, pressKey(m, keyRune('y')))
			if !slices.Equal(s.writes, []string{"POST /api/projects/p/wakeups/watch/" + tc.action}) || string(s.body) != `{"revision":4}` {
				t.Fatal(s.writes, string(s.body))
			}
		})
	}
	m, s := subscriptionModel(t, "paused")
	if pressKey(m, keyRune('!')) != nil || m.form != nil {
		t.Fatal("checked paused rule")
	}
	pressKey(m, keyRune('e'))
	for _, r := range "2h" {
		pressKey(m, keyRune(r))
	}
	driveForm(m, pressKey(m, keySpecial(tea.KeyEnter)))
	driveForm(m, pressKey(m, keyRune('y')))
	var got wakeupUpdate
	want := wakeupUpdate{s.rule.WakeupSpec, wakeupRevision{4}}
	want.ExpiresIn = 7200
	if !slices.Equal(s.writes, []string{"PUT /api/projects/p/wakeups/watch"}) || json.Unmarshal(s.body, &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(s.writes, string(s.body))
	}
	m, s = subscriptionModel(t, "armed")
	pressKey(m, keyRune('p'))
	s.subscriptions = false
	loadChat(t, m)
	driveForm(m, pressKey(m, keyRune('y')))
	if len(s.writes) > 0 || m.retry != nil {
		t.Fatal("write after downgrade")
	}
	for _, status := range []string{"expired", "fired", "cancelled"} {
		m, s = subscriptionModel(t, status)
		if pressKey(m, keyRune('p')) != nil || m.form != nil || len(s.writes) > 0 {
			t.Fatal(status)
		}
	}
}

func TestSubscriptionCreate(t *testing.T) {
	const path = "artifacts/report.json"
	for _, tc := range []struct {
		kind    int
		inputs  []string
		mode    string
		trigger core.WakeupTrigger
	}{
		{0, []string{path, "down"}, "once", core.WakeupTrigger{Kind: "on", Event: "file.deleted", Path: path}},
		{1, []string{path, "down", "down"}, "edge", core.WakeupTrigger{Kind: "until", Match: "next", Condition: &core.WakeupCondition{Type: "file", All: "changed", Path: path}}},
		{2, []string{"ci", "build.completed"}, "repeat", core.WakeupTrigger{Kind: "on", Event: "signal", Source: "ci", SignalType: "build.completed"}},
		{3, []string{"probe", ""}, "edge", core.WakeupTrigger{Kind: "until", Condition: &core.WakeupCondition{Type: "check", CheckID: "probe", Interval: 60}}},
	} {
		t.Run(wakeupCondition(tc.trigger), func(t *testing.T) {
			m, s := subscriptionModel(t, "armed")
			m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
			m.wakeThread = "review"
			pressKey(m, keyRune('b'))
			choose := func(n int) {
				for range n {
					pressKey(m, keySpecial(tea.KeyDown))
				}
				taskInput(t, m, "")
				assertDashboardBounds(t, m.View().Content, 36, 12)
			}
			choose(tc.kind)
			for _, value := range tc.inputs {
				if value == "down" {
					choose(1)
				} else {
					taskInput(t, m, value)
				}
			}
			choose(slices.Index([]string{"once", "repeat", "edge"}, tc.mode))
			want := core.WakeupSpec{Key: "observe", Thread: "review", Target: core.WakeupTarget{Kind: "chat"}, Trigger: tc.trigger, Mode: tc.mode, ExpiresIn: 86400, OnTimeout: "end", Instruction: "更新结果"}
			if tc.mode != "once" {
				for range 2 {
					pressKey(m, keySpecial(tea.KeyBackspace))
				}
				taskInput(t, m, "5m")
				taskInput(t, m, "")
				want.Cooldown = 300
				want.MaxFires = 100
			}
			for _, value := range []string{"observe", "", "更新结果", ""} {
				taskInput(t, m, value)
			}
			driveForm(m, pressKey(m, keySpecial(tea.KeyEnter)))
			if m.form == nil || len(s.writes) > 0 || !strings.Contains(m.form.View(), "创建") {
				t.Fatal("expected confirmation", m.View().Content)
			}
			driveForm(m, pressKey(m, keyRune('y')))
			var got core.WakeupSpec
			if !slices.Equal(s.writes, []string{"POST /api/projects/p/wakeups"}) || json.Unmarshal(s.body, &got) != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("%v %s want %+v", s.writes, s.body, want)
			}
		})
	}
}

func TestSubscriptionViews(t *testing.T) {
	m, s := subscriptionModel(t, "paused")
	for _, width := range []int{36, 42, 53, 54, 60, 75, 76, 80, 93, 94, 120} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
		assertDashboardBounds(t, m.View().Content, width, 12)
		assertDashboardBounds(t, m.grid.View(), width-4, 6)
		view := ansi.Strip(m.View().Content)
		for _, want := range []string{"已暂停", "edge", "3/10", "p 恢复", "订阅", "check"} {
			if !strings.Contains(view, want) {
				t.Fatalf("missing %s at %d\n%s", want, width, view)
			}
		}
	}
	taskPress(t, m, keySpecial(tea.KeyEnter))
	text := m.detail(32)
	for _, want := range []string{"edge", "3/10", "300 秒", "check probe", "unknown", "等待 CI", "build.45"} {
		if !strings.Contains(text, want) {
			t.Fatal(want, text)
		}
	}
	lead := core.WakeupReceipt{ID: "wr-main", Key: "watch", Sequence: 1, Instruction: "第一份"}
	other := core.WakeupReceipt{ID: "wr-next", Key: "watch", Sequence: 2, LeaderID: lead.ID, Lineage: []string{"ci", "watch"}, Instruction: "第二份"}
	history := wakeupHistory([]core.WakeupReceipt{other}, 32)
	for _, want := range []string{"wr-main", "wr-next", "触发序号", "ci → watch"} {
		if !strings.Contains(history, want) {
			t.Fatal(want, history)
		}
	}
	for _, line := range strings.Split(text+"\n"+history, "\n") {
		if ansi.StringWidth(line) > 32 || strings.Contains(line, "\x1b") {
			t.Fatal(line)
		}
	}
	thread := core.Thread{Events: []core.Entry{{Event: core.Event{Type: "wakeup.fired", Payload: map[string]any{"wakeup": lead, "wakeups": []any{lead, other}}}}}}
	chat := conversation(thread, 60, false)
	if strings.Count(chat, "第一份") != 1 || strings.Count(chat, "第二份") != 1 || len(s.writes) > 0 {
		t.Fatal(chat)
	}
}

func TestSubscriptionValidation(t *testing.T) {
	for _, bad := range []string{"4s", "24h1s", "5001ms", "bad"} {
		if _, err := subscriptionSeconds(bad, true); err == nil {
			t.Fatal(bad)
		}
	}
	for _, valid := range []string{"5s", "24h"} {
		if _, err := subscriptionSeconds(valid, true); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"-1s", "0.5s", "bad"} {
		if _, err := subscriptionSeconds(bad, false); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestSubscriptionFormRejectsInvalidValues(t *testing.T) {
	m, s := subscriptionModel(t, "armed")
	reject := func(value string) {
		t.Helper()
		for _, c := range value {
			pressKey(m, keyRune(c))
		}
		driveForm(m, pressKey(m, keySpecial(tea.KeyEnter)))
		if m.form == nil || len(m.form.Errors()) == 0 || len(s.writes) != 0 {
			t.Fatalf("accepted %q: %s", value, m.View().Content)
		}
		pressKey(m, keySpecial(tea.KeyEscape))
	}
	pressKey(m, keyRune('b'))
	taskInput(t, m, "")
	reject("../report.json")
	pressKey(m, keyRune('b'))
	for range 2 {
		pressKey(m, keySpecial(tea.KeyDown))
	}
	taskInput(t, m, "")
	taskInput(t, m, "ci")
	reject("")
	pressKey(m, keyRune('b'))
	taskInput(t, m, "")
	taskInput(t, m, "artifacts/report.json")
	taskInput(t, m, "")
	pressKey(m, keySpecial(tea.KeyDown))
	taskInput(t, m, "")
	taskInput(t, m, "")
	reject("1") // Append to the default limit of 100.
}
