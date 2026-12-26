package tui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestReconnectAndIgnoreOldRead(t *testing.T) {
	offline := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline {
			http.Error(w, "unavailable", 503)
			return
		}
		switch r.URL.Path {
		case "/api/health":
			w.Write([]byte(`{"model":"demo","long_work":false}`))
		case "/api/projects":
			w.Write([]byte(`[{"project_id":"test","title":"采购"}]`))
		case "/api/projects/test/threads/main":
			w.Write([]byte(`{"thread_id":"main"}`))
		case "/api/projects/test/file":
			w.Write([]byte(`{"content":"目标"}`))
		default:
			w.Write([]byte("[]"))
		}
	}))
	defer server.Close()
	m := New(server.URL).(*model)
	m.Update(m.refresh()())
	if m.ready || m.problem == "" {
		t.Fatal("missing connection error")
	}
	offline = false
	stale := m.refresh()()
	m.Update(m.refresh()())
	if !m.ready || m.problem != "" || m.data.longWork || m.loc.project != "test" {
		t.Fatalf("bad recovery: %+v", m.data)
	}
	m.Update(m.goTo(files)())
	m.Update(stale)
	if m.loc.page != files || m.data.goal != "" {
		t.Fatal("stale snapshot replaced active page")
	}
}

func TestAmbiguousRetryRetainsInputKey(t *testing.T) {
	received := make(chan core.Event, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e core.Event
		if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
			t.Error(err)
		}
		received <- e
		http.Error(w, "failed", 500)
	}))
	defer server.Close()
	m := New(server.URL).(*model)
	m.loc.project = "project"
	m.input.SetValue("确认收货")
	cmd := m.event(false)
	if m.event(false) != nil {
		t.Fatal("allowed simultaneous duplicate submit")
	}
	m.Update(cmd())
	first := <-received
	_, again := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m.Update(again())
	second := <-received
	if first.Key == "" || first.Key != second.Key || first.Payload["text"] != "确认收货" || first.Thread != second.Thread {
		t.Fatalf("%+v %+v", first, second)
	}
}

func TestTerminalSafetyAndResponsiveLayout(t *testing.T) {
	m := New("http://localhost").(*model)
	m.ready = true
	m.data.projects = []core.Status{{}}
	m.data.status.Title = "报价\x1b]52;c;dGVzdA==\x07"
	m.data.thread = core.Thread{ID: "main", Messages: []core.Message{{State: "delivered", Text: "\x1b[2J中文\n" + strings.Repeat("一", 100)}}}
	for _, w := range []int{36, 48, 64, 80, 104, 128} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 17})
		frame := m.View().Content
		if strings.Contains(frame, "\x1b]52") || strings.Contains(frame, "\x1b[2J") {
			t.Fatal("unsafe terminal control")
		}
		lines := strings.Split(frame, "\n")
		if len(lines) > 17 {
			t.Fatal("vertical overflow", w, len(lines))
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > w {
				t.Fatalf("overflow at %d: %q", w, line)
			}
		}
	}
}

func TestStructuredChoices(t *testing.T) {
	single := core.Item{ID: "s", Type: "single"}
	v := answerValue{single: "goods", text: "discard previous free text"}
	if c := v.choice(single); c.Text != "" || len(c.Selected) != 1 || c.Selected[0] != "goods" {
		t.Fatal(c)
	}
	v.single = custom
	if c := v.choice(single); len(c.Selected) != 0 || c.Text == "" {
		t.Fatal(c)
	}
	v.multiple = []string{"one", "two"}
	if c := v.choice(core.Item{ID: "m", Type: "multiple"}); len(c.Selected) != 2 || c.Text == "" {
		t.Fatal(c)
	}
}

func TestNoInstanceFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cli/api/health" {
			t.Errorf("unexpected request to %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/api/health", http.StatusFound)
	}))
	defer server.Close()
	m := New(server.URL + "/cli").(*model)
	m.Update(m.refresh()())
	if m.ready || m.problem == "" {
		t.Fatal("expected an error on redirect")
	}
}
