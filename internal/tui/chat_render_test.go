package tui

import (
	"os"
	"strings"
	"testing"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestMain(m *testing.M) {
	if DiagramWorker(os.Args[1:]) {
		return
	}
	os.Exit(m.Run())
}

func TestChatPreviewLifecycle(t *testing.T) {
	const src = "## 流程\n\n```mermaid title=\"示意图\"\nflowchart LR\n派工 --> 执行 --> 检查点 --> 验收\n```\n\n**等待验收**"
	const input = "**本轮目标**"
	const receipt = "**脚本原样**"
	thread := receiptThread(core.Message{Agent: "codebuddy", Text: src}, core.Message{Agent: "bash", Text: receipt}, core.Message{ID: "work-01", Text: "**回执原样**"})
	thread.Events = []core.Entry{{Event: core.Event{Type: "user.message", Payload: map[string]any{"text": input}}, State: "consumed"}}
	m := New("http://localhost").(*model)
	m.loc = location{"test", "chat", chatView}
	m.ready = true
	m.data = snapshot{thread: thread, chat: true, projects: []core.Status{{}}}
	m.Update(tea.WindowSizeMsg{Width: 116, Height: 38})
	frame := func() string { return ansi.Strip(m.View().Content) }
	preview := frame()
	for _, s := range []string{"┌", "派工", "►", "检查点", "验收", "等待验收", "本轮目标", receipt, "**回执原样**", "m 原文"} {
		if !strings.Contains(preview, s) {
			t.Fatalf("preview lacks %q\n%s", s, preview)
		}
	}
	for _, s := range []string{"## 流程", "flowchart LR", "```", "**等待验收**", input} {
		if strings.Contains(preview, s) {
			t.Fatalf("unexpected %q in preview\n%s", s, preview)
		}
	}
	if len(m.chatCache) != 2 {
		t.Fatalf("want two cached messages, got %d", len(m.chatCache))
	}
	key := chatRenderKey{input, m.scroll.Width() - 2, false}
	m.chatCache[key] = "cached row"
	m.layout(false)
	if !strings.Contains(frame(), "cached row") {
		t.Fatal("layout recalculated an unchanged message")
	}
	pressKey(m, keyRune('m'))
	raw := frame()
	for _, s := range []string{input, "## 流程", "```mermaid", "flowchart LR", "**等待验收**", "m 预览"} {
		if !strings.Contains(raw, s) {
			t.Fatalf("source lacks %q\n%s", s, raw)
		}
	}
	if m.data.thread.Messages[0].Text != src || m.data.thread.Events[0].Payload["text"] != input {
		t.Fatal("display modified history")
	}
	pressKey(m, keyRune('m'))
	m.Update(tea.WindowSizeMsg{Width: 36, Height: 38})
	narrow := frame()
	if !strings.Contains(narrow, "flowchart LR") || strings.Contains(narrow, "cached row") {
		t.Fatalf("missing source fallback after resize\n%s", narrow)
	}
	for _, l := range strings.Split(narrow, "\n") {
		if ansi.StringWidth(l) > 36 {
			t.Fatalf("narrow frame overflow: %q", l)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 116, Height: 38})
	if got := frame(); got != preview {
		t.Fatalf("round trip changed preview:\n%s", got)
	}
	pressKey(m, keyRune('i'))
	pressKey(m, keyRune('m'))
	if m.input.Value() != "m" || m.rawChat {
		t.Fatalf("lost input or toggled while composing")
	}
}

func TestChatPreviewKeepsFieldColumnsAndCode(t *testing.T) {
	m := New("http://localhost").(*model)
	m.data.chat = true
	m.data.thread = receiptThread(core.Message{Agent: "claude", Text: "## 任务\n\n- 任务 ID：abc\n- 状态：ready\n\n```txt\n- 任务 ID：示例\n- 状态：示例\n```"})
	body := ansi.Strip(m.chatContent(76))
	for _, s := range []string{fieldRow("任务 ID", "abc"), fieldRow("状态", "ready"), "- 任务 ID：示例", "- 状态：示例"} {
		if !strings.Contains(body, s) {
			t.Fatalf("missing %q\n%s", s, body)
		}
	}
}
