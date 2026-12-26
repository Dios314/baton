package tui

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/glamour"
	gansi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

const (
	maxMarkdownBytes = 64 << 10
	maxMarkdownWidth = 512
	minMarkdownWidth = 4
)

// TUI palette, shared with view.go. Glamour uses the same accents so Markdown
// blends into the rest of the interface.
const (
	mdViolet = "#A497FB"
	mdAqua   = "#39C6B4"
	mdGold   = "#EBA84F"
	mdSubtle = "#8593A9"
	mdLine   = "#48536A"
)

func mdStr(s string) *string { return &s }
func mdBool(b bool) *bool    { return &b }
func mdUint(u uint) *uint    { return &u }

// renderMarkdown renders text for the TUI at width terminal cells. It returns
// plain, already-safe text when width is unusable or rendering fails. Top-level
// closed mermaid fences are handed to diagram and spliced verbatim; all other
// Markdown is rendered by Glamour.
func renderMarkdown(text string, width int, agent bool, diagram func(string, int) string) (out string) {
	src := neutralizeControlEntities(clean(text))
	if strings.TrimSpace(src) == "" {
		return ""
	}
	w := min(width, maxMarkdownWidth)
	if width < minMarkdownWidth || len(src) > maxMarkdownBytes {
		fallbackWidth := width
		if width >= minMarkdownWidth {
			fallbackWidth = w
		}
		return safeMarkdownFallback(src, fallbackWidth)
	}
	defer func() {
		if recover() != nil {
			out = safeMarkdownFallback(src, w)
		}
	}()

	pieces := splitMarkdownPieces(src, w, agent, diagram != nil)
	var b strings.Builder
	have := false
	lastTrail := 0
	carryBlank := 0
	for _, p := range pieces {
		var rendered string
		lead, trail := 0, 0
		switch p.kind {
		case mdPieceMarkdown:
			lead, trail = blankEdges(p.lines)
			raw := strings.Join(p.lines, "\n")
			if strings.TrimSpace(raw) == "" {
				carryBlank = max(carryBlank, lead)
				continue
			}
			s, err := renderMarkdownChunk(raw, w)
			if err != nil {
				return safeMarkdownFallback(src, w)
			}
			rendered = s
		case mdPieceDiagram:
			rendered = xansi.Hardwrap(diagram(p.body, w), w, true)
		case mdPieceFields:
			rendered = p.out
		}
		if rendered == "" {
			continue
		}
		if have {
			blanks := max(lastTrail, lead, carryBlank)
			if blanks > 0 {
				b.WriteString("\n\n")
			} else {
				b.WriteByte('\n')
			}
		}
		b.WriteString(rendered)
		have = true
		lastTrail = trail
		carryBlank = 0
	}
	return b.String()
}

type mdPieceKind int

const (
	mdPieceMarkdown mdPieceKind = iota
	mdPieceDiagram
	mdPieceFields
)

type mdPiece struct {
	kind  mdPieceKind
	lines []string
	body  string
	out   string
}

// Goldmark identifies actual top-level blocks. Never lift a diagram or a
// receipt out of an example, quotation or nested list.
func splitMarkdownPieces(src string, width int, agent, hasDiagram bool) []mdPiece {
	lines := strings.Split(src, "\n")
	index := make([]int, len(lines))
	for i := 1; i < len(lines); i++ {
		index[i] = index[i-1] + len(lines[i-1]) + 1
	}
	lineAt := func(pos int) int {
		i, ok := slices.BinarySearch(index, pos)
		if !ok {
			i--
		}
		return i
	}
	source := []byte(src)
	doc := goldmark.DefaultParser().Parse(text.NewReader(source))
	fences := map[int]int{}
	fields := map[int]bool{}
	for node := doc.FirstChild(); node != nil; node = node.NextSibling() {
		switch block := node.(type) {
		case *ast.FencedCodeBlock:
			if !hasDiagram || block.Info == nil || !strings.EqualFold(string(block.Language(source)), "mermaid") {
				continue
			}
			start := lineAt(block.Info.Segment.Start)
			// An unterminated fence consumes the remainder of the document.
			end := start + 1 + block.Lines().Len()
			if end < len(lines) && strings.TrimSpace(lines[end]) != "" {
				fences[start] = end
			}
		case *ast.List:
			if !agent {
				continue
			}
			for item := block.FirstChild(); item != nil; item = item.NextSibling() {
				first := item.FirstChild()
				if first != nil && (first.Kind() == ast.KindTextBlock || first.Kind() == ast.KindParagraph) && first.Lines().Len() > 0 {
					fields[lineAt(first.Lines().At(0).Start)] = true
				}
			}
		case *ast.Paragraph:
			// The Unicode bullet used by some CLIs isn't a Markdown list.
			if !agent {
				continue
			}
			for j := 0; j < block.Lines().Len(); j++ {
				i := lineAt(block.Lines().At(j).Start)
				if strings.HasPrefix(strings.TrimSpace(lines[i]), "• ") {
					fields[i] = true
				}
			}
		}
	}

	var pieces []mdPiece
	start := 0
	flush := func(end int) {
		if end > start {
			pieces = append(pieces, mdPiece{kind: mdPieceMarkdown, lines: lines[start:end]})
		}
	}
	for i := 0; i < len(lines); {
		if end, ok := fences[i]; ok {
			flush(i)
			pieces = append(pieces, mdPiece{kind: mdPieceDiagram, body: strings.Join(lines[i+1:end], "\n")})
			i = end + 1
			start = i
			continue
		}
		j := i
		for fields[j] {
			if _, _, ok := keyValueLine(lines[j]); !ok {
				break
			}
			j++
		}
		if j-i < 2 {
			i++
			continue
		}
		flush(i)
		var rows []string
		for _, line := range lines[i:j] {
			label, value, _ := keyValueLine(line)
			rows = append(rows, markdownField(label, value, width))
		}
		pieces = append(pieces, mdPiece{kind: mdPieceFields, out: strings.Join(rows, "\n")})
		start = j
		i = j
	}
	flush(len(lines))
	return pieces
}

// Apply inline styles to the value without disturbing the shared label grid.
func markdownField(label, value string, width int) string {
	if strings.ContainsAny(value, "`*[~_") {
		prefix := fieldRow(label, "")
		column := xansi.StringWidth(prefix)
		if width-column >= 8 {
			if s, err := renderMarkdownChunk(value, width-column); err == nil && s != "" {
				return prefix + strings.ReplaceAll(s, "\n", "\n"+strings.Repeat(" ", column))
			}
		}
	}
	return fieldBlock(label, value, width)
}

func renderMarkdownChunk(chunk string, width int) (string, error) {
	r, err := glamour.NewTermRenderer(
		glamour.WithStyles(markdownStyle()),
		glamour.WithWordWrap(width),
		glamour.WithPreservedNewLines(),
		glamour.WithTableWrap(true),
		glamour.WithInlineTableLinks(true),
	)
	if err != nil {
		return "", err
	}
	rendered, err := r.Render(chunk)
	if err != nil {
		return "", err
	}
	rendered = sanitizeANSI(rendered)
	var lines []string
	for _, line := range strings.Split(rendered, "\n") {
		line = trimRightSpaceANSI(line)
		if xansi.StringWidth(line) > width {
			line = xansi.Hardwrap(line, width, true)
		}
		for _, sub := range strings.Split(line, "\n") {
			lines = append(lines, trimRightSpaceANSI(sub))
		}
	}
	return trimBlankLines(strings.Join(lines, "\n")), nil
}

func markdownStyle() gansi.StyleConfig {
	s := styles.DarkStyleConfig

	s.Document = gansi.StyleBlock{
		StylePrimitive: gansi.StylePrimitive{},
		Margin:         mdUint(0),
	}
	s.Paragraph = gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{}}
	s.Heading = gansi.StyleBlock{
		StylePrimitive: gansi.StylePrimitive{BlockSuffix: "\n"},
	}
	s.H1 = markdownHeading(mdViolet)
	s.H2 = markdownHeading(mdViolet)
	s.H3 = markdownHeading(mdViolet)
	s.H4 = markdownHeading(mdAqua)
	s.H5 = markdownHeading(mdAqua)
	s.H6 = markdownHeading(mdAqua)
	s.Strong = gansi.StylePrimitive{Bold: mdBool(true)}
	s.Emph = gansi.StylePrimitive{Italic: mdBool(true)}
	s.Strikethrough = gansi.StylePrimitive{CrossedOut: mdBool(true)}
	s.BlockQuote = gansi.StyleBlock{
		StylePrimitive: gansi.StylePrimitive{Color: mdStr(mdSubtle)},
		Indent:         mdUint(1),
		IndentToken:    mdStr("│ "),
	}
	s.List = gansi.StyleList{LevelIndent: 2}
	s.Item = gansi.StylePrimitive{BlockPrefix: "• ", Color: mdStr(mdAqua)}
	s.Enumeration = gansi.StylePrimitive{BlockPrefix: ". ", Color: mdStr(mdGold)}
	s.Task = gansi.StyleTask{
		StylePrimitive: gansi.StylePrimitive{Color: mdStr(mdAqua)},
		Ticked:         "✓ ",
		Unticked:       "☐ ",
	}
	s.Link = gansi.StylePrimitive{Color: mdStr(mdSubtle), Underline: mdBool(true)}
	s.LinkText = gansi.StylePrimitive{Color: mdStr(mdAqua), Bold: mdBool(true)}
	s.HorizontalRule = gansi.StylePrimitive{
		Color:  mdStr(mdLine),
		Format: "\n--------\n",
	}
	s.Code = gansi.StyleBlock{
		StylePrimitive: gansi.StylePrimitive{Color: mdStr(mdGold)},
	}
	s.CodeBlock.Margin = mdUint(0)
	s.CodeBlock.Indent = nil
	if s.CodeBlock.Chroma != nil {
		chroma := *s.CodeBlock.Chroma
		// No full-block background; keep the dark syntax palette.
		chroma.Background = gansi.StylePrimitive{}
		s.CodeBlock.Chroma = &chroma
	}
	s.Table = gansi.StyleTable{
		StyleBlock: gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{}},
	}
	return s
}

func markdownHeading(color string) gansi.StyleBlock {
	return gansi.StyleBlock{
		StylePrimitive: gansi.StylePrimitive{
			Color: mdStr(color),
			Bold:  mdBool(true),
		},
	}
}

func blankEdges(lines []string) (lead, trail int) {
	blank := func(s string) bool { return strings.TrimSpace(s) == "" }
	for lead < len(lines) && blank(lines[lead]) {
		lead++
	}
	if lead == len(lines) {
		return lead, lead
	}
	for trail < len(lines)-lead && blank(lines[len(lines)-1-trail]) {
		trail++
	}
	return lead, trail
}

var entityRefPattern = regexp.MustCompile(`&#(?:[xX][0-9a-fA-F]+|[0-9]+);?|&[A-Za-z][A-Za-z0-9]*;`)

// neutralizeControlEntities removes HTML entities that would decode to control
// characters, so Glamour's entity decoding cannot smuggle terminal controls.
func neutralizeControlEntities(s string) string {
	if !strings.ContainsRune(s, '&') {
		return s
	}
	return entityRefPattern.ReplaceAllStringFunc(s, func(ref string) string {
		decoded := html.UnescapeString(ref)
		if decoded == ref {
			return ref
		}
		for _, r := range decoded {
			if isHiddenControl(r) {
				return ""
			}
		}
		return ref
	})
}

func isHiddenControl(r rune) bool {
	if unicode.IsControl(r) {
		return true
	}
	return r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

// Decode control sequences using the same parser as Bubble Tea. Only
// numeric SGR (style) controls may pass from the renderer to the viewport.
var sgrPattern = regexp.MustCompile(`^\x1b\[[0-9;:]*m$`)

func sanitizeANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	var state byte
	for len(s) > 0 {
		seq, w, n, next := xansi.DecodeSequence(s, state, nil)
		if n == 0 {
			break
		}
		s, state = s[n:], next
		switch {
		case seq == "\t":
			b.WriteByte(' ')
		case seq == "\n" || w > 0 || sgrPattern.MatchString(seq):
			b.WriteString(seq)
		}
	}
	return b.String()
}

// Remove Glamour's full-width padding while retaining any trailing resets.
func trimRightSpaceANSI(s string) string {
	plain := strings.TrimRight(xansi.Strip(s), " \t")
	if plain == "" {
		return ""
	}
	return xansi.Truncate(s, xansi.StringWidth(plain), "")
}

func trimBlankLines(s string) string {
	lines := strings.Split(s, "\n")
	blank := func(line string) bool {
		return strings.TrimSpace(xansi.Strip(line)) == ""
	}
	start, end := 0, len(lines)
	for start < end && blank(lines[start]) {
		start++
	}
	for end > start && blank(lines[end-1]) {
		end--
	}
	if start >= end {
		return ""
	}
	return strings.Join(lines[start:end], "\n")
}

// safeMarkdownFallback returns cleaned source text without Markdown rendering.
func safeMarkdownFallback(src string, width int) string {
	s := neutralizeControlEntities(clean(src))
	if len(s) > maxMarkdownBytes {
		cut := maxMarkdownBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "\n… 预览已截断，按 m 查看完整原文"
	}
	if width < 1 {
		return trimBlankLines(s)
	}
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		for _, sub := range strings.Split(xansi.Hardwrap(line, width, true), "\n") {
			lines = append(lines, trimRightSpaceANSI(sub))
		}
	}
	return trimBlankLines(strings.Join(lines, "\n"))
}
