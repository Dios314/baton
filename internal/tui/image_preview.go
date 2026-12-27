package tui

import (
	"fmt"
	"image"
	"regexp"
	"strings"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	termimg "github.com/blacktop/go-termimg"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// Only project-scoped hashes can trigger image requests. Never load a URL,
// a path on the user's machine, or an image marker inside example code.
var projectImagePath = regexp.MustCompile(`^(?:\./)?images/([a-f0-9]{64})\.(?:jpg|jpeg|png|webp|gif)$`)

func imageRefs(src string, attachments []core.Image) []core.Image {
	_, refs := imageMarkdown(src, attachments)
	return refs
}

// Collect text inside formatting and link labels without their Markdown syntax.
func imageAlt(im *ast.Image, raw []byte) string {
	var b strings.Builder
	_ = ast.Walk(im, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.Text:
			b.Write(v.Value(raw))
			if v.SoftLineBreak() || v.HardLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(v.Value)
		case *ast.AutoLink:
			b.Write(v.Label(raw))
		case *ast.RawHTML:
			b.Write(v.Segments.Value(raw))
		}
		return ast.WalkContinue, nil
	})
	if name := one(b.String()); name != "" {
		return name
	}
	return "图片"
}

// Omit standalone project image links from the styled text. Display their
// descriptions and previews below the message. Source mode stays verbatim.
func imageMarkdown(src string, attachments []core.Image) (string, []core.Image) {
	var refs []core.Image
	seen := map[string]bool{}
	add := func(im core.Image) {
		if imageID.MatchString(im.ID) && !seen[im.ID] && len(refs) < 12 {
			refs = append(refs, im)
			seen[im.ID] = true
		}
	}
	for _, im := range attachments {
		add(im)
	}
	if !strings.Contains(src, "![") || len(src) > maxMarkdownBytes {
		return src, refs
	}
	raw := []byte(src)
	var preview []byte
	doc := goldmark.DefaultParser().Parse(text.NewReader(raw))
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		im, ok := n.(*ast.Image)
		if !ok || !entering {
			return ast.WalkContinue, nil
		}
		match := projectImagePath.FindSubmatch(im.Destination)
		if match == nil {
			return ast.WalkContinue, nil
		}
		id := string(match[1])
		add(core.Image{ID: id, Name: imageAlt(im, raw), Path: string(im.Destination)})

		p, ok := im.Parent().(*ast.Paragraph)
		if !ok || p.Parent() != doc || p.ChildCount() != 1 || !seen[id] {
			return ast.WalkContinue, nil
		}
		if preview == nil {
			preview = []byte(src)
		}
		for i := range p.Lines().Len() {
			seg := p.Lines().At(i)
			for j := seg.Start; j < seg.Stop; j++ {
				if preview[j] != '\n' {
					preview[j] = ' '
				}
			}
		}
		return ast.WalkContinue, nil
	})
	if preview != nil {
		src = strings.TrimRight(string(preview), " \r\t\n")
	}
	return src, refs
}

func chatImages(t core.Thread) []core.Image {
	seen := map[string]bool{}
	var out []core.Image
	add := func(s string, attached []core.Image) {
		for _, im := range imageRefs(s, attached) {
			if !seen[im.ID] {
				out = append(out, im)
				seen[im.ID] = true
			}
		}
	}
	for _, e := range t.Events {
		if e.Type == "user.message" {
			s, _ := e.Payload["text"].(string)
			add(s, e.Images)
		}
	}
	for _, m := range t.Messages {
		if m.State == "delivered" && m.Kind != "question" && !strings.HasPrefix(m.ID, "work-") && !strings.EqualFold(one(m.Agent), "bash") {
			add(m.Text, nil)
		}
	}
	return out
}

type thumbnails struct {
	width   int
	cards   map[string]string
	loading bool
}
type thumbsReady struct {
	loc   location
	width int
	cards map[string]string
}

func thumbnail(img image.Image, w, h int) (out string, err error) {
	defer func() {
		if recover() != nil {
			out = ""
			err = fmt.Errorf("无法显示缩略图")
		}
	}()
	b := img.Bounds()
	scale := min(float64(w)/float64(b.Dx()), float64(h*2)/float64(b.Dy()))
	cols := max(1, int(float64(b.Dx())*scale))
	rows := max(1, int(float64(b.Dy())*scale/2))
	// Mosaic consumes a 2 × 2 sample block per terminal cell.
	view, err := (&termimg.HalfblocksRenderer{}).Render(img, termimg.RenderOptions{Width: cols * 2, Height: rows * 2, ScaleMode: termimg.ScaleStretch})
	if err != nil {
		return "", err
	}
	return strings.TrimRight(view, "\n"), nil
}

// Download on a Bubble Tea command, never in View. Cache only bounded
// thumbnails, not full-resolution images or project credentials.
func (m *model) previewImages() tea.Cmd {
	if m.loc.page != chatView || !m.data.chat || !m.data.images || m.rawChat || !m.ready || m.title != "" || m.thumbs.loading {
		return nil
	}
	w := min(52, max(4, m.scroll.Width()-3))
	refs := chatImages(m.data.thread)
	if len(refs) > 12 {
		refs = refs[:12]
	}
	if m.thumbs.width != w {
		m.thumbs = thumbnails{width: w}
	}
	keep := map[string]string{}
	var ids []string
	for _, im := range refs {
		if body, ok := m.thumbs.cards[im.ID]; ok {
			keep[im.ID] = body
		} else {
			ids = append(ids, im.ID)
		}
	}
	m.thumbs.cards = keep
	if len(ids) == 0 {
		return nil
	}
	m.thumbs.loading = true
	loc, api := m.loc, m.api
	return func() tea.Msg {
		cards := map[string]string{}
		for _, id := range ids {
			img, err := api.loadImage(loc, id)
			var view string
			if err == nil {
				view, err = thumbnail(img, w, 10)
			}
			if err != nil {
				view = gold.Render("预览失败 · r 重试")
			}
			cards[id] = view
		}
		return thumbsReady{loc, w, cards}
	}
}

func (m *model) imageBody(body string, attached []core.Image, w int) string {
	if m.rawChat {
		for _, f := range attached {
			body += "\n" + clean(f.Path)
		}
		return strings.TrimPrefix(body, "\n")
	}
	for _, f := range attached {
		label := one(f.Name)
		if f.Width > 0 {
			label += fmt.Sprintf("  ·  %d × %d", f.Width, f.Height)
		}
		if body != "" {
			body += "\n"
		}
		body += aqua.Render("▧ ") + subtle.Render(ansi.Truncate(label, max(4, w-2), "…"))
		if card := m.thumbs.cards[f.ID]; card != "" && m.thumbs.width <= w {
			body += "\n" + card
		}
	}
	return body
}
