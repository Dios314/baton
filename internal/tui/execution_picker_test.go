package tui

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
)

func pickerTestAgents() []core.AgentInfo {
	return []core.AgentInfo{
		{Name: "codex", Available: true, Model: "gpt-5"},
		{Name: "claude", Available: true, Model: "sonnet"},
		{Name: "missing", Available: false, Model: "ghost-model"},
	}
}

func pickerTestProfiles() map[string]core.Profile {
	return map[string]core.Profile{
		"review": {Provider: "codex"},
		"team":   {Provider: "claude", Model: "sonnet", Effort: "high"},
	}
}

// pumpPickerCmd executes Huh's initialization and update commands without
// starting a Bubble Tea program. Batch and sequence messages are unpacked so
// field focus and validation run like they do in the real TUI dialog.
func pumpPickerCmd(t *testing.T, form *huh.Form, cmd tea.Cmd, depth int) {
	t.Helper()
	if cmd == nil || depth > 80 {
		return
	}
	msg := runPickerCmd(cmd)
	if msg == nil {
		return
	}
	value := reflect.ValueOf(msg)
	if value.Kind() == reflect.Slice {
		for i := 0; i < value.Len(); i++ {
			if next, ok := value.Index(i).Interface().(tea.Cmd); ok {
				pumpPickerCmd(t, form, next, depth+1)
			}
		}
		return
	}
	if _, ok := msg.(tea.WindowSizeMsg); ok {
		return
	}
	_, next := form.Update(msg)
	pumpPickerCmd(t, form, next, depth+1)
}

// runPickerCmd skips slow async ticks (text inputs schedule a 530ms cursor
// blink when focused); immediate Huh transition commands return at once.
func runPickerCmd(cmd tea.Cmd) tea.Msg {
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		return msg
	case <-time.After(20 * time.Millisecond):
		return nil
	}
}

func openExecutionPicker(t *testing.T, width int, scope string, x *core.Execution, agents []core.AgentInfo, profiles map[string]core.Profile, current core.AgentInfo) *huh.Form {
	t.Helper()
	catalogs := map[string]core.Capability{
		"codex":  {Efforts: []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}},
		"claude": {Efforts: []string{"low", "medium", "high", "max"}},
	}
	p, groups := executionGroups(scope, x, agents, profiles, current, width)
	for i := range p.bases {
		b := &p.bases[i]
		b.catalog = catalogs[b.agent.Name]
		groups = append(groups, p.modelGroups(b, max(22, width-10))...)
	}
	if len(groups) == 0 {
		t.Fatal("executionGroups returned no groups")
	}
	form := huh.NewForm(groups...).WithTheme(huh.ThemeFunc(huh.ThemeCatppuccin)).WithShowHelp(false).WithWidth(width).WithHeight(24)
	pumpPickerCmd(t, form, form.Init(), 0)
	return form
}

func pickerSend(t *testing.T, form *huh.Form, msg tea.Msg) {
	t.Helper()
	_, cmd := form.Update(msg)
	pumpPickerCmd(t, form, cmd, 0)
}

func pickerSendRune(t *testing.T, form *huh.Form, r rune) {
	t.Helper()
	pickerSend(t, form, keyRune(r))
}

func pickerView(form *huh.Form) string {
	return ansi.Strip(form.View())
}

func requirePickerText(t *testing.T, view string, want []string, unwanted []string) {
	t.Helper()
	for _, text := range want {
		if !strings.Contains(view, text) {
			t.Fatalf("picker missing %q:\n%s", text, view)
		}
	}
	for _, text := range unwanted {
		if strings.Contains(view, text) {
			t.Fatalf("picker contains unwanted %q:\n%s", text, view)
		}
	}
}

func TestExecutionGroupsQuickSaveFollowAndProfile(t *testing.T) {
	current := core.AgentInfo{Name: "codex", Available: true, Model: "gpt-5", Effort: "max"}

	t.Run("follow clears existing override", func(t *testing.T) {
		x := &core.Execution{Provider: "codex", Model: "gpt-5", Effort: "high"}
		form := openExecutionPicker(t, 72, "当前任务", x, pickerTestAgents(), pickerTestProfiles(), current)
		view := pickerView(form)
		requirePickerText(t, view,
			[]string{"执行配置", "范围", "当前任务", "默认", "codex", "gpt-5", "跟随项目", "review", "team", "自定义"},
			[]string{"missing", "ghost-model"})

		// Prefill opened custom; move back to "跟随项目" and submit without
		// filling any other field.
		for i := 0; i < 3; i++ {
			pickerSend(t, form, keySpecial(tea.KeyUp))
		}
		pickerSend(t, form, keySpecial(tea.KeyEnter))
		if form.State != huh.StateCompleted {
			t.Fatalf("follow selection did not complete quickly: state=%v\n%s", form.State, pickerView(form))
		}
		if *x != (core.Execution{}) {
			t.Fatalf("follow selection should clear overrides, got %+v", *x)
		}
	})

	t.Run("named profile saves without extra fields", func(t *testing.T) {
		x := &core.Execution{}
		form := openExecutionPicker(t, 72, "当前会话", x, pickerTestAgents(), pickerTestProfiles(), current)
		requirePickerText(t, pickerView(form), []string{"当前会话", "跟随项目", "review", "team", "自定义"}, []string{"missing"})
		pickerSend(t, form, keySpecial(tea.KeyDown))
		pickerSend(t, form, keySpecial(tea.KeyEnter))
		if form.State != huh.StateCompleted {
			t.Fatalf("profile selection did not complete quickly: state=%v\n%s", form.State, pickerView(form))
		}
		if *x != (core.Execution{Profile: "review"}) {
			t.Fatalf("profile selection = %+v, want profile review only", *x)
		}
	})
}

func TestExecutionGroupsCustomEffortAndBaseSwitch(t *testing.T) {
	current := core.AgentInfo{Name: "codex", Available: true, Model: "gpt-5", Effort: "max"}

	t.Run("custom accepts default model and uses base effort levels", func(t *testing.T) {
		x := &core.Execution{}
		form := openExecutionPicker(t, 72, "当前会话", x, pickerTestAgents(), pickerTestProfiles(), current)

		// follow -> review -> team -> custom.
		for i := 0; i < 3; i++ {
			pickerSend(t, form, keySpecial(tea.KeyDown))
		}
		pickerSend(t, form, keySpecial(tea.KeyEnter))
		view := pickerView(form)
		requirePickerText(t, view,
			[]string{"自定义底座", "Agent CLI", "codex", "gpt-5", "claude", "sonnet", "当前会话"},
			[]string{"missing", "ghost-model"})

		// Accept the current default base (codex).
		pickerSend(t, form, keySpecial(tea.KeyEnter))
		view = pickerView(form)
		requirePickerText(t, view,
			[]string{"自定义配置", "模型 ID", "gpt-5", "强度", "继承", "ultra", "persistent", "当前会话"},
			[]string{"claude", "sonnet"})

		// Accept prefilled model ID, then pick "high" from codex levels.
		pickerSend(t, form, keySpecial(tea.KeyEnter))
		for i := 0; i < 5; i++ {
			pickerSend(t, form, keySpecial(tea.KeyDown))
		}
		pickerSend(t, form, keySpecial(tea.KeyEnter))
		if form.State != huh.StateCompleted {
			t.Fatalf("custom selection did not complete: state=%v\n%s", form.State, pickerView(form))
		}
		want := core.Execution{Provider: "codex", Model: "gpt-5", Effort: "high"}
		if *x != want {
			t.Fatalf("custom selection = %+v, want %+v", *x, want)
		}
	})

	t.Run("switching base drops previous model and effort", func(t *testing.T) {
		x := &core.Execution{Provider: "codex", Model: "gpt-5", Effort: "max"}
		form := openExecutionPicker(t, 72, "新任务", x, pickerTestAgents(), pickerTestProfiles(), current)

		pickerSend(t, form, keySpecial(tea.KeyEnter)) // accept custom mode
		pickerSend(t, form, keySpecial(tea.KeyDown))  // codex -> claude
		pickerSend(t, form, keySpecial(tea.KeyEnter)) // commit base switch
		if want := (core.Execution{Provider: "claude", Model: "sonnet"}); *x != want {
			t.Fatalf("after base switch = %+v, want %+v", *x, want)
		}
		view := pickerView(form)
		requirePickerText(t, view,
			[]string{"自定义配置", "sonnet", "claude", "low", "medium", "high", "max", "新任务"},
			[]string{"gpt-5", "xhigh", "ultra", "persistent"})

		pickerSend(t, form, keySpecial(tea.KeyEnter)) // accept claude model
		pickerSend(t, form, keySpecial(tea.KeyEnter)) // inherit effort
		if form.State != huh.StateCompleted {
			t.Fatalf("switched custom selection did not complete: state=%v\n%s", form.State, pickerView(form))
		}
		want := core.Execution{Provider: "claude", Model: "sonnet"}
		if *x != want {
			t.Fatalf("switched selection = %+v, want %+v", *x, want)
		}
	})

	t.Run("unavailable prefilled base is not offered or carried", func(t *testing.T) {
		x := &core.Execution{Provider: "missing", Model: "old-model", Effort: "max"}
		form := openExecutionPicker(t, 72, "当前任务", x, pickerTestAgents(), pickerTestProfiles(), current)
		pickerSend(t, form, keySpecial(tea.KeyEnter))
		requirePickerText(t, pickerView(form), []string{"codex", "gpt-5", "claude", "sonnet"}, []string{"missing", "ghost-model", "old-model"})
		pickerSend(t, form, keySpecial(tea.KeyEnter))
		if want := (core.Execution{Provider: "codex", Model: "gpt-5"}); *x != want {
			t.Fatalf("fallback after unavailable prefill = %+v, want %+v", *x, want)
		}
	})
}

func TestExecutionGroupsPrefillAndClear(t *testing.T) {
	current := core.AgentInfo{Name: "codex", Available: true, Model: "gpt-5"}
	x := &core.Execution{Provider: "claude", Model: "sonnet-custom", Effort: "high"}
	form := openExecutionPicker(t, 32, "当前会话", x, pickerTestAgents(), nil, current)

	pickerSend(t, form, keySpecial(tea.KeyEnter)) // keep custom
	pickerSend(t, form, keySpecial(tea.KeyEnter)) // keep prefilled base claude
	requirePickerText(t, pickerView(form), []string{"sonnet-custom", "当前会话"}, nil)
	if want := (core.Execution{Provider: "claude", Model: "sonnet-custom", Effort: "high"}); *x != want {
		t.Fatalf("prefill not preserved: %+v", *x)
	}

	// Clear the prefilled model ID back to following the host default.
	for i := 0; i < len("sonnet-custom"); i++ {
		pickerSend(t, form, keySpecial(tea.KeyBackspace))
	}
	pickerSend(t, form, keySpecial(tea.KeyEnter))
	if want := (core.Execution{Provider: "claude", Effort: "high"}); *x != want {
		t.Fatalf("model not cleared: %+v", *x)
	}

	// Change prefilled "high" back to inherit.
	for i := 0; i < 3; i++ {
		pickerSend(t, form, keySpecial(tea.KeyUp))
	}
	pickerSend(t, form, keySpecial(tea.KeyEnter))
	if form.State != huh.StateCompleted {
		t.Fatalf("prefill clear form did not complete: state=%v\n%s", form.State, pickerView(form))
	}
	if want := (core.Execution{Provider: "claude"}); *x != want {
		t.Fatalf("cleared custom override = %+v, want %+v", *x, want)
	}
}
