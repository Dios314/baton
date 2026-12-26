package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func assertMermaidRendered(t *testing.T, out string, width int, wants ...string) {
	t.Helper()
	if strings.HasPrefix(out, "Mermaid 图未渲染 · ") {
		t.Fatalf("unexpected fallback:\n%s", out)
	}
	if out == "" {
		t.Fatal("empty render")
	}
	for i, line := range strings.Split(out, "\n") {
		if w := ansi.StringWidth(line); w > width {
			t.Errorf("line %d width %d exceeds %d: %q", i+1, w, width, line)
		}
		if strings.ContainsAny(line, "\x1b\t\r") {
			t.Errorf("line %d contains raw control characters: %q", i+1, line)
		}
	}
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("render missing %q:\n%s", want, out)
		}
	}
}

func assertMermaidFallback(t *testing.T, out, source, reason string) {
	t.Helper()
	if !strings.HasPrefix(out, "Mermaid 图未渲染 · ") {
		t.Fatalf("expected fallback, got:\n%s", out)
	}
	if !strings.Contains(out, reason) {
		t.Errorf("fallback reason missing %q:\n%s", reason, out)
	}
	if !strings.Contains(out, "源码\n"+clean(source)) {
		t.Errorf("fallback did not keep cleaned source:\n%s", out)
	}
}

func TestRenderMermaidFlowchartChinese(t *testing.T) {
	source := "flowchart LR\n  A[开始] --> B{判断}\n  B -->|是| C[结束]"
	out := renderMermaid(source, 80)
	assertMermaidRendered(t, out, 80, "开始", "判断", "结束", "是", "┌", "─")
}

func TestRenderMermaidGraphTD(t *testing.T) {
	source := "graph TD\n  A[开始] --> B[完成]"
	out := renderMermaid(source, 40)
	assertMermaidRendered(t, out, 40, "开始", "完成", "┌", "│", "▼")
}

func TestRenderMermaidSequenceDiagramChinese(t *testing.T) {
	source := "sequenceDiagram\n  participant 用户\n  participant 服务\n  用户->>服务: 请求数据\n  服务-->>用户: 返回结果"
	out := renderMermaid(source, 80)
	assertMermaidRendered(t, out, 80, "用户", "服务", "请求数据", "返回结果", "►", "◄")

	// The sequence renderer ignores MaxWidth, so renderMermaid must check
	// terminal cell width itself. This Chinese diagram needs 21 columns.
	if got := renderMermaid(source, 21); strings.HasPrefix(got, "Mermaid 图未渲染 · ") {
		t.Fatalf("width 21 should fit:\n%s", got)
	}
	if got := renderMermaid(source, 20); !strings.Contains(got, "图形过宽") {
		t.Fatalf("width 20 should fall back as too wide:\n%s", got)
	}
}

func TestRenderMermaidERDiagram(t *testing.T) {
	source := "erDiagram\n  CUSTOMER ||--o{ ORDER : places\n  ORDER ||--|{ LINE_ITEM : contains\n  CUSTOMER {\n    string name\n  }"
	out := renderMermaid(source, 80)
	assertMermaidRendered(t, out, 80, "CUSTOMER", "ORDER", "LINE_ITEM", "places", "contains", "┌")
}

func TestRenderMermaidCleansSourceBeforeRendering(t *testing.T) {
	source := "\x1b[32mflowchart LR\x1b[0m\n\tA[开始]\t--> B[结束]\x07"
	out := renderMermaid(source, 60)
	assertMermaidRendered(t, out, 60, "开始", "结束", "►")
	for _, r := range out {
		if r == '\x07' || r == '\x1b' || r == '\t' {
			t.Fatalf("rendered output leaked control rune %q", r)
		}
	}
}

func TestRenderMermaidInvalidFallsBackWithCleanSource(t *testing.T) {
	source := "not a diagram\n\x1b[31m颜色\x1b[0m\t标签\x07"
	out := renderMermaid(source, 80)
	assertMermaidFallback(t, out, source, "语法无效")
	if strings.ContainsAny(out, "\x1b\x07\t") {
		t.Fatalf("fallback leaked control characters: %q", out)
	}
	if strings.Contains(out, "┌") {
		t.Fatalf("invalid diagram should not draw boxes:\n%s", out)
	}
}

func TestRenderMermaidEmptyFallsBack(t *testing.T) {
	for _, source := range []string{"", " \t\n"} {
		out := renderMermaid(source, 40)
		assertMermaidFallback(t, out, source, "内容为空")
	}
}

func TestRenderMermaidTooWideFallsBack(t *testing.T) {
	source := "flowchart LR\n  A[开始] --> B{判断}\n  B -->|是| C[结束]"
	out := renderMermaid(source, 10)
	assertMermaidFallback(t, out, source, "图形过宽")
}

func TestRenderMermaidGuardsInputSizeAndComplexity(t *testing.T) {
	oversized := "flowchart LR\n" + strings.Repeat("A-->B\n", maxMermaidBytes/6+10)
	out := renderMermaid(oversized, 80)
	assertMermaidFallback(t, out, oversized, "过大或过于复杂")

	manyLines := "flowchart LR\n" + strings.Repeat("A\n", maxMermaidLines)
	out = renderMermaid(manyLines, 80)
	assertMermaidFallback(t, out, manyLines, fmt.Sprintf("上限 %d 行", maxMermaidLines))

	manyLinks := "flowchart LR\n" + strings.Repeat("A-->B-->C\n", maxMermaidLinks/2+1)
	out = renderMermaid(manyLinks, 80)
	assertMermaidFallback(t, out, manyLinks, fmt.Sprintf("连接超过 %d 条", maxMermaidLinks))
}

func TestRenderMermaidHostileInputsFallBackWithoutPanic(t *testing.T) {
	inputs := []string{
		"flowchart LR\n  A -->",
		"sequenceDiagram\n  A->>B: hi\n  loop",
		"erDiagram\n  A ||--o{",
		"flowchart LR\n  A[未闭合",
		"flowchart LR\n  A --> B\n  B --> C\n  C --> A\n",
	}
	for _, source := range inputs {
		for _, width := range []int{-1, 0, 1, 20} {
			out := renderMermaid(source, width)
			if strings.TrimSpace(out) == "" {
				t.Fatalf("empty output for %q width %d", source, width)
			}
		}
	}
}

func TestMermaidFlowSyntax(t *testing.T) {
	src := "flowchart TD; A[需求] --> B{明确?}; B -- 是 --> C[执行]; B -- 否 --> D[提问]"
	got := renderMermaid(src, 80)
	assertMermaidRendered(t, got, 80, "需求", "明确?", "是", "执行", "否", "提问")
	if strings.Count(got, "┌") != 4 || strings.Contains(got, "--") {
		t.Fatalf("edge label became a node:\n%s", got)
	}
	for _, literal := range []string{"flowchart LR\nA[\"a; b\"] -->|a; b| B", "sequenceDiagram\n A->>B: a;b", "flowchart LR\n %% comment; -- x -->", "flowchart LR\n A --- B --> C"} {
		if normalizeFlow(literal) != literal {
			t.Fatalf("changed label: %s", literal)
		}
	}
	bad := "flowchart TD\nA -->"
	assertMermaidFallback(t, renderMermaid(bad, 80), bad, "语法")
}
