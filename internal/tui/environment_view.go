package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/table"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	envMask    = "••••••••"
	envUpgrade = "当前服务支持单条编辑 · 升级后可查看值和批量编辑"
)

func envValueWidth(w int) int { return w - min(40, (w-10)/2) - 10 }

// Long values need a scrollable view. Discard the viewport as soon as the
// operator masks the value or moves away from it.
func (m *model) resizeEnvironment() {
	e := m.env
	w := max(32, m.width-4)
	h := m.height - 4
	if m.height >= 17 {
		h -= 2
	}
	e.preview = nil
	if f := e.form; f != nil {
		h -= len(e.envHints(w)) + 1
		if f.mode != envBulk {
			w -= labelWidth + labelGap
			h--
			f.key.SetWidth(w - 1)
			f.key.SetCursor(f.key.Position())
		}
		f.area.SetWidth(w)
		f.area.SetHeight(max(1, h))
	} else if e.visible {
		row := e.rows[e.cursor]
		value := strconv.Quote(row.Value)
		if ansi.StringWidth(value) > envValueWidth(w) {
			v := viewport.New(viewport.WithWidth(w), viewport.WithHeight(max(1, h-2)))
			v.SetContent(fieldBlock("选中键", row.Key, w) + "\n" + fieldBlock("项目值", value, w))
			e.preview = &v
		}
	}
}

func environmentHelp(mode envCapability) string {
	text := "首页按 e 打开项目环境变量\n"
	if mode == envLegacy {
		return text + envUpgrade + "\n↑↓ 选择，Enter 替换（不读旧值）\nn 新增，d 确认删除\nr 刷新，Esc 返回"
	}
	return text + "Enter 解锁，↑↓ 选择，v 单项显隐\nn 新增，Enter 编辑，d 删除\n新增空表粘贴 .env，b 批量明文\ns 或 Ctrl+S 保存项目草稿\nr 刷新，Esc 返回"
}

func (m *model) environmentView(w, h int) tea.View {
	e := m.env
	state := "已锁定"
	switch {
	case e.dirty() || e.form != nil && e.form.changed():
		state = "未保存"
	case e.legacy:
		state = "单条编辑"
	case e.unlocked:
		state = "已解锁"
	}
	count := fmt.Sprintf("%s · %d 项", state, len(e.rows))
	if w >= 56 && e.Revision > 0 {
		count += fmt.Sprintf(" · 版本 %d", e.Revision)
	}
	title := one(m.data.status.Title)
	if title == "" {
		title = e.project
	} else if title != e.project {
		title = pair(title, subtle.Render(e.project), w-labelWidth-labelGap)
	}
	profile := "未启用"
	if e.Active != "" {
		profile = gold.Render("同名覆盖") + " · " + e.Active
		if e.legacy && e.ProfileKeys == nil {
			profile = e.Active + subtle.Render(" · 同名变量以配置档案为准")
		}
		if len(e.ProfileKeys) != 0 {
			profile += subtle.Render(" · " + strings.Join(e.ProfileKeys, "、"))
		}
	}
	scope := "项目层 · 下次运行生效"
	if w >= 54 {
		scope = "仅改项目层 · 空闲时保存，下次运行生效"
	}
	head := []string{
		pair(violet.Render("▌ 项目环境变量"), aqua.Render(count), w),
		fieldRow("项目", strong.Render(title)),
		fieldRow("生效", scope),
		fieldRow("Profile", profile),
	}
	foot := e.envHints(w)
	if h >= 17 {
		rule := line.Render(strings.Repeat("─", w))
		head = append(head, rule)
		foot = append([]string{rule}, foot...)
	}
	room := h - len(head) - len(foot)
	body := e.envBody(w, room)
	for i, s := range head {
		head[i] = ansi.Truncate(s, w, "…")
	}
	for i, s := range foot {
		foot[i] = ansi.Truncate(s, w, "…")
	}
	all := append(head, block(body, w, room))
	all = append(all, foot...)
	v := tea.NewView(lipgloss.NewStyle().Padding(0, 2).Render(strings.Join(all, "\n")))
	v.AltScreen = true
	v.ReportFocus = e.visible || e.form != nil && e.form.mode == envBulk
	return v
}

func (e *environment) envBody(w, h int) string {
	switch {
	case e.pending != "":
		return aqua.Render(e.pending)
	case e.confirm != "":
		text := gold.Render(ansi.Hardwrap(e.confirm, w, true))
		if e.confirm == envDelete || e.confirm == envEmpty {
			text += "\n" + fieldBlock("键名", e.rows[e.cursor].Key, w)
			if e.legacy {
				text += "\n确认后立即提交"
			}
		}
		return text
	case e.help:
		mode := envEditor
		if e.legacy {
			mode = envLegacy
		}
		return environmentHelp(mode)
	case e.form != nil:
		return e.form.view(e, w)
	case e.preview != nil:
		return e.preview.View()
	case e.Revision == 0:
		return subtle.Render("暂无键名数据")
	case len(e.rows) == 0:
		return subtle.Render("项目尚未设置环境变量")
	}
	return e.envTable(w, h)
}

func (e *environment) envTable(w, h int) string {
	// Keep the full selected key accessible even on the shortest terminal.
	keyWidth := w - 8
	if e.unlocked {
		keyWidth = w - envValueWidth(w) - 10
	}
	cur := e.rows[e.cursor]
	var detail string
	if ansi.StringWidth(cur.Key) > keyWidth-2 {
		detail = fieldBlock("选中键", cur.Key, w)
		h -= lipgloss.Height(detail)
	}
	if h < 2 {
		return detail
	}
	columns := []table.Column{{Title: "  项目键名", Width: keyWidth}}
	if e.unlocked {
		columns = append(columns, table.Column{Title: "项目值", Width: envValueWidth(w)})
	}
	columns = append(columns, table.Column{Title: "状态", Width: 6})
	start := max(0, e.cursor-h+2)
	var rows []table.Row
	for i := start; i < min(len(e.rows), start+h-1); i++ {
		entry := e.rows[i]
		mark := "  "
		if i == e.cursor {
			mark = "› "
		}
		row := table.Row{mark + entry.Key}
		if e.unlocked {
			value := envMask
			if i == e.cursor && e.visible {
				value = strconv.Quote(entry.Value)
			}
			row = append(row, value)
		}
		source := "项目"
		if slices.Contains(e.ProfileKeys, entry.Key) {
			source = "被覆盖"
		} else if e.ProfileKeys == nil && e.Active != "" {
			source = "已配置"
		}
		rows = append(rows, append(row, source))
	}
	styles := table.DefaultStyles()
	styles.Cell = lipgloss.NewStyle().PaddingRight(1)
	styles.Header, styles.Selected = subtle.PaddingRight(1), active
	t := table.New(table.WithStyles(styles), table.WithColumns(columns), table.WithRows(rows), table.WithWidth(w), table.WithHeight(h))
	t.SetCursor(e.cursor - start)
	if detail != "" {
		return t.View() + "\n" + detail
	}
	return t.View()
}

func (f *envForm) view(e *environment, w int) string {
	if f.blurred {
		return subtle.Render("批量内容已隐藏")
	}
	if f.mode == envBulk {
		return gold.Render("明文 .env · 留空将清空项目变量") + "\n" + f.area.View()
	}
	title := f.mode
	if e.legacy && f.mode == envEdit {
		title = "替换单个值 · 未读取旧值"
	} else if f.mode == envNew && !e.legacy {
		title += " · 空表键框可粘贴 .env"
	}
	label := func(name string, focused bool) string {
		if focused {
			return aqua.Render("› " + name)
		}
		return subtle.Render("  " + name)
	}
	key := f.key.View()
	if e.legacy && f.mode == envEdit {
		key = ansi.Truncate(f.initial.Key, w-labelWidth-labelGap, "…")
	}
	value := envMask
	if e.visible {
		value = strings.ReplaceAll(f.area.View(), "\n", "\n"+fieldRow("", ""))
	} else if f.area.Value() == "" && (f.mode == envNew || e.legacy || f.initial.Value != "") {
		value = subtle.Render("空值")
	}
	return violet.Render(title) + "\n" + fieldRow(label("键名", f.key.Focused()), key) + "\n" + fieldRow(label("值", f.area.Focused()), value)
}

func (e *environment) envHints(w int) []string {
	switch {
	case e.pending == envSaving:
		return []string{"请等待保存回执"}
	case e.pending != "":
		return []string{"Esc 返回"}
	case e.confirm != "":
		return []string{aqua.Render("y 确认") + "   n / Esc 取消"}
	case e.help:
		return []string{"Esc 返回变量列表"}
	case e.preview != nil:
		return []string{"PgUp/PgDn 翻页   v 隐藏", "↑↓ 选择其他变量   Esc 返回"}
	}
	var out []string
	switch {
	case e.form != nil && e.form.mode == envBulk:
		out = []string{"Ctrl+D 应用草稿   Ctrl+S 保存", "Enter换行 Ctrl+U清空 Esc返回"}
	case e.form != nil:
		action := "入草稿"
		if e.legacy {
			action = "保存"
		}
		if e.form.key.Focused() {
			action = "下一项"
		}
		out = []string{"Enter " + action + " Ctrl+S保存 Esc返回", "Ctrl+O 显隐  Ctrl+U 清空", "Tab 切换  Ctrl+J 换行"}
		if e.legacy && e.form.mode == envEdit {
			out[2] = "Ctrl+J 换行"
		}
	case e.Revision == 0:
		out = []string{"r 刷新  Esc 返回"}
	case e.legacy:
		out = []string{gold.Render(envUpgrade), "↑↓ 选择  Enter 替换  n 新增  d 删除", "r 刷新  Esc 返回  ? 帮助"}
	case !e.unlocked:
		out = []string{aqua.Render("Enter 解锁并读取项目值") + "  ↑↓选择", "r 刷新  Esc 返回  ? 帮助"}
	default:
		out = []string{"↑↓选择 Enter编辑 n新增 d删除", "v 单项显隐  b 批量(明文)", aqua.Render("s/Ctrl+S 保存") + "  r刷新 Esc返回 ?"}
	}
	if w >= 66 && len(out) >= 2 && ansi.StringWidth(out[0])+ansi.StringWidth(out[1])+4 <= w {
		out = append([]string{out[0] + "    " + out[1]}, out[2:]...)
	}
	if e.uncertain {
		out = append([]string{gold.Render("结果未知，请先刷新核实")}, out...)
	} else if e.notice != "" && (e.notice != envUpgrade || e.form != nil) {
		out = append([]string{gold.Render(one(e.notice))}, out...)
	} else if w >= 60 && e.form != nil {
		out = append([]string{subtle.Render("敏感值使用 ${secret.NAME}，不会展开宿主密钥")}, out...)
	}
	return out
}
