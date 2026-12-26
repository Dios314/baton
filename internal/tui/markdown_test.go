package tui

import (
	"strings"
	"testing"

	xansi "github.com/charmbracelet/x/ansi"
)

func TestRenderMarkdownFormatsCoreElements(t *testing.T) {
	src := strings.Join([]string{
		"# 标题",
		"",
		"正文 **粗体** 和 `行内`。",
		"",
		"> 引用",
		"",
		"- 苹果",
		"- 香蕉",
		"",
		"| 名称 | 数量 |",
		"| --- | ---: |",
		"| 苹果 | 3 |",
		"",
		"见 [文档](https://example.com/doc)。",
		"",
		"```go",
		"func main() { println(\"hi\") }",
		"```",
	}, "\n")
	got := renderMarkdown(src, 60, false, nil)
	plain := xansi.Strip(got)
	for _, want := range []string{"标题", "正文", "粗体", "行内", "引用", "苹果", "香蕉", "名称", "数量", "文档", "example.com/doc", "func main", "println"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q in:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "# 标题") || strings.Contains(plain, "## ") {
		t.Fatalf("heading kept markdown hashes:\n%s", plain)
	}
	if strings.Contains(plain, "**粗体**") || !strings.Contains(got, "\x1b[") {
		t.Fatalf("expected ANSI styled markdown:\n%q", got)
	}
	if strings.Contains(got, "\x1b]") {
		t.Fatalf("unexpected OSC sequence in:\n%q", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if w := xansi.StringWidth(line); w > 60 {
			t.Fatalf("line width %d > 60: %q", w, line)
		}
		if line != strings.TrimRight(line, " \t") {
			t.Fatalf("trailing spaces on %q", line)
		}
	}
}

func TestRenderMarkdownPreservesPlainTextAndWrapsChinese(t *testing.T) {
	got := renderMarkdown("第一行\n第二行\n\n第三段内容", 40, false, nil)
	plain := xansi.Strip(got)
	if !strings.Contains(plain, "第一行\n第二行") {
		t.Fatalf("line break not preserved:\n%q", plain)
	}
	if strings.Count(plain, "\n") < 2 || !strings.Contains(plain, "第三段内容") {
		t.Fatalf("paragraph break missing:\n%q", plain)
	}
	if strings.Contains(plain, "#") || strings.Contains(plain, "**") {
		t.Fatalf("plain text changed:\n%q", plain)
	}

	long := strings.Repeat("中文换行测试", 8)
	wrapped := renderMarkdown(long, 12, false, nil)
	var joined strings.Builder
	for _, line := range strings.Split(wrapped, "\n") {
		if w := xansi.StringWidth(line); w > 12 {
			t.Fatalf("Chinese line width %d > 12: %q", w, line)
		}
		joined.WriteString(strings.TrimSpace(xansi.Strip(line)))
	}
	if joined.String() != long {
		t.Fatalf("Chinese text lost during wrapping: %q", joined.String())
	}
}

func TestRenderMarkdownMermaidFences(t *testing.T) {
	type call struct {
		body  string
		width int
	}
	var calls []call
	diagram := func(body string, width int) string {
		calls = append(calls, call{body, width})
		return "[DIAGRAM:" + body + "]"
	}
	src := strings.Join([]string{
		"前文",
		"```mermaid title=流程",
		"graph TD",
		"  A-->B",
		"```",
		"中间",
		"~~~ Mermaid",
		"sequencediagram",
		"A->>B: hi",
		"~~~",
		"```go",
		"```mermaid",
		"not a diagram",
		"```",
		"后文",
	}, "\n")
	got := renderMarkdown(src, 50, false, diagram)
	if len(calls) != 2 {
		t.Fatalf("diagram calls = %d, want 2: %+v\n%s", len(calls), calls, xansi.Strip(got))
	}
	if calls[0].body != "graph TD\n  A-->B" || calls[0].width != 50 {
		t.Fatalf("first diagram = %+v", calls[0])
	}
	if calls[1].body != "sequencediagram\nA->>B: hi" || calls[1].width != 50 {
		t.Fatalf("second diagram = %+v", calls[1])
	}
	plain := xansi.Strip(got)
	for _, want := range []string{"前文", "[DIAGRAM:graph TD\n  A-->B]", "中间", "[DIAGRAM:sequencediagram\nA->>B: hi]", "```mermaid", "后文"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q in:\n%s", want, plain)
		}
	}
	// The non-mermaid fence must stay a code fence and not invoke diagram.
	if strings.Contains(plain, "[DIAGRAM:not a diagram]") {
		t.Fatal("inner mermaid line inside go fence was rendered as diagram")
	}
}

func TestRenderMarkdownMermaidNestedAndUnclosedProtected(t *testing.T) {
	called := 0
	diagram := func(body string, width int) string {
		called++
		return "D"
	}
	cases := []string{
		"````markdown\n```mermaid\ngraph TD\n```\n````",
		"```mermaid\ngraph TD",
		"~~~~text\n```mermaid\ngraph TD\n```\n~~~~",
		"- 项目\n  ```mermaid\n  graph TD\n  ```",
		"> ```mermaid\n> graph TD\n> ```",
	}
	for _, src := range cases {
		got := renderMarkdown(src, 60, false, diagram)
		if called != 0 {
			t.Fatalf("diagram called for protected source %q:\n%s", src, xansi.Strip(got))
		}
		if !strings.Contains(xansi.Strip(got), "graph TD") {
			t.Fatalf("content lost for %q:\n%s", src, xansi.Strip(got))
		}
	}
	// Nil callback keeps mermaid source without panicking.
	got := renderMarkdown("```mermaid\ngraph TD\n```", 60, false, nil)
	if !strings.Contains(xansi.Strip(got), "graph TD") {
		t.Fatalf("mermaid source lost with nil callback:\n%s", xansi.Strip(got))
	}
}

func TestRenderMarkdownAgentKeyValueUsesFieldBlock(t *testing.T) {
	raw := "说明\n- 任务 ID：abc\n- 交付路径：artifacts/a.go\n- 状态：ready\n完毕"
	got := renderMarkdown(raw, 44, true, nil)
	want := fieldBlock("任务 ID", "abc", 44) + "\n" +
		fieldBlock("交付路径", "artifacts/a.go", 44) + "\n" +
		fieldBlock("状态", "ready", 44)
	if !strings.Contains(xansi.Strip(got), want) {
		t.Fatalf("agent key-values not aligned with fieldBlock:\nwant:\n%s\ngot:\n%s", want, xansi.Strip(got))
	}
	if strings.Contains(xansi.Strip(got), "- 任务 ID") || strings.Contains(xansi.Strip(got), "- 状态") {
		t.Fatalf("bullets were not replaced:\n%s", xansi.Strip(got))
	}
	// User messages (agent=false) keep the original list markup.
	plain := xansi.Strip(renderMarkdown(raw, 44, false, nil))
	if strings.Contains(plain, fieldBlock("任务 ID", "abc", 44)) || !strings.Contains(plain, "任务 ID：abc") {
		t.Fatalf("agent=false was reformatted:\n%s", plain)
	}
}

func TestRenderMarkdownAgentKeyValueProtectedInFences(t *testing.T) {
	cases := []string{
		"提示：\n- 任务 ID：abc",
		"- 任务 ID：abc\n\n- 状态：ready",
		"- 任务 ID：abc\n- 请核对\n- 状态：ready",
		"```\n- 任务 ID：abc\n- 状态：ready\n```",
		"~~~text\n- 任务 ID：abc\n- 状态：ready\n~~~",
	}
	for _, src := range cases {
		got := xansi.Strip(renderMarkdown(src, 60, true, nil))
		if strings.Contains(got, fieldBlock("任务 ID", "abc", 60)) || strings.Contains(got, fieldBlock("状态", "ready", 60)) {
			t.Fatalf("protected key-value formatted for %q:\n%s", src, got)
		}
		for _, want := range []string{"任务 ID", "abc", "ready"} {
			if strings.Contains(src, want) && !strings.Contains(got, want) {
				t.Fatalf("content %q lost for %q:\n%s", want, src, got)
			}
		}
	}
}

func TestRenderMarkdownSanitizesControlsAndEntities(t *testing.T) {
	src := "\x1b[31m红\x1b[0m \x1b]52;c;abc\x07 **粗体**\n" +
		"危险 &#27;[2J 与 &#x1b;]52 和 &Tab; 及 &#10; 换行\n" +
		"<span>\x07</span>"
	got := renderMarkdown(src, 60, false, nil)
	plain := xansi.Strip(got)
	if !strings.Contains(plain, "红") || !strings.Contains(plain, "粗体") || !strings.Contains(plain, "[2J") {
		t.Fatalf("text or neutralized entity missing:\n%q", plain)
	}
	if strings.Contains(got, "\x1b[2J") || strings.Contains(got, "\x1b]52") || strings.ContainsAny(got, "\x07\x00") {
		t.Fatalf("unsafe terminal controls leaked:\n%q", got)
	}
	// Locally generated SGR remains for bold.
	if !strings.Contains(got, "\x1b[") {
		t.Fatalf("local SGR was stripped:\n%q", got)
	}
	// Raw source color was stripped before local rendering.
	if strings.Contains(got, "\x1b[31m") {
		t.Fatalf("source ANSI survived:\n%q", got)
	}
}

func TestRenderMarkdownLimitsAndFallback(t *testing.T) {
	if got := renderMarkdown("", 40, false, nil); got != "" {
		t.Fatalf("empty input = %q", got)
	}
	if got := renderMarkdown("   \n\t ", 40, false, nil); got != "" {
		t.Fatalf("whitespace input = %q", got)
	}
	for _, width := range []int{-5, 0, 1} {
		got := renderMarkdown("**安全原文**", width, false, nil)
		if !strings.Contains(strings.Join(strings.Fields(got), ""), "安全原文") {
			t.Fatalf("width %d lost text: %q", width, got)
		}
		if strings.Contains(got, "\x1b]") {
			t.Fatalf("width %d leaked OSC: %q", width, got)
		}
	}
	huge := strings.Repeat("开头内容 abcdef\n", maxMarkdownBytes)
	got := renderMarkdown(huge, 40, false, nil)
	if !strings.Contains(got, "开头内容") {
		t.Fatalf("oversized fallback lost prefix:\n%s", got[:min(len(got), 100)])
	}
	if len(got) > maxMarkdownBytes+1024 {
		t.Fatalf("oversized fallback not limited: %d bytes", len(got))
	}
	for _, line := range strings.Split(got, "\n") {
		if xansi.StringWidth(line) > 40 {
			t.Fatalf("oversized fallback exceeded width: %q", line)
		}
	}
	// Huge width is clamped and stays bounded.
	wide := renderMarkdown("abc", 1<<20, false, nil)
	if !strings.Contains(wide, "abc") {
		t.Fatalf("wide width lost text: %q", wide)
	}
}

func TestMarkdownReceiptWithInlineCode(t *testing.T) {
	src := "- 任务 ID：`dispatch-1`\n- 状态：**ready**\n- 交付路径：`artifacts/receipt.md`"
	got := xansi.Strip(renderMarkdown(src, 50, true, nil))
	want := fieldRow("任务 ID", "dispatch-1") + "\n" + fieldRow("状态", "ready") + "\n" + fieldRow("交付路径", "artifacts/receipt.md")
	if got != want {
		t.Fatalf("misaligned receipt or visible inline syntax:\n%s", got)
	}
}

func TestMarkdownOnlySGRFromRenderer(t *testing.T) {
	mixed := "\x1b[2J\x1b]52;c;untrusted\x07\x1b[1m加粗\x1b[0m\n\x00OK\x07"
	if got := sanitizeANSI(mixed); got != "\x1b[1m加粗\x1b[0m\nOK" {
		t.Fatalf("unexpected escapes: %q", got)
	}
}
