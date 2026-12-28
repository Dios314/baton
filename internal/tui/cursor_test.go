package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func TestTerminalCursor(t *testing.T) {
	m, _ := taskTestModel(t, true)
	m.data.chat = true
	ui := Terminal(m).(*terminal)
	ui.Update(tea.WindowSizeMsg{Width: 132, Height: 28})
	for _, s := range []string{"c", "q", "x", "7", "8", "l", "?", "ctrl+g", "ctrl+r"} {
		if _, cmd := ui.Update(actionKey(s)); cmd != nil || m.loc.page != dashboard || ui.modal() {
			t.Fatal("physical hotkey", s)
		}
	}
	view := ansi.Strip(ui.View().Content)
	if !strings.Contains(view, "长程开发") || strings.Contains(view, "7 任务") || strings.Contains(view, "q 退出") {
		t.Fatal(view)
	}
	move := func(label string, y int) {
		line := strings.Split(ansi.Strip(ui.View().Content), "\n")[y]
		pos := strings.Index(line, label)
		if pos < 0 {
			t.Fatal(line, label)
		}
		_, cmd := ui.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: ansi.StringWidth(line[:pos]), Y: y})
		if cmd == nil {
			t.Fatal("no action", label)
		}
		ui.Update(cmd())
	}
	move("Outbox", 1)
	if m.loc.page != outbox || len(m.keys) != 1 {
		t.Fatal(m.loc)
	}
	ui.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 5, Y: 4})
	if m.title != "Outbox · 通知详情" {
		t.Fatal(m.title)
	}
	ui.Update(actionKey("esc"))
	move("任务", 1)
	if m.loc.page != tasks || len(m.keys) != 2 {
		t.Fatal(m.loc)
	}
	ui.Update(actionKey("tab"))
	ui.Update(actionKey("right"))
	ui.Update(actionKey("esc"))
	if ui.focus != bodyRegion {
		t.Fatal(ui.focus)
	}
	for _, w := range []int{36, 46, 78, 128} {
		ui.Update(tea.WindowSizeMsg{Width: w, Height: 15})
		_, n := ui.pages()
		for i := 0; i <= n; i++ {
			ui.focus = pagesRegion
			ui.index = i
			assertDashboardBounds(t, ui.View().Content, w, 15)
		}
	}
}
func TestLongDevelopmentDraft(t *testing.T) {
	m, _ := taskTestModel(t, true)
	m.data.chat = true
	m.data.status.ID = "p"
	ui := Terminal(m).(*terminal)
	ui.Update(tea.WindowSizeMsg{Width: 112, Height: 28})
	ui.Update(actionKey("down"))
	ui.Update(actionKey("right"))
	ui.Update(actionKey("enter"))
	if m.loc.page != chatView || !strings.Contains(m.input.Value(), "唤醒") || !m.startTyping {
		t.Fatal(m.loc, m.input.Value())
	}
	m.ready = true
	m.composing = true
	m.input.Focus()
	m.input.Reset()
	for _, key := range "q8cg" {
		ui.Update(actionKey(string(key)))
	}
	if m.input.Value() != "q8cg" {
		t.Fatal(m.input.Value())
	}
}
