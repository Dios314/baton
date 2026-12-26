package tui

import (
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
	"github.com/charmbracelet/x/ansi"
)

func receiptThread(messages ...core.Message) core.Thread {
	at := time.Date(2026, 12, 26, 18, 10, 50, 0, time.UTC)
	for i := range messages {
		messages[i].At = at.Add(time.Duration(i) * time.Second)
		messages[i].State = "delivered"
		if messages[i].Kind == "" {
			messages[i].Kind = "message"
		}
	}
	return core.Thread{ID: "chat", Messages: messages}
}

func TestBashScriptReceiptHeaderAndRawOutput(t *testing.T) {
	raw := "- 任务 ID：abc\n- 状态：ready"
	got := ansi.Strip(conversation(receiptThread(core.Message{ID: "msg-1", Agent: "bash", Text: raw}), 80, false))
	if !strings.Contains(got, "Bash · 脚本回执") {
		t.Fatalf("missing Bash receipt heading:\n%s", got)
	}
	if strings.Contains(got, "Agent · bash") {
		t.Fatalf("bash script shown as Agent:\n%s", got)
	}
	if !strings.Contains(got, "  "+raw) && !strings.Contains(got, "- 任务 ID：abc\n  - 状态：ready") {
		t.Fatalf("script output was reformatted:\n%s", got)
	}
	if strings.Contains(got, fieldBlock("任务 ID", "abc", 78)) {
		t.Fatalf("script output must not use fieldBlock:\n%s", got)
	}
}

func TestAgentReplyKeyValueListUsesFieldBlock(t *testing.T) {
	raw := "已完成整理，结果如下：\n- 任务 ID：abc\n- 交付路径：artifacts/a.go\n- 状态：ready\n请查收。"
	got := ansi.Strip(conversation(receiptThread(core.Message{ID: "msg-1", Agent: "codex", Text: raw}), 80, false))
	width := 78
	want := strings.Join([]string{
		fieldBlock("任务 ID", "abc", width),
		fieldBlock("交付路径", "artifacts/a.go", width),
		fieldBlock("状态", "ready", width),
	}, "\n")
	want = "  " + strings.ReplaceAll(want, "\n", "\n  ")
	if !strings.Contains(got, want) {
		t.Fatalf("key-value list not rendered with fieldBlock:\nwant:\n%s\ngot:\n%s", want, got)
	}
	for _, stale := range []string{"- 任务 ID", "- 交付路径", "- 状态"} {
		if strings.Contains(got, stale) {
			t.Fatalf("bullet %q was not replaced:\n%s", stale, got)
		}
	}
	if !strings.Contains(got, "已完成整理，结果如下：") || !strings.Contains(got, "请查收。") {
		t.Fatalf("surrounding text changed:\n%s", got)
	}
	lines := strings.Split(got, "\n")
	values := []string{"abc", "artifacts/a.go", "ready"}
	seen := 0
	for _, line := range lines {
		for _, v := range values {
			if strings.HasSuffix(line, "  "+v) {
				prefix := strings.TrimSuffix(strings.TrimPrefix(line, "  "), v)
				if got, want := ansi.StringWidth(prefix), 10; got != want {
					t.Fatalf("value column width = %d, want %d: %q", got, want, line)
				}
				seen++
			}
		}
	}
	if seen != len(values) {
		t.Fatalf("aligned value lines = %d, want %d:\n%s", seen, len(values), got)
	}
}

func TestAgentReplyEnglishListAndWrappedValue(t *testing.T) {
	raw := "- Task ID: abc\n- Output: artifacts/report-with-a-very-long-name.md\n- Status: ready"
	got := ansi.Strip(conversation(receiptThread(core.Message{ID: "msg-1", Agent: "claude", Text: raw}), 44, false))
	width := 42
	block := fieldBlock("Task ID", "abc", width) + "\n" +
		fieldBlock("Output", "artifacts/report-with-a-very-long-name.md", width) + "\n" +
		fieldBlock("Status", "ready", width)
	want := "  " + strings.ReplaceAll(block, "\n", "\n  ")
	if !strings.Contains(got, want) {
		t.Fatalf("English list not rendered with fieldBlock:\nwant:\n%s\ngot:\n%s", want, got)
	}
	wrapped := ansi.Strip(fieldBlock("Output", "artifacts/report-with-a-very-long-name.md", width))
	parts := strings.Split(wrapped, "\n")
	if len(parts) < 2 {
		t.Fatalf("expected wrapped value, got %q", wrapped)
	}
	for _, p := range parts[1:] {
		if !strings.HasPrefix(p, strings.Repeat(" ", 10)) {
			t.Fatalf("continuation not aligned to value column: %q", p)
		}
	}
	if !strings.Contains(got, "\n  "+strings.Join(parts, "\n  ")) {
		t.Fatalf("wrapped value not shown in reply:\n%s", got)
	}
}

func TestAgentReplyLeavesNonKeyValueContentAlone(t *testing.T) {
	list := "- 任务 ID：abc\n- 状态：ready"
	// User messages are delivered through events, not outbox messages.
	user := core.Thread{
		ID: "chat",
		Events: []core.Entry{{
			Event: core.Event{
				ID: "ev-1", Type: "user.message",
				At:      time.Date(2026, 12, 26, 18, 10, 50, 0, time.UTC),
				Payload: map[string]any{"text": list},
			},
			State: "completed",
		}},
	}
	got := ansi.Strip(conversation(user, 80, false))
	if strings.Contains(got, fieldBlock("任务 ID", "abc", 78)) || !strings.Contains(got, "- 任务 ID：abc") || !strings.Contains(got, "- 状态：ready") {
		t.Fatalf("user message was reformatted:\n%s", got)
	}
	replies := []struct {
		name string
		text string
	}{
		{"ordinary list", "- 苹果\n- 香蕉\n- 橘子"},
		{"single item", "提示：\n- 任务 ID：abc"},
		{"blank separated", "- 任务 ID：abc\n\n- 状态：ready"},
		{"broken by plain item", "- 任务 ID：abc\n- 请核对\n- 状态：ready"},
		{"fenced code", "```\n- 任务 ID：abc\n- 状态：ready\n```"},
		{"tilde fence", "~~~text\n- 任务 ID：abc\n- 状态：ready\n~~~"},
		{"indented raw", "    - 任务 ID：abc\n    - 状态：ready"},
		{"url list", "- http://example.com\n- https://example.org"},
		{"raw data", "{\n  \"id\": \"abc\",\n  \"status\": \"ready\"\n}"},
	}
	for _, c := range replies {
		got := ansi.Strip(conversation(receiptThread(core.Message{ID: "msg-1", Agent: "codex", Text: c.text}), 80, false))
		if strings.Contains(got, "任务 ID  ") || strings.Contains(got, "状态  ") || strings.Contains(got, "状态   ") {
			t.Fatalf("%s was reformatted:\n%s", c.name, got)
		}
		body := "  " + strings.ReplaceAll(c.text, "\n", "\n  ")
		if !strings.Contains(got, body) {
			t.Fatalf("%s body changed:\nwant:\n%s\ngot:\n%s", c.name, body, got)
		}
	}
}

func TestAgentReplyMixedRunKeepsOrder(t *testing.T) {
	raw := "说明\n- 状态：ready\n- 意图：确认\n完毕"
	got := ansi.Strip(conversation(receiptThread(core.Message{ID: "msg-1", Agent: "codex", Text: raw}), 80, false))
	want := "说明\n  " + strings.Join([]string{fieldBlock("状态", "ready", 78), fieldBlock("意图", "确认", 78)}, "\n  ") + "\n  完毕"
	if !strings.Contains(got, want) {
		t.Fatalf("mixed run not rendered in order:\nwant:\n%s\ngot:\n%s", want, got)
	}
}
