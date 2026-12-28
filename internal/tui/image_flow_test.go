package tui

import (
	"bytes"
	"encoding/json"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	termimg "github.com/blacktop/go-termimg"
	"github.com/charmbracelet/x/ansi"
)

func TestImageChatUploadRetryAndPreview(t *testing.T) {
	png := realPNG(t)
	f := writeTemp(t, t.TempDir(), "截图 1.png", png)
	id := imageHash(png)
	img := core.Image{ID: id, Name: "截图 1.png", Path: "images/" + id + ".png", Width: 4, Height: 4}
	msgs := make(chan core.ChatInput, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/projects/pr/images":
			data, _ := io.ReadAll(r.Body)
			if !bytes.Equal(data, png) || r.URL.Query().Get("name") != img.Name {
				t.Error("incorrect attachment")
			}
			json.NewEncoder(w).Encode(img)
		case "POST /api/projects/pr/chat":
			var chat core.ChatInput
			if err := json.NewDecoder(r.Body).Decode(&chat); err != nil {
				t.Error(err)
			}
			msgs <- chat
			if len(msgs) == 1 {
				http.Error(w, "try again", http.StatusServiceUnavailable)
				return
			}
			w.Write([]byte("{}"))
		case "GET /api/projects/pr/images/" + id:
			w.Write(png)
		default:
			t.Error(r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	m := New(srv.URL).(*model)
	m.loc = location{"pr", "chat", chatView}
	m.ready = true
	m.data = snapshot{chat: true, images: true, projects: []core.Status{{}}}
	m.Update(tea.WindowSizeMsg{Width: 116, Height: 30})
	ctrl := func(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Mod: tea.ModCtrl} }
	pressKey(m, ctrl('o'))
	if m.images.picker == nil {
		t.Fatal("no file picker")
	}
	pressKey(m, tea.KeyPressMsg{Code: tea.KeyEsc})
	drop := func() {
		cmd := pressKey(m, tea.PasteMsg{Content: "'" + f + "'"})
		if cmd == nil {
			t.Fatal("no staging command")
		}
		m.Update(cmd())
	}
	drop()
	drop()
	if !m.composing || len(m.images.files) != 1 || m.images.reading {
		t.Fatal("image drop/duplicate")
	}
	pressKey(m, ctrl('x'))
	if len(m.images.files) != 0 {
		t.Fatal("remove")
	}
	drop()
	pressKey(m, tea.KeyPressMsg{Code: tea.KeyEsc})
	if len(m.images.files) != 0 || m.composing {
		t.Fatal("cancel")
	}
	drop()
	cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil || !m.busy {
		t.Fatal("image-only send")
	}
	m.Update(cmd())
	if m.retry == nil || m.busy {
		t.Fatal("retry unavailable")
	}
	if err := os.WriteFile(f, []byte("modified locally"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd = pressKey(m, keyRune('r'))
	m.Update(cmd())
	if m.retry != nil || len(msgs) != 2 {
		t.Fatal("retry failed", m.notice)
	}
	a, b := <-msgs, <-msgs
	if a.Key == "" || a.Key != b.Key || a.Text != "" || len(a.Images) != 1 || len(b.Images) != 1 || a.Images[0] != id || b.Images[0] != id {
		t.Fatal(a, b)
	}
	m.ready = true
	m.data.thread.Events = []core.Entry{{Event: core.Event{Type: "user.message", Images: []core.Image{img}}}}
	m.layout(true)
	cmd = m.previewImages()
	if cmd == nil {
		t.Fatal("no preview")
	}
	m.Update(cmd())
	if !strings.Contains(ansi.Strip(m.View().Content), img.Name) || !strings.Contains(m.thumbs.cards[id], "\x1b[") || m.previewImages() != nil {
		t.Fatal("missing or uncached preview")
	}
	pressKey(m, keyRune('m'))
	if src := m.chatContent(100); !strings.Contains(src, img.Path) || strings.Contains(src, img.Name) {
		t.Fatal(src)
	}
	var out bytes.Buffer
	t.Setenv("TERMIMG_BYPASS_DETECTION", "halfblocks")
	g := gallery{m.api, m.loc, []core.Image{img, {ID: id, Name: "second.png"}}, io.MultiReader(strings.NewReader("\x1b[C"), strings.NewReader("\x1b[D"), strings.NewReader("\x1b")), &out, 80, 26}
	if err := g.Run(); err != nil || !strings.Contains(out.String(), "2/2  second.png") || strings.Count(out.String(), "1/2") != 2 || !strings.HasSuffix(out.String(), "\x1b[?1049l") {
		t.Fatal("gallery paging", err)
	}
}

func TestImageMarkdownOnlyProject(t *testing.T) {
	id := strings.Repeat("a", 64)
	pic := "![样图](images/" + id + ".png)"
	for _, s := range []string{"![图](https://example.com/a.png)", "![图](/etc/sample.jpg)", "![图](images/../../" + id + ".png)", "\x60" + pic + "\x60", "\x60\x60\x60\n" + pic + "\n\x60\x60\x60"} {
		if len(imageRefs(s, nil)) != 0 {
			t.Fatal("unsafe reference", s)
		}
	}
	refs := imageRefs(pic+"\n\n"+pic, nil)
	if len(refs) != 1 || refs[0].ID != id || refs[0].Name != "样图" {
		t.Fatal(refs)
	}
	if got, _ := imageMarkdown("示例\n\n"+pic, nil); got != "示例" {
		t.Fatal(got)
	}
	inline := "参见 " + pic + " 的说明"
	if got, _ := imageMarkdown(inline, nil); got != inline {
		t.Fatalf("inline image changed surrounding text: %q", got)
	}
	if got, _ := imageMarkdown("\x60\x60\x60\n"+pic+"\n\x60\x60\x60\n\n"+pic, nil); strings.Count(got, id) != 1 {
		t.Fatal("damaged code or raw hash", got)
	}
	th := receiptThread(core.Message{Agent: "codebuddy", Text: pic})
	if images := chatImages(th); len(images) != 1 || images[0].ID != id {
		t.Fatal(images)
	}
}

func TestImageMarkdownAlt(t *testing.T) {
	id := strings.Repeat("b", 64)
	path := "images/" + id + ".png"
	for _, tc := range []struct{ alt, want string }{
		{"开头**加粗**中间`代码`和[链接](https://example.com)结尾", "开头加粗中间代码和链接结尾"},
		{"文档 <https://example.com>", "文档 https://example.com"},
		{"  第一行\n第二行  ", "第一行 第二行"},
		{"第一行  \n第二行", "第一行 第二行"},
		{"", "图片"},
		{"   ", "图片"},
	} {
		src := "![" + tc.alt + "](" + path + ")"
		body, refs := imageMarkdown(src, nil)
		if len(refs) != 1 || refs[0].ID != id || refs[0].Path != path || refs[0].Name != tc.want {
			t.Errorf("alt %q: got %+v, want one image named %q", tc.alt, refs, tc.want)
		}
		if body != "" {
			t.Errorf("standalone image left in preview: %q", body)
		}
	}
}

func TestImageMarkdownMultilinePreview(t *testing.T) {
	path := "images/" + strings.Repeat("a", 64) + ".png"
	src := "前文\n\n![第一行\n第二行](" + path + ")\n\n后文"
	m := New("http://localhost").(*model)
	m.data = snapshot{chat: true, images: true, thread: receiptThread(core.Message{Text: src})}
	preview := ansi.Strip(m.chatContent(120))
	if strings.Contains(preview, path) || strings.Count(preview, "第一行") != 1 ||
		!strings.Contains(preview, "第一行 第二行") || !strings.Contains(preview, "前文") || !strings.Contains(preview, "后文") {
		t.Fatalf("unexpected image preview:\n%s", preview)
	}
	m.rawChat = true
	if raw := ansi.Strip(m.chatContent(120)); !strings.Contains(raw, path) {
		t.Fatalf("missing image path in source mode:\n%s", raw)
	}
}

func TestImageGalleryProtocols(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("STY", "")
	img := image.NewRGBA(image.Rect(0, 0, 64, 32))
	for _, check := range []struct{ p, marker string }{{"kitty", "\x1b_G"}, {"iterm2", "\x1b]1337;"}, {"sixel", "\x1bP"}, {"halfblocks", "\x1b["}} {
		t.Run(check.p, func(t *testing.T) {
			termimg.ClearFeatureCache()
			t.Cleanup(termimg.ClearFeatureCache)
			t.Setenv("TERMIMG_BYPASS_DETECTION", check.p)
			out, err := largeImage(img, 32, 12)
			if err != nil || !strings.Contains(out, check.marker) {
				t.Fatalf("missing graphics protocol %s %q %v", check.p, out[:min(70, len(out))], err)
			}
			if check.p == "halfblocks" && ansi.StringWidth(strings.Split(out, "\n")[0]) != 32 {
				t.Fatal("wrong preview width")
			}
		})
	}
}
