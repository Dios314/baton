package tui

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

const (
	envNew  = "新增变量"
	envEdit = "编辑变量"
	envBulk = "批量编辑"
	// Bubbles v2 also caps insertions at 10,000 lines independently of
	// MaxHeight. Check before insertion so the tail can never disappear.
	envMaxLines = 10000
)

type envForm struct {
	mode     string
	initial  envEntry
	key      textinput.Model
	area     textarea.Model
	rejected bool
	blurred  bool
}

func (f *envForm) entry() envEntry {
	return envEntry{Key: f.key.Value(), Value: f.area.Value()}
}

func (f *envForm) changed() bool { return f.entry() != f.initial }

func (m *model) startEnvForm(mode string) {
	e := m.env
	f := &envForm{mode: mode, key: textinput.New(), area: textarea.New()}
	switch mode {
	case envEdit:
		f.initial = e.rows[e.cursor]
	case envBulk:
		text, err := formatEnvFile(e.rows)
		if err != nil {
			e.notice = err.Error()
			return
		}
		f.initial.Value = text
	}
	f.key.Prompt, f.key.CharLimit = "", 0
	ks := f.key.Styles()
	ks.Cursor.Blink = false
	f.key.SetStyles(ks)
	f.key.SetValue(f.initial.Key)
	f.area.CharLimit, f.area.MaxHeight, f.area.MaxWidth = 0, envMaxLines, 0
	f.area.Prompt, f.area.ShowLineNumbers = "", mode == envBulk
	as := f.area.Styles()
	as.Cursor.Blink = false
	f.area.SetStyles(as)
	f.area.SetValue(f.initial.Value)
	if f.changed() || !envTextSafe(f.initial.Value) {
		e.notice = "特殊字符或行数超出输入框支持范围，原值已保留"
		return
	}
	if mode == envBulk || mode == envEdit && e.legacy {
		f.area.Focus()
	} else {
		f.key.Focus()
	}
	e.form, e.visible = f, false
	m.resizeEnvironment()
	if mode == envBulk {
		f.area.MoveToBegin()
	}
}

// The textarea folds tabs and carriage returns, removes control characters
// and drops RuneError. Refuse lossy input, even if the field is masked.
func envTextSafe(text string) bool {
	for _, r := range text {
		if r == utf8.RuneError || unicode.IsControl(r) && r != '\n' || unicode.Is(unicode.Bidi_Control, r) {
			return false
		}
	}
	return true
}

func (m *model) editEnvForm(msg tea.Msg, k string) tea.Cmd {
	e, f := m.env, m.env.form
	key := f.key.Focused()
	if k == "ctrl+v" {
		f.rejected = true
		e.notice = "请使用终端的粘贴操作"
		return nil
	}
	if k == "ctrl+o" && f.mode != envBulk {
		e.visible = !e.visible
		return nil
	}
	if k == "ctrl+s" || k == "ctrl+d" && f.mode == envBulk || k == "enter" && f.mode != envBulk && !key {
		if f.rejected {
			return nil
		}
		return m.applyEnvForm(k == "ctrl+s")
	}
	if k == "tab" || k == "shift+tab" || key && k == "enter" {
		if f.mode != envBulk && !(e.legacy && f.mode == envEdit) {
			if key {
				f.key.Blur()
				f.area.Focus()
			} else {
				f.area.Blur()
				f.key.Focus()
			}
		}
		return nil
	}
	var text string
	switch v := msg.(type) {
	case tea.PasteMsg:
		text = v.Content
		if key && isEnvFilePaste(text) {
			m.pasteEnvRows(text)
			return nil
		}
		if f.mode == envBulk {
			text = strings.ReplaceAll(text, "\r\n", "\n")
			msg = tea.PasteMsg{Content: text}
		}
	case tea.KeyPressMsg:
		text = v.Text
		if !key && (k == "ctrl+j" || k == "enter" || k == "ctrl+m") {
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
			text = "\n"
		}
	}
	if !envTextSafe(text) || key && strings.ContainsAny(text, "=\n") ||
		!key && f.area.LineCount()+strings.Count(text, "\n") > envMaxLines {
		f.rejected = true
		e.notice = "输入无法原样保留，已拒绝，请重新输入"
		return nil
	}
	// Only an actual edit clears a rejection, even for Delete or Ctrl+U.
	checkChange := f.rejected || e.notice != ""
	var before envEntry
	if checkChange {
		before = f.entry()
	}
	switch {
	case k == "ctrl+u" && key:
		f.key.Reset()
	case k == "ctrl+u":
		f.area.Reset()
	case key:
		f.key, _ = f.key.Update(msg)
	default:
		f.area, _ = f.area.Update(msg)
	}
	if checkChange && before != f.entry() {
		e.notice, f.rejected = "", false
	}
	return nil
}

// Only a blank new form can import assignments from the key field. The value
// field always inserts literal text, including '=' and newlines.
func (m *model) pasteEnvRows(text string) {
	e, f := m.env, m.env.form
	f.rejected = true
	if f.mode != envNew || f.changed() {
		e.notice = "请在空白新增表单中粘贴赋值"
		return
	}
	rows, err := parseEnvFile(text)
	switch {
	case err != nil:
		e.notice = err.Error()
	case len(rows) == 0:
		e.notice = "未找到可导入的变量"
	case !e.legacy:
		e.stage(rows)
	case len(rows) != 1:
		e.notice = envUpgrade
	case !envTextSafe(rows[0].Value) || strings.Count(rows[0].Value, "\n") >= envMaxLines:
		e.notice = "该值无法原样填入，请重新输入"
	default:
		f.key.SetValue(rows[0].Key)
		f.area.SetValue(rows[0].Value)
		f.key.Blur()
		f.area.Focus()
		f.rejected, e.notice = false, ""
	}
}

func (m *model) applyEnvForm(save bool) tea.Cmd {
	e, f := m.env, m.env.form
	row := f.entry()
	rows := []envEntry{row}
	switch {
	case f.mode == envBulk:
		var err error
		rows, err = parseEnvFile(row.Value)
		if err != nil {
			e.notice = err.Error()
			return nil
		}
	case row == (envEntry{}):
		e.form, e.notice, e.visible = nil, "", false
		if save && !e.legacy {
			return m.saveEnvDraft()
		}
		return nil
	case e.legacy:
		if err := validateEnvRows(rows); err != nil {
			e.notice = err.Error()
			return nil
		}
		if f.mode == envNew && slices.Contains(e.rows, envEntry{Key: row.Key}) {
			e.notice = "键名已存在，请返回列表并按 Enter 替换"
			return nil
		}
		if f.mode == envEdit && row.Value == "" {
			e.confirm = envEmpty
			return nil
		}
		return m.writeEnvironment("env.set", row.Key, row.Value)
	}
	if e.stage(rows) && save {
		return m.saveEnvDraft()
	}
	return nil
}

// Replace one row, append new rows, or replace the entire draft. Never mutate
// the current slice until the complete candidate (including duplicates) passes.
func (e *environment) stage(rows []envEntry) bool {
	pos := 0
	switch e.form.mode {
	case envEdit:
		pos = e.cursor
		rows = slices.Replace(slices.Clone(e.rows), pos, pos+1, rows...)
	case envNew:
		pos = len(e.rows)
		rows = slices.Concat(e.rows, rows)
	}
	if err := validateEnvRows(rows); err != nil {
		e.notice = err.Error()
		return false
	}
	e.rows, e.cursor, e.form, e.visible, e.notice = rows, pos, nil, false, ""
	return true
}
