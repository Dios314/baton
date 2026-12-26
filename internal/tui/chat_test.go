package tui

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type chatCapture struct {
	mu     sync.Mutex
	posts  []map[string]any
	paths  []string
	writes int
}

func (c *chatCapture) record(r *http.Request, body []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.paths = append(c.paths, r.Method+" "+r.URL.Path)
	if r.Method == "POST" {
		c.writes++
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		c.posts = append(c.posts, m)
	}
}

// chatTestServer serves the read endpoints used by the Agent Chat view. The
// handler records every request so tests can assert the exact route and body.
func chatTestServer(t *testing.T, capture *chatCapture, chat bool, threads map[string]string, works []core.Work, failFirstChat bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		capture.record(r, body)
		switch {
		case r.URL.Path == "/api/health":
			json.NewEncoder(w).Encode(map[string]any{
				"model": "codex", "long_work": len(works) > 0 || strings.Contains(r.URL.Path, "work"), "chat": chat,
				"agents": []map[string]any{
					{"name": "codex", "available": true, "model": "gpt-5"},
					{"name": "claude", "available": true, "model": "sonnet"},
					{"name": "missing", "available": false},
				},
			})
		case r.URL.Path == "/api/projects":
			json.NewEncoder(w).Encode([]map[string]any{
				{"project_id": "test", "title": "采购", "status": "active", "waiting": 1},
				{"project_id": "other", "title": "其他", "status": "active"},
			})
		case strings.HasPrefix(r.URL.Path, "/api/projects/test/threads/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/projects/test/threads/")
			json.NewEncoder(w).Encode(map[string]any{
				"thread_id": id,
				"events": []map[string]any{{
					"thread_id": id, "type": "user.message", "source": "chat", "state": "completed",
					"occurred_at": time.Date(2026, 12, 26, 17, 0, 0, 0, time.UTC).Format(time.RFC3339),
					"payload":     map[string]any{"text": threads[id]},
				}},
			})
		case r.URL.Path == "/api/projects/test/files":
			w.Write([]byte(`[{"path":"artifacts/report.md","revision":1,"bytes":10}]`))
		case r.URL.Path == "/api/projects/test/file":
			w.Write([]byte(`{"content":"核对运费"}`))
		case r.URL.Path == "/api/projects/test/work":
			json.NewEncoder(w).Encode(works)
		case r.Method == "POST" && r.URL.Path == "/api/projects/test/chat":
			if failFirstChat && capture.writes == 1 {
				http.Error(w, "temporary failure", 500)
				return
			}
			w.Write([]byte(`{"thread_id":"chat","type":"user.message","state":"pending"}`))
		default:
			http.NotFound(w, r)
		}
	}))
}

func loadChat(t *testing.T, m *model) {
	t.Helper()
	if cmd := m.refresh(); cmd == nil {
		t.Fatal("refresh returned nil")
	} else {
		m.Update(cmd())
	}
	if !m.ready {
		t.Fatalf("not ready: %s", m.problem)
	}
}

func pressKey(m *model, msg tea.Msg) tea.Cmd {
	_, cmd := m.Update(msg)
	return cmd
}

// driveForm runs the initialization/update commands of a Huh form without
// starting polling timers. Tests use it to drive the real picker widget.
func driveForm(m *model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if msg == nil {
		return
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			driveForm(m, c)
		}
		return
	}
	if _, ok := msg.(tea.WindowSizeMsg); ok {
		return
	}
	_, next := m.Update(msg)
	driveForm(m, next)
}

func keyRune(r rune) tea.KeyPressMsg    { return tea.KeyPressMsg{Code: r, Text: string(r)} }
func keySpecial(c rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: c} }

func TestChatViewSwitchAgentAndReturn(t *testing.T) {
	capture := &chatCapture{}
	works := []core.Work{
		{WorkSpec: core.WorkSpec{ID: "w-done", Thread: "chat", Goal: "整理报价", Output: "artifacts/report.md", Contains: "TOTAL=8800", MaxSteps: 4}, Version: 4, State: "completed", Evidence: "abc123", Progress: "已完成"},
		{WorkSpec: core.WorkSpec{ID: "w-other", Thread: "main", Goal: "其他线程任务", Output: "artifacts/x.md", Contains: "X", MaxSteps: 2}, Version: 1, State: "failed", Error: "boom"},
	}
	server := chatTestServer(t, capture, true, map[string]string{"main": "主对话历史", "second": "第二线程历史", "chat": "Chat 历史消息"}, works, false)
	defer server.Close()

	m := New(server.URL).(*model)
	loadChat(t, m)
	if m.loc.page != chat || m.loc.thread != "main" {
		t.Fatalf("unexpected initial location: %+v", m.loc)
	}
	m.loc = location{"test", "second", chat}
	loadChat(t, m)

	// c enters the independent Agent Chat page on the fixed #chat thread.
	cmd := pressKey(m, keyRune('c'))
	if m.loc.page != chatView || m.loc.thread != chatThread || m.chatBack.thread != "second" {
		t.Fatalf("c did not enter chat: %+v back=%+v", m.loc, m.chatBack)
	}
	m.Update(cmd())
	frame := ansi.Strip(m.View().Content)
	for _, want := range []string{"# chat", "Agent", "codex", "Chat 历史消息", "整理报价", "回执", "工作已完成", "abc123"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("chat view missing %q:\n%s", want, frame)
		}
	}
	for _, unwanted := range []string{"第二线程历史", "其他线程任务"} {
		if strings.Contains(frame, unwanted) {
			t.Fatalf("chat view leaked %q:\n%s", unwanted, frame)
		}
	}

	// g uses Huh and only remembers the choice per project; it never PUTs agent.
	cmd = pressKey(m, keyRune('g'))
	if m.form == nil || cmd == nil {
		t.Fatal("g did not open the Chat agent picker")
	}
	driveForm(m, cmd)
	picker := ansi.Strip(m.form.View())
	for _, want := range []string{"跟随项目配置", "claude", "codex"} {
		if !strings.Contains(picker, want) {
			t.Fatalf("picker missing %q:\n%s", want, picker)
		}
	}
	if strings.Contains(picker, "missing") {
		t.Fatalf("picker offered unavailable agent:\n%s", picker)
	}
	driveForm(m, pressKey(m, keySpecial(tea.KeyDown)))
	driveForm(m, pressKey(m, keySpecial(tea.KeyDown)))
	driveForm(m, pressKey(m, keySpecial(tea.KeyEnter)))
	if m.form != nil {
		t.Fatalf("picker did not complete:\n%s", m.form.View())
	}
	if got := m.selections["test"].Provider; got != "claude" {
		t.Fatalf("selected agent = %q, want claude", got)
	}
	m.loc.project = "other"
	if got := m.chatAgentLabel(); !strings.Contains(got, "跟随项目") {
		t.Fatalf("selection leaked across projects: %q", got)
	}
	m.loc.project = "test"
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "claude") {
		t.Fatalf("title does not show selected agent:\n%s", got)
	}
	for _, p := range capture.paths {
		if strings.Contains(p, "/agent") {
			t.Fatalf("Chat picker must not PUT agent: %v", capture.paths)
		}
	}

	// Esc returns to the original conversation thread.
	cmd = pressKey(m, keySpecial(tea.KeyEscape))
	if m.loc.page != chat || m.loc.thread != "second" {
		t.Fatalf("Esc returned to %+v, want old chat #second", m.loc)
	}
	m.Update(cmd())
	if !strings.Contains(ansi.Strip(m.View().Content), "第二线程历史") {
		t.Fatal("did not restore original conversation")
	}
}

func TestChatSendRoutingAndIdempotentRetry(t *testing.T) {
	capture := &chatCapture{}
	server := chatTestServer(t, capture, true, map[string]string{"chat": "历史"}, nil, true)
	defer server.Close()

	m := New(server.URL).(*model)
	loadChat(t, m)
	m.Update(pressKey(m, keyRune('c'))())
	if m.loc.page != chatView {
		t.Fatal("not in Chat")
	}

	// Enter starts input; Enter sends through POST /projects/{id}/chat.
	if pressKey(m, keySpecial(tea.KeyEnter)); !m.composing {
		t.Fatal("Enter did not start input in Chat")
	}
	m.input.SetValue("核对报价")
	cmd := pressKey(m, keySpecial(tea.KeyEnter))
	if cmd == nil || m.composing {
		t.Fatal("Enter did not submit Chat message")
	}
	m.Update(cmd())
	if m.retry == nil {
		t.Fatal("failed Chat send should retain retry action")
	}
	if len(capture.posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(capture.posts))
	}
	first := capture.posts[0]
	if first["thread_id"] != "chat" || first["text"] != "核对报价" {
		t.Fatalf("unexpected chat body: %#v", first)
	}
	if _, ok := first["agent"]; ok {
		t.Fatalf("default chat must omit agent: %#v", first)
	}
	key, _ := first["key"].(string)
	if key == "" {
		t.Fatalf("missing client key: %#v", first)
	}
	// Retry reuses the exact key and route; nothing goes to /events.
	cmd = pressKey(m, keyRune('r'))
	if cmd == nil {
		t.Fatal("r did not resend")
	}
	m.Update(cmd())
	if len(capture.posts) != 2 || capture.posts[1]["key"] != key {
		t.Fatalf("retry did not reuse key: %#v", capture.posts)
	}
	if m.retry != nil {
		t.Fatal("retry should clear after success")
	}
	loadChat(t, m)
	for _, p := range capture.paths {
		if strings.Contains(p, "/events") {
			t.Fatalf("Chat sent to ordinary /events: %v", capture.paths)
		}
	}

	// A selected agent is sent only in the request body.
	m.selections["test"] = core.Execution{Provider: "claude"}
	if pressKey(m, keyRune('i')); !m.composing {
		t.Fatal("i did not start input")
	}
	m.input.SetValue("第二条")
	cmd = pressKey(m, keySpecial(tea.KeyEnter))
	if cmd == nil {
		t.Fatal("missing send")
	}
	m.Update(cmd())
	last := capture.posts[len(capture.posts)-1]
	if last["agent"] != "claude" || last["text"] != "第二条" || last["thread_id"] != "chat" {
		t.Fatalf("selected agent not routed: %#v", last)
	}
	for _, p := range capture.paths {
		if strings.Contains(p, "/agent") {
			t.Fatalf("Chat send must not PUT agent: %v", capture.paths)
		}
	}
}

func TestChatUnsupportedDoesNotFallBackToEvents(t *testing.T) {
	capture := &chatCapture{}
	server := chatTestServer(t, capture, false, map[string]string{"chat": ""}, nil, false)
	defer server.Close()
	m := New(server.URL).(*model)
	loadChat(t, m)
	m.Update(pressKey(m, keyRune('c'))())
	if m.loc.page != chatView {
		t.Fatal("c should still open the Chat view to show the explanation")
	}
	frame := ansi.Strip(m.View().Content)
	for _, want := range []string{"未启用", "chat: true", "/events"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("unsupported view missing %q:\n%s", want, frame)
		}
	}
	pressKey(m, keyRune('i'))
	if m.composing {
		t.Fatal("unsupported Chat must not start input")
	}
	if m.notice == "" || !strings.Contains(m.notice, "未启用") {
		t.Fatalf("missing unsupported notice: %q", m.notice)
	}
	m.input.SetValue("不应发送")
	if m.chatSend() != nil {
		t.Fatal("unsupported chatSend returned a command")
	}
	for _, p := range capture.paths {
		if strings.Contains(p, "/events") || strings.HasSuffix(p, "/chat") && strings.HasPrefix(p, "POST") {
			t.Fatalf("unsupported Chat fired a write: %v", capture.paths)
		}
	}
}

func TestChatTaskStatusAndResponsiveLayout(t *testing.T) {
	capture := &chatCapture{}
	works := []core.Work{
		{WorkSpec: core.WorkSpec{ID: "w-done", Thread: "chat", Goal: "整理报价", Output: "artifacts/report.md", Contains: "TOTAL=8800", MaxSteps: 4}, Version: 4, State: "completed", Progress: "完成", Evidence: "sha256-abc"},
		{WorkSpec: core.WorkSpec{ID: "w-fail", Thread: "chat", Goal: "失败任务", Output: "artifacts/fail.md", Contains: "DONE", MaxSteps: 3}, Version: 2, State: "failed", Error: "检查未通过"},
		{WorkSpec: core.WorkSpec{ID: "w-main", Thread: "main", Goal: "主线程任务", Output: "artifacts/main.md", Contains: "X", MaxSteps: 2}, Version: 1, State: "running"},
	}
	server := chatTestServer(t, capture, true, map[string]string{"chat": "历史消息 " + strings.Repeat("长内容\x1b[2J", 12)}, works, false)
	defer server.Close()
	m := New(server.URL).(*model)
	loadChat(t, m)
	m.Update(pressKey(m, keyRune('c'))())

	m.Update(tea.WindowSizeMsg{Width: 128, Height: 30})
	frame := ansi.Strip(m.View().Content)
	for _, want := range []string{"整理报价", "artifacts/report.md", "回执", "工作已完成", "sha256-abc", "失败任务", "检查未通过", "失败"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("Chat task view missing %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "主线程任务") {
		t.Fatal("work from another thread leaked into Chat")
	}
	for _, w := range []int{36, 48, 56, 64, 80, 104, 128} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 17})
		frame := m.View().Content
		if strings.Contains(frame, "\x1b]52") || strings.Contains(frame, "\x1b[2J") {
			t.Fatal("unsafe terminal control", w)
		}
		lines := strings.Split(frame, "\n")
		if len(lines) > 17 {
			t.Fatalf("vertical overflow at %d: %d lines", w, len(lines))
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > w {
				t.Fatalf("overflow at %d: %q", w, line)
			}
		}
	}
}

func TestChatAnswerReturnsToChat(t *testing.T) {
	m := New("http://localhost").(*model)
	m.loc = location{"test", "chat", chatView}
	if got := m.answerNext("chat"); got.page != chatView || got.thread != "chat" || got.project != "test" {
		t.Fatalf("answer from Chat returned to %+v", got)
	}
	m.loc = location{"test", "main", chat}
	if got := m.answerNext("quote"); got.page != chat || got.thread != "quote" {
		t.Fatalf("ordinary answer routing changed: %+v", got)
	}
}

func TestFieldAlignmentAcrossDetails(t *testing.T) {
	check := func(t *testing.T, text, label, value string) {
		t.Helper()
		prefix := fieldRow(label, "")
		line := prefix + value
		if !strings.Contains(text, line) {
			t.Fatalf("missing field line %q in:\n%s", line, text)
		}
		want := 10
		if w := ansi.StringWidth(label); w > labelWidth {
			want = w + labelGap
		}
		if w := ansi.StringWidth(prefix); w != want {
			t.Fatalf("%q prefix width = %d, want %d", label, w, want)
		}
	}
	for _, label := range []string{"失败", "待处理", "验收条件", "一个超过八格的标签"} {
		line := fieldRow(label, "V")
		prefix := fieldRow(label, "")
		want := 10
		if w := ansi.StringWidth(label); w > labelWidth {
			want = w + labelGap
		}
		if got := ansi.StringWidth(prefix); got != want {
			t.Fatalf("fieldRow(%q) prefix width = %d, want %d", label, got, want)
		}
		if !strings.HasPrefix(line, prefix+"V") {
			t.Fatalf("fieldRow value not after gap: %q", line)
		}
	}

	at := time.Date(2026, 12, 27, 9, 30, 0, 0, time.Local)
	m := New("http://localhost").(*model)
	m.data.status = core.Status{Control: core.Control{Project: core.Project{Title: "采购", Revision: 44}}, Pending: 11, Waiting: 22, Failed: 33, Next: &at}
	summary := ansi.Strip(m.summary(24))
	check(t, summary, "待处理", "11")
	check(t, summary, "待回答", "22")
	check(t, summary, "失败", "33")
	check(t, summary, "版本", "44")
	check(t, summary, "时间", stamp(at))

	w := core.Work{WorkSpec: core.WorkSpec{Goal: "目标", Output: "artifacts/report.md", Contains: "TOTAL", MaxSteps: 4}, Version: 2, State: "failed", Progress: "进行中", Evidence: "sha", Error: "boom"}
	detail := ansi.Strip(workDetail(w, 0))
	for label, value := range map[string]string{"状态": "失败", "步骤": "2 / 4", "进度": "进行中", "交付": "artifacts/report.md", "验收条件": "包含 TOTAL", "证据": "sha", "错误": "boom"} {
		check(t, detail, label, value)
	}
	done := ansi.Strip(workDetail(core.Work{WorkSpec: core.WorkSpec{Output: "artifacts/x.md"}, State: "completed"}, 0))
	check(t, done, "回执", "工作已完成，交付文件通过验收")

	timer := core.Timer{Schedule: core.Schedule{Instruction: "提醒", Due: at}, State: "armed"}
	check(t, ansi.Strip(timerDetail(timer, 0)), "状态", "待触发")
	check(t, ansi.Strip(timerDetail(timer, 0)), "时间", at.Local().Format(time.DateTime))

	q := core.Question{
		ID: "q1", Thread: "chat", State: "answered", Asked: at,
		Request: core.Ask{Context: "上下文", Items: []core.Item{{ID: "item", Type: "single", Title: "数量", Options: []core.Option{{ID: "a", Label: "全部"}}}}, Attachments: []string{"artifacts/a.md"}},
		Reply:   &core.Receipt{Answer: core.Answer{Choices: []core.Choice{{ID: "item", Selected: []string{"a"}}}}},
		Reason:  "按规则",
	}
	qtext := ansi.Strip(questionText(q, 0))
	check(t, qtext, "附件", "artifacts/a.md")
	check(t, qtext, "答复", "全部")
	check(t, qtext, "原因", "按规则")
}

func TestDetailReflowsOnResize(t *testing.T) {
	m := New("http://localhost").(*model)
	id := strings.Repeat("会话-abc", 7)
	run := core.Run{Agent: "codex", Model: "codex", Session: id, ID: "run-1", EventID: "e-1"}
	m.show("运行记录", func(w int) string { return runDetail(run, w) })
	for _, width := range []int{112, 36, 52, 112} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 21})
		content := ansi.Strip(m.scroll.View())
		_, rest, ok := strings.Cut(content, fieldRow("会话", ""))
		if !ok {
			t.Fatal("session missing", content)
		}
		var got strings.Builder
		for i, line := range strings.Split(rest, "\n") {
			if strings.HasPrefix(line, "运行") {
				break
			}
			if i > 0 {
				var indented bool
				line, indented = strings.CutPrefix(line, "          ")
				if !indented {
					t.Fatalf("lost indentation in %q", line)
				}
			}
			got.WriteString(strings.TrimSpace(line))
		}
		if got.String() != id {
			t.Fatalf("width %d: %q vs %q\n%s", width, got.String(), id, content)
		}
	}
}
