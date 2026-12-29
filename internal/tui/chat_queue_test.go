package tui

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type queueTransport struct {
	chatCapture
	thread core.Thread
	fail   bool
}

func (s *queueTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body, code := "{}", http.StatusOK
	switch r.Method + " " + r.URL.Path {
	case "GET /api/health":
		body = `{"chat":true,"images":true,"long_work":false}`
	case "GET /api/projects":
		body = `[{"project_id":"p","status":"active"}]`
	case "GET /api/projects/p/threads/topic":
		b, _ := json.Marshal(s.thread)
		body = string(b)
	case "GET /api/projects/p/file":
	case "GET /api/projects/p/files":
		body = "[]"
	case "POST /api/projects/p/images":
		b, _ := io.ReadAll(r.Body)
		img, _ := json.Marshal(core.Image{ID: imageHash(b)})
		body = string(img)
	case "POST /api/projects/p/chat", "POST /api/projects/p/chat/queue":
		b, _ := io.ReadAll(r.Body)
		s.record(r, b)
		if s.fail {
			body, code = `{"error":"already claimed"}`, http.StatusConflict
		}
	default:
		code = http.StatusNotFound
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func queuedEntry(id, text string) core.Entry {
	return core.Entry{Event: core.Event{ID: id, ProjectID: "p", Thread: "topic", Source: "chat", Type: "user.message", Payload: map[string]any{"text": text}}, State: "pending"}
}

func queueTerminal(t *testing.T, run string, entries ...core.Entry) (*terminal, *queueTransport) {
	t.Helper()
	s := &queueTransport{thread: core.Thread{ID: "topic", ActiveChatRunID: run, ChatQueue: entries}}
	m := New("http://test.invalid").(*model)
	m.loc = location{"p", "topic", chatView}
	m.api.http.Transport = s
	loadChat(t, m)
	ui := Terminal(m).(*terminal)
	ui.Update(tea.WindowSizeMsg{Width: 84, Height: 20})
	return ui, s
}

func clickChatAction(t *testing.T, ui *terminal, label string) tea.Cmd {
	t.Helper()
	row := strings.Split(ansi.Strip(ui.View().Content), "\n")[ui.height-1]
	i := strings.Index(row, label)
	if i < 0 {
		t.Fatalf("missing %q in %q", label, row)
	}
	_, cmd := ui.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: ansi.StringWidth(row[:i]), Y: ui.height - 1})
	return cmd
}

func TestChatQueueCompose(t *testing.T) {
	ui, s := queueTerminal(t, "run-A", queuedEntry("later", "仍在排队"))
	ui.Update(actionKey("enter"))
	ui.input.SetValue("我的补充")
	ui.Update(actionKey("tab"))
	ui.Update(actionKey("right"))
	if view := ansi.Strip(ui.View().Content); !strings.Contains(view, "›插话") || !strings.Contains(view, "之后发送") {
		t.Fatal(view)
	}
	_, cmd := ui.Update(actionKey("enter"))
	ui.Update(cmd())
	if len(s.posts) != 1 || s.paths[0] != "POST /api/projects/p/chat" || s.posts[0]["steer_run_id"] != "run-A" || s.posts[0]["thread_id"] != "topic" || s.posts[0]["text"] != "我的补充" {
		t.Fatal(s.paths, s.posts)
	}
	loadChat(t, ui.model)
	ui.Update(actionKey("enter"))
	ui.input.SetValue("之后处理")
	ui.Update(clickChatAction(t, ui, "之后发送")())
	if len(s.posts) != 2 || s.posts[1]["text"] != "之后处理" {
		t.Fatal(s.posts)
	}
	if _, ok := s.posts[1]["steer_run_id"]; ok {
		t.Fatal(s.posts)
	}
	loadChat(t, ui.model)
	ui.Update(actionKey("enter"))
	ui.images.files = []pendingImage{{Name: "截图.png", Data: realPNG(t)}}
	s.fail = true
	ui.Update(clickChatAction(t, ui, "插话")())
	if ui.retry == nil || len(s.posts) != 3 || s.posts[2]["images"] == nil {
		t.Fatal(s.posts)
	}
	s.fail = false
	ui.Update(clickChatAction(t, ui, "重试")())
	if len(s.posts) != 4 || s.posts[3]["key"] != s.posts[2]["key"] || s.posts[3]["steer_run_id"] != "run-A" {
		t.Fatal(s.posts)
	}
}

func TestChatQueueDisplay(t *testing.T) {
	first, second := queuedEntry("a", "第一条 QA\n\x1b[2J"+strings.Repeat("长文本", 50)), queuedEntry("b", "")
	first.SteerRun = "run-A"
	second.SteerRun = "old"
	second.Images = []core.Image{{Name: "截图.png"}}
	other := queuedEntry("c", "跨线程")
	other.Thread = "another"
	ui, s := queueTerminal(t, "run-A", first, second, first, other)
	s.thread.Events = []core.Entry{first}
	loadChat(t, ui.model)
	for _, w := range []int{36, 72, 120} {
		ui.Update(tea.WindowSizeMsg{Width: w, Height: 17})
		view := ui.View().Content
		assertDashboardBounds(t, view, w, 17)
		if strings.Contains(view, "\x1b[2J") {
			t.Fatal(view)
		}
		frame := ansi.Strip(view)
		if strings.Count(frame, "第一条 QA") != 1 || strings.Contains(frame, "跨线程") || !strings.Contains(frame, "排队消息 · 2") || !strings.Contains(frame, fieldRow("等待插话", "第一条 QA")) || !strings.Contains(frame, fieldRow("排队中", "[图片 ×1]")) || strings.Index(frame, "第一条") > strings.Index(frame, "[图片") {
			t.Fatal(frame)
		}
	}
	s.thread.ActiveChatRunID = ""
	loadChat(t, ui.model)
	view := ansi.Strip(ui.View().Content)
	if strings.Contains(view, "等待插话") || strings.Contains(view, "立即发送") || !strings.Contains(view, "撤回") {
		t.Fatal(view)
	}
	s.thread.Events = []core.Entry{first, second}
	s.thread.Events[0].State, s.thread.Events[0].LastRun = "consumed", "run-A"
	s.thread.Events[1].State, s.thread.Events[1].LastRun = "consumed", "run-B"
	loadChat(t, ui.model)
	view = ansi.Strip(ui.chatContent(100))
	if strings.Count(view, "已插话") != 1 || strings.Contains(view, "排队中") || strings.Contains(ansi.Strip(ui.View().Content), "撤回") {
		t.Fatal(view)
	}
	ui.Update(actionKey("enter"))
	bar, _ := ui.bar(actionsRegion)
	if strings.Contains(bar, "插话") || strings.Contains(bar, "之后发送") || !strings.Contains(bar, "发送") {
		t.Fatal(bar)
	}
}

func TestChatQueueActions(t *testing.T) {
	ui, s := queueTerminal(t, "run-A", queuedEntry("a", "第一条"), queuedEntry("b", "第二条"))
	driveForm(ui.model, clickChatAction(t, ui, "立即发送"))
	for _, k := range []string{"down", "enter"} {
		_, cmd := ui.Update(actionKey(k))
		driveForm(ui.model, cmd)
	}
	view := ansi.Strip(ui.View().Content)
	if len(s.posts) != 0 || !strings.Contains(view, "停止当前回复") || !strings.Contains(view, "第二条") {
		t.Fatal(view, s.posts)
	}
	driveForm(ui.model, clickChatAction(t, ui, "确认"))
	if len(s.posts) != 1 || s.paths[0] != "POST /api/projects/p/chat/queue" || s.posts[0]["thread_id"] != "topic" || s.posts[0]["event_id"] != "b" || s.posts[0]["action"] != "now" || s.posts[0]["run_id"] != "run-A" {
		t.Fatal(s.paths, s.posts)
	}
	s.thread.ActiveChatRunID = ""
	s.thread.ChatQueue = s.thread.ChatQueue[:1]
	loadChat(t, ui.model)
	driveForm(ui.model, clickChatAction(t, ui, "撤回"))
	driveForm(ui.model, clickChatAction(t, ui, "确认"))
	if len(s.posts) != 2 || s.posts[1]["event_id"] != "a" || s.posts[1]["action"] != "cancel" || s.posts[1]["run_id"] != nil {
		t.Fatal(s.posts)
	}
}

func TestChatQueueStaleConfirmation(t *testing.T) {
	ui, s := queueTerminal(t, "run-A", queuedEntry("a", "first"))
	driveForm(ui.model, clickChatAction(t, ui, "立即发送"))
	ui.Update(actionKey("esc"))
	if len(s.posts) != 0 || ui.form != nil {
		t.Fatal(s.posts)
	}
	driveForm(ui.model, clickChatAction(t, ui, "立即发送"))
	s.thread.ActiveChatRunID = "run-B"
	loadChat(t, ui.model)
	driveForm(ui.model, clickChatAction(t, ui, "确认"))
	if len(s.posts) != 0 || !strings.Contains(ui.notice, "重新选择") {
		t.Fatal(s.posts, ui.notice)
	}
	driveForm(ui.model, clickChatAction(t, ui, "撤回"))
	s.fail = true
	s.thread.ChatQueue[0].State = "claimed"
	driveForm(ui.model, clickChatAction(t, ui, "确认"))
	if len(s.posts) != 1 || ui.retry != nil || !strings.Contains(ui.notice, "already claimed") || len(ui.chatQueue()) != 0 {
		t.Fatal(ui.notice, s.posts)
	}
}

func TestChatQueueCursorRefresh(t *testing.T) {
	ui, s := queueTerminal(t, "")
	ui.Update(actionKey("enter"))
	ui.input.SetValue("保留这条草稿")
	ui.Update(actionKey("tab"))
	ui.Update(actionKey("right"))
	// A reply starts while "选择图片" is focused. Enter must not send the draft.
	s.thread.ActiveChatRunID = "run-A"
	ui.Update(ui.refresh()())
	if ui.actions()[ui.index].label != "选择图片" {
		t.Fatal(ui.actions(), ui.index)
	}
	ui.Update(actionKey("left"))
	s.thread.ActiveChatRunID = ""
	ui.Update(ui.refresh()())
	if ui.focus != bodyRegion || ui.input.Value() != "保留这条草稿" || !ui.composing || len(s.posts) != 0 {
		t.Fatal(ui.focus, ui.input.Value(), s.posts)
	}
}
