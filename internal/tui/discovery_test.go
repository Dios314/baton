package tui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestLivePickerSwitchAndCommit(t *testing.T) {
	x := core.Execution{Provider: "codebuddy", Model: "flash", Effort: "max"}
	b := executionPickerBase{agent: core.AgentInfo{Name: "codebuddy"}, model: x.Model, effort: x.Effort, catalog: core.Capability{
		Source: "acp", Efforts: []string{"fallback"},
		Models: []core.ModelOption{
			{ID: "flash", Efforts: []string{"low", "max"}},
			{ID: "second", Efforts: []string{"balanced"}},
			{ID: "plain", Efforts: []string{}},
			{ID: "other"},
		},
	}}
	p := executionPickerState{x: &x, provider: x.Provider, mode: executionCustom, bases: []executionPickerBase{b}, scope: "当前会话"}
	form := huh.NewForm(p.modelGroups(&p.bases[0], 70)...).WithWidth(76).WithHeight(18)
	pumpPickerCmd(t, form, form.Init(), 0)
	pickerSend(t, form, keySpecial(tea.KeyDown))
	pickerSend(t, form, keySpecial(tea.KeyEnter))
	requirePickerText(t, pickerView(form), []string{"推理强度", "second", "balanced"}, []string{"max", "fallback"})
	pickerSend(t, form, keySpecial(tea.KeyDown))
	pickerSend(t, form, keySpecial(tea.KeyEnter))
	if form.State != huh.StateCompleted || x.Model != "second" || x.Effort != "balanced" {
		t.Fatal(x, pickerView(form))
	}
	b.model = "plain"
	if b.permits("fallback") || b.permits("max") {
		t.Fatal("explicit no-effort inherited another level")
	}
	b.model = "other"
	if !b.permits("fallback") || b.permits("max") {
		t.Fatal("missing provider levels")
	}
}

func TestQuotaViewGroupsAndResets(t *testing.T) {
	at := time.Date(2027, 1, 1, 4, 45, 0, 0, time.Local)
	rows := []core.Capability{
		{AgentInfo: core.AgentInfo{Name: "codex"}, Quotas: []core.QuotaWindow{{Window: "weekly", Remaining: 42, ResetsAt: &at}}},
		{AgentInfo: core.AgentInfo{Name: "agy"}, Quotas: []core.QuotaWindow{
			{Group: "A", Window: "weekly", Remaining: 0}, {Group: "A", Window: "5h", Remaining: 100},
			{Group: "另一组", Window: "5h", Remaining: 25},
		}},
	}
	for _, width := range []int{32, 80} {
		v := quotaView(rows, width)
		for _, line := range strings.Split(v, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatal(width, line)
			}
		}
		requirePickerText(t, v, []string{"Codex", "agy", "42.0%", "100.0%", "25.0%", "另一组", "未上报"}, nil)
		if strings.Count(v, "5 小时") != 3 || strings.Count(v, "每周") != 3 {
			t.Fatal(v)
		}
		if width == 80 {
			requirePickerText(t, v, []string{"01/01 04:45 重置", fieldRow("5 小时", "未上报")}, nil)
		}
	}
}

func TestDiscoverCanceledRequestsCannotChangeSelection(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	m := New("http://localhost").(*model)
	m.live = discoveryView{cancel: cancel, id: 20, open: func([]core.Capability) tea.Cmd { t.Fatal("stale action"); return nil }}
	m.Update(keySpecial(tea.KeyEsc))
	if ctx.Err() == nil {
		t.Fatal("not canceled")
	}
	m.Update(discoveryResult{id: 20, kind: "models"})
	if m.form != nil || m.title != "" {
		t.Fatal("late response opened dialog")
	}
}

func TestDiscoverOnlyOnDemand(t *testing.T) {
	calls := make(chan string, 5)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- r.URL.RequestURI()
		w.Write([]byte(`[{"name":"codex","available":true,"models":[{"id":"new"}]}]`))
	}))
	defer s.Close()
	m := New(s.URL).(*model)
	m.data.discovery, m.data.tunable = true, true
	cmd := m.withAgents(func() tea.Cmd { return nil })
	m.Update(cmd())
	if len(m.data.agents) != 1 || m.data.agents[0].Name != "codex" || <-calls != "/api/agents" {
		t.Fatal(m.data.agents)
	}
	var n int
	for range 2 {
		cmd = m.discover("models", "codex", func(data []core.Capability) tea.Cmd { n += len(data); return nil })
		m.Update(cmd())
		if <-calls != "/api/agents/models?provider=codex" {
			t.Fatal("unscoped probe")
		}
	}
	if n != 2 || len(calls) != 0 {
		t.Fatal(n, len(calls))
	}
}
