package tui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestDashboardSessionFlow(t *testing.T) {
	ss := []core.ChatSession{
		{ProjectID: "b", Thread: "review", Title: "审查图标", Agent: "claude", LastAgent: "claude", Model: "sonnet", Session: "cli-882", Updated: time.Now(), Turns: 3, State: "ready"},
		{ProjectID: "a", Thread: "review", Title: "对照报价", Agent: "default", LastAgent: "codebuddy", Model: "deepseek", Turns: 1, State: "waiting_human"},
	}
	posts := make(chan core.ChatInput, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encode := func(v any) { json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/api/health":
			encode(map[string]any{"chat": true, "chat_sessions": true, "model": "codebuddy", "long_work": false})
		case "/api/projects":
			encode([]core.Status{{Control: core.Control{Project: core.Project{ID: "a", Title: "Project A"}}}, {Control: core.Control{Project: core.Project{ID: "b", Title: "Project B"}}}})
		case "/api/chat/sessions":
			encode(ss)
		case "/api/projects/b/chat/sessions/review":
			encode(ss[0])
		case "/api/projects/b/threads/review":
			encode(core.Thread{ID: "review", Messages: []core.Message{{Kind: "message", State: "delivered", Text: "历史图标结果", Agent: "claude"}}})
		case "/api/projects/a/threads/review":
			encode(core.Thread{ID: "review", Messages: []core.Message{{Kind: "message", State: "delivered", Text: "采购结果", Agent: "codebuddy"}}})
		case "/api/projects/b/file", "/api/projects/a/file":
			encode(document{})
		case "/api/projects/b/files", "/api/projects/a/files":
			encode([]core.Document{})
		case "/api/projects/b/chat":
			var in core.ChatInput
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			posts <- in
			encode(map[string]bool{"ok": true})
		default:
			if strings.HasPrefix(r.URL.Path, "/api/projects/b/threads/chat-") {
				encode(core.Thread{})
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	launch := func(m *model) {
		m.Update(tea.WindowSizeMsg{Width: 116, Height: 28})
		m.Update(m.refresh()())
		if !m.ready {
			t.Fatal("not ready", m.problem)
		}
	}
	m := NewDashboard(server.URL).(*model)
	launch(m)
	frame := func() string { return ansi.Strip(m.View().Content) }
	key := func(k rune) tea.Cmd { return pressKey(m, keyRune(k)) }
	apply := func(cmd tea.Cmd) {
		if cmd == nil {
			t.Fatal("no command")
		}
		m.Update(cmd())
		if m.problem != "" {
			t.Fatal(m.problem)
		}
	}
	if m.loc.project != "b" || !strings.Contains(frame(), "仪表盘") {
		t.Fatal(m.loc, frame())
	}
	apply(key('c'))
	draft := m.loc.thread
	if !m.composing || !strings.HasPrefix(draft, "chat-") || len(posts) != 0 {
		t.Fatal(m.loc)
	}
	m.input.SetValue("/resume")
	apply(pressKey(m, keySpecial(tea.KeyEnter)))
	if m.loc.page != sessionList || len(m.history.visible) != 1 || !strings.Contains(frame(), "cli-882") {
		t.Fatal(frame())
	}
	pressKey(m, keySpecial(tea.KeyTab))
	if len(m.history.visible) != 2 {
		t.Fatal(frame())
	}
	for _, width := range []int{36, 54, 80, 117} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 18})
		for _, l := range strings.Split(m.View().Content, "\n") {
			if ansi.StringWidth(l) > width {
				t.Fatalf("wide line %q", l)
			}
		}
	}
	key('/')
	pressKey(m, tea.PasteMsg{Content: "deepseek"})
	pressKey(m, keySpecial(tea.KeyEnter))
	if len(m.history.visible) != 1 || m.history.visible[0].ProjectID != "a" {
		t.Fatal(frame())
	}
	apply(pressKey(m, keySpecial(tea.KeyEnter)))
	if m.loc.thread != "review" || m.loc.project != "a" || m.chatAgent() != "" || !strings.Contains(frame(), "采购结果") || strings.Contains(frame(), "图标结果") {
		t.Fatal(m.loc, frame())
	}
	restored, err := Resume(server.URL, "b", "review")
	if err != nil {
		t.Fatal(err)
	}
	m = restored.(*model)
	launch(m)
	if m.chatAgent() != "claude" || !strings.Contains(frame(), "历史图标结果") || len(posts) != 0 {
		t.Fatal(frame())
	}
	key('i')
	m.input.SetValue("继续")
	apply(pressKey(m, keySpecial(tea.KeyEnter)))
	if len(posts) != 1 {
		t.Fatal("no message received")
	}
	if msg := <-posts; msg.Agent != "claude" || msg.Thread != "review" || msg.Text != "继续" {
		t.Fatal(msg)
	}
	if _, err = Resume(server.URL, "a", "typo"); err == nil {
		t.Fatal("unknown session accepted")
	}
}

func TestSessionListRefreshKeepsProjectThread(t *testing.T) {
	m := NewDashboard("http://localhost").(*model)
	m.loc = location{"a", "main", sessionList}
	m.ready = true
	m.data = snapshot{chat: true, hasSessions: true, projects: []core.Status{{}}, sessions: []core.ChatSession{{ProjectID: "a", Thread: "chat"}, {ProjectID: "b", Thread: "chat"}}}
	m.layout(true)
	m.grid.SetCursor(1)
	m.data.sessions[0], m.data.sessions[1] = m.data.sessions[1], m.data.sessions[0]
	m.layout(false)
	if s, ok := m.selectedSession(); !ok || s.ProjectID != "b" {
		t.Fatal(s)
	}
}
