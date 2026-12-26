package tui

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/AlexanderGrooff/mermaid-ascii/pkg/diagram"
	"github.com/AlexanderGrooff/mermaid-ascii/pkg/render"
	"github.com/charmbracelet/x/ansi"
)

const (
	maxMermaidBytes = 16 << 10
	maxMermaidLines = 300
	maxMermaidLinks = 100
)

// mermaidLinkPattern counts connectors without interpreting diagram grammar.
// Longest tokens come first so --x, --> and --- are not counted as a bare --.
var mermaidLinkPattern = regexp.MustCompile(`-->>|->>|-->|==>|--x|--\)|->|---|==|--`)

// mermaid-ascii expects one flow statement per line and pipe-delimited
// edge labels. Preserve punctuation inside labels, comments and other diagrams.
var (
	flowHeader = regexp.MustCompile(`^\s*(?:%%[^\n]*\n\s*)*(?:flowchart|graph)\b`)
	flowTokens = regexp.MustCompile(`%%[^\n]*|"[^"\n]*"|\[[^\]\n]*\]|\{[^}\n]*\}|\([^\)\n]*\)|\|[^|\n]*\||---|--[ \t]+[^;|\n<>]+?[ \t]+-->|;`)
	brokenLink = regexp.MustCompile(`(?m)(?:-->|==>|-\.->)\s*(?:%%[^\n]*)?$`)
)

func normalizeFlow(src string) string {
	if !flowHeader.MatchString(src) {
		return src
	}
	return flowTokens.ReplaceAllStringFunc(src, func(token string) string {
		if token == ";" {
			return "\n"
		}
		if strings.HasSuffix(token, "-->") && strings.HasPrefix(token, "--") {
			return "-->|" + strings.TrimSpace(token[2:len(token)-3]) + "|"
		}
		return token
	})
}

// renderMermaid turns Mermaid source from a Markdown fence into Unicode
// terminal graphics. Invalid, oversized or over-wide input returns a readable
// notice followed by the cleaned complete source; graphics are never clipped.
func renderMermaid(text string, width int) (out string) {
	source := clean(text)
	defer func() {
		if recover() != nil {
			out = mermaidFallback("渲染时发生异常，已回退到源码。", source)
		}
	}()

	if strings.TrimSpace(source) == "" {
		return mermaidFallback("内容为空。", source)
	}
	if len(source) > maxMermaidBytes {
		return mermaidFallback(fmt.Sprintf("输入过大或过于复杂：源码 %d 字节，上限 %d 字节。", len(source), maxMermaidBytes), source)
	}
	if lines := strings.Count(source, "\n") + 1; lines > maxMermaidLines {
		return mermaidFallback(fmt.Sprintf("输入过大或过于复杂：共 %d 行，上限 %d 行。", lines, maxMermaidLines), source)
	}
	if links := len(mermaidLinkPattern.FindAllStringIndex(source, maxMermaidLinks+1)) + strings.Count(source, "&"); links > maxMermaidLinks {
		return mermaidFallback(fmt.Sprintf("输入过大或过于复杂：连接超过 %d 条。", maxMermaidLinks), source)
	}
	if width < 0 {
		width = 0
	}

	cfg := diagram.DefaultConfig()
	cfg.MaxWidth = width
	cfg.PaddingBetweenY = 2
	cfg.PaddingBetweenX = 3
	if err := cfg.Validate(); err != nil {
		return mermaidFallback("配置无效："+one(err.Error())+"。", source)
	}

	src := normalizeFlow(source)
	if flowHeader.MatchString(src) && brokenLink.MatchString(src) {
		return mermaidFallback("语法无效，缺少目标节点。", source)
	}
	rendered, err := render.RenderDiagram(src, cfg)
	if err != nil {
		reason := ansi.Truncate(one(err.Error()), 160, "…")
		return mermaidFallback("语法无效或暂不支持（"+reason+"）。", source)
	}

	rendered = clean(rendered)
	lines := strings.Split(rendered, "\n")
	widest := 0
	for i, line := range lines {
		line = strings.TrimRight(line, " \t")
		lines[i] = line
		if w := ansi.StringWidth(line); w > widest {
			widest = w
		}
	}
	if widest == 0 {
		return mermaidFallback("没有生成可显示的图形。", source)
	}
	if width > 0 && widest > width {
		return mermaidFallback(fmt.Sprintf("图形过宽：需要 %d 列，当前只有 %d 列。", widest, width), source)
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

func mermaidFallback(reason, source string) string {
	return "Mermaid 图未渲染 · " + reason + "\n源码\n" + source
}
