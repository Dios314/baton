package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"alwayson/internal/core"
	"charm.land/bubbles/v2/filepicker"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type imageDraft struct {
	files    []pendingImage
	picker   *filepicker.Model
	selected []string
	reading  bool
	hint     string
	dir      string
}

type stagedImages struct {
	files []pendingImage
	err   error
}

func (m *model) addImages(paths []string, clipboard bool) tea.Cmd {
	if len(m.images.files)+max(1, len(paths)) > core.MaxChatImages {
		m.images.hint = "每条消息最多 4 张图片"
		return nil
	}
	if !m.composing {
		m.composing = true
		m.input.Focus()
	}
	m.images.reading = true
	m.images.hint = "正在读取图片…"
	return func() tea.Msg {
		if clipboard {
			f, err := readClipboardImage(context.Background())
			return stagedImages{[]pendingImage{f}, err}
		}
		var files []pendingImage
		for _, p := range paths {
			f, err := readPendingImage(p)
			if err != nil {
				return stagedImages{err: err}
			}
			files = append(files, f)
		}
		return stagedImages{files: files}
	}
}

func (d *imageDraft) finish(msg stagedImages) {
	d.reading = false
	if msg.err != nil {
		d.hint = one(msg.err.Error())
		return
	}
	d.hint = ""
	for _, file := range msg.files {
		id := imageHash(file.Data)
		if slices.ContainsFunc(d.files, func(other pendingImage) bool { return imageHash(other.Data) == id }) {
			d.hint = "已选择相同图片"
			continue
		}
		d.files = append(d.files, file)
	}
}

func (m *model) openImages() tea.Cmd {
	d := &m.images
	if d.dir == "" {
		d.dir, _ = os.Getwd()
	}
	fp := filepicker.New()
	fp.CurrentDirectory = d.dir
	fp.AllowedTypes = []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".PNG", ".JPG", ".JPEG", ".GIF", ".WEBP"}
	fp.AutoHeight = false
	fp.ShowPermissions = false
	fp.SetHeight(max(2, m.height-11))
	d.picker = &fp
	d.selected = nil
	d.hint = ""
	return fp.Init()
}

func (m *model) pickImage(msg tea.Msg) tea.Cmd {
	d := &m.images
	fp := d.picker
	k := ""
	if key, ok := msg.(tea.KeyPressMsg); ok {
		k = key.String()
	}
	if k == "esc" || k == "ctrl+o" {
		d.dir = fp.CurrentDirectory
		d.picker = nil
		d.hint = ""
		files := d.selected
		d.selected = nil
		if k == "ctrl+o" && len(files) > 0 {
			return m.addImages(files, false)
		}
		return nil
	}
	if k == "space" || k == " " {
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	}
	fp.Path = ""
	next, cmd := fp.Update(msg)
	d.picker = &next
	if next.Path == "" {
		return cmd
	}
	if ok, path := next.DidSelectFile(msg); ok {
		d.hint = ""
		idx := slices.Index(d.selected, path)
		if idx < 0 {
			if len(d.files)+len(d.selected) >= core.MaxChatImages {
				d.hint = "已达 4 张上限 · Ctrl+O 确认"
				return nil
			}
			d.selected = append(d.selected, path)
		} else if k != "enter" {
			d.selected = slices.Delete(d.selected, idx, idx+1)
		}
		if k == "enter" {
			d.picker = nil
			d.dir = next.CurrentDirectory
			selected := d.selected
			d.selected = nil
			return m.addImages(selected, false)
		}
	} else {
		d.hint = "请选择 PNG、JPEG、GIF 或 WebP 图片"
	}
	return cmd
}

func (d imageDraft) selection(w int) string {
	files := make([]string, 0, len(d.selected))
	for _, f := range d.selected {
		files = append(files, one(filepath.Base(f)))
	}
	header := violet.Render("选择图片") + "   " + subtle.Render(one(d.picker.CurrentDirectory))
	picked := fmt.Sprintf("已选 %d / %d  %s", len(d.files)+len(files), core.MaxChatImages, strings.Join(files, "  "))
	if d.hint != "" {
		picked = d.hint
	}
	return ansi.Truncate(header, w, "…") + "\n" + ansi.Truncate(aqua.Render(picked), w, "…") + "\n\n" + sanitizeANSI(d.picker.View())
}

func (d imageDraft) status() string {
	if d.hint != "" {
		return one(d.hint)
	}
	if len(d.files) == 0 {
		return "Ctrl+O 选图   Ctrl+V 粘图   Enter 发送   Esc 放弃"
	}
	return fmt.Sprintf("图片 %d/4   Ctrl+X 移除   Enter 发送   %s", len(d.files), one(d.files[len(d.files)-1].Name))
}

func (m *model) imageKeys(msg tea.Msg) (tea.Cmd, bool) {
	if m.images.picker != nil {
		return m.pickImage(msg), true
	}
	if m.images.reading {
		return nil, true
	}
	if !m.ready || m.loc.page != chatView || !m.data.chat || !m.data.images || m.title != "" || m.retry != nil {
		return nil, false
	}
	switch v := msg.(type) {
	case tea.PasteMsg:
		if paths := droppedImagePaths(v.Content); len(paths) > 0 {
			return m.addImages(paths, false), true
		}
	case tea.KeyPressMsg:
		m.images.hint = ""
		switch v.String() {
		case "ctrl+o":
			return m.openImages(), true
		case "ctrl+v":
			return m.addImages(nil, true), true
		case "ctrl+x":
			if n := len(m.images.files); n > 0 {
				m.images.files = slices.Delete(m.images.files, n-1, n)
				return nil, true
			}
		case "v":
			if !m.composing {
				return m.openGallery(), true
			}
		case "esc":
			if m.composing {
				m.images.files = nil
			}
		}
	}
	return nil, false
}
