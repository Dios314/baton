package tui

import (
	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"fmt"
	termimg "github.com/blacktop/go-termimg"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"
	"image"
	"io"
	"os"
	"strings"
)

// Bubble Tea suspends its renderer while native terminal graphics own the
// alternate screen. This keeps graphic controls out of the scrollback and
// leaves chat text on the ordinary cell-based renderer.
type gallery struct {
	api           client
	loc           location
	refs          []core.Image
	in            io.Reader
	out           io.Writer
	width, height int
}

func (g *gallery) SetStdin(r io.Reader)  { g.in = r }
func (g *gallery) SetStdout(w io.Writer) { g.out = w }
func (g *gallery) SetStderr(io.Writer)   {}

type galleryDone struct{ err error }

func (m *model) openGallery() tea.Cmd {
	refs := chatImages(m.data.thread)
	if len(refs) == 0 {
		m.notice = "本对话暂时没有图片"
		return nil
	}
	g := &gallery{api: m.api, loc: m.loc, refs: refs, width: m.width, height: m.height}
	return tea.Exec(g, func(e error) tea.Msg { return galleryDone{e} })
}

// ConfigureImageProtocol uses non-interactive hints. Active terminal probes
// would compete with Bubble Tea and the gallery for keystrokes on stdin.
func ConfigureImageProtocol() {
	if os.Getenv("TERMIMG_BYPASS_DETECTION") != "" {
		return
	}
	protocol := "halfblocks"
	termName := strings.ToLower(os.Getenv("TERM"))
	program := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	switch {
	case os.Getenv("KITTY_WINDOW_ID") != "" || strings.Contains(termName, "kitty") || program == "ghostty" || program == "wezterm" || program == "rio" || strings.Contains(termName, "ghostty"):
		protocol = "kitty"
	case program == "iterm.app" || os.Getenv("ITERM_SESSION_ID") != "":
		protocol = "iterm2"
	case strings.Contains(termName, "sixel") || termName == "foot" || termName == "foot-extra":
		protocol = "sixel"
	}
	_ = os.Setenv("TERMIMG_BYPASS_DETECTION", protocol)
}

func largeImage(img image.Image, w, h int) (view string, err error) {
	defer func() {
		if recover() != nil {
			view, err = thumbnail(img, w, h)
		}
	}()
	// Don't let auto-detection change a multiplexer session's passthrough policy.
	if os.Getenv("TERMIMG_BYPASS_DETECTION") != "" && os.Getenv("TMUX") == "" && os.Getenv("STY") == "" {
		if p := termimg.DetectProtocol(); p != termimg.Halfblocks && p != termimg.Unsupported {
			view, err = termimg.New(img).Protocol(p).Size(w, h).Scale(termimg.ScaleFit).Render()
			if err == nil && view != "" {
				return view, nil
			}
		}
	}
	return thumbnail(img, w, h)
}

func (g *gallery) Run() error {
	if f, ok := g.in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		state, err := term.MakeRaw(int(f.Fd()))
		if err != nil {
			return err
		}
		defer term.Restore(int(f.Fd()), state)
	}
	const clear = "\x1b[H\x1b[2J"
	fmt.Fprint(g.out, "\x1b[?1049h\x1b[?25l", clear)
	defer fmt.Fprint(g.out, "\x1b[0m\x1b[?25h\x1b[?1049l")
	for i := 0; ; {
		ref := g.refs[i]
		w, h := g.width, g.height
		if f, ok := g.out.(*os.File); ok {
			if x, y, e := term.GetSize(int(f.Fd())); e == nil {
				w, h = x, y
			}
		}
		w, h = min(300, max(8, w-2)), min(120, max(2, h-5))
		header := fmt.Sprintf("Baton  ·  %d/%d  %s", i+1, len(g.refs), one(ref.Name))
		fmt.Fprint(g.out, clear, ansi.Truncate(header, w, "…"), "\r\n", ansi.Truncate("← 上一张   → 下一张   Esc 返回", w, "…"), "\r\n\r\n")
		img, err := g.api.loadImage(g.loc, ref.ID)
		if err != nil {
			return err
		}
		view, err := largeImage(img, w, h)
		if err != nil {
			return err
		}
		fmt.Fprint(g.out, strings.ReplaceAll(view, "\n", "\r\n"))
		var key [8]byte
		n, err := g.in.Read(key[:])
		if err != nil {
			return err
		}
		switch string(key[:n]) {
		case "\x1b[C", "\x1bOC", "\x1b[B", "\x1bOB":
			i = (i + 1) % len(g.refs)
		case "\x1b[D", "\x1bOD", "\x1b[A", "\x1bOA":
			i = (i + len(g.refs) - 1) % len(g.refs)
		case "\x1b", "\r", "\x03":
			return nil
		}
	}
}
