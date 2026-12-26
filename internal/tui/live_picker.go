package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
)

// An explicit empty list belongs to a model that has no selectable levels.
// Only use the provider-wide list if that model did not publish its own.
func (b *executionPickerBase) options() ([]string, string) {
	id := b.model
	if id == "" {
		id = b.agent.Model
	}
	for _, v := range b.catalog.Models {
		if v.ID == id || id == "" && v.Default {
			if v.Efforts != nil {
				if len(v.Efforts) == 0 {
					return nil, "此模型未提供可调强度"
				}
				return v.Efforts, "模型支持"
			}
			break
		}
	}
	if len(b.catalog.Efforts) > 0 {
		return b.catalog.Efforts, "底座通用"
	}
	return nil, "未读到强度"
}

func (b *executionPickerBase) permits(v string) bool {
	if v == "" {
		return true
	}
	opts, _ := b.options()
	return slices.Contains(opts, v) || (len(b.catalog.Models) == 0 && b.retained == v)
}

func (p *executionPickerState) modelGroups(b *executionPickerBase, width int) []*huh.Group {
	hidden := func() bool { return p.mode != executionCustom || p.provider != b.agent.Name }
	const manual = "\x00manual"
	manualID := b.model
	selected := manual
	ids := []huh.Option[string]{huh.NewOption("使用默认模型", "")}
	if b.model == "" {
		selected = ""
	}
	col := 0
	for _, item := range b.catalog.Models {
		col = max(col, ansi.StringWidth(one(item.ID)))
	}
	col = min(col+3, width/2)
	for _, item := range b.catalog.Models {
		if b.model == item.ID {
			selected = item.ID
		}
		label := one(item.ID)
		if b.agent.Name == "qodercli" && item.Label != "" && !strings.EqualFold(item.Label, item.ID) {
			label = one(item.Label) + "  ·  " + label
		}
		if item.Default && (width < 56 || item.Efforts == nil) {
			label += "  ·  CLI 默认"
		}
		if width >= 56 && item.Efforts != nil && ansi.StringWidth(label) < col {
			detail := strings.Join(item.Efforts, "  ")
			if detail == "" {
				detail = "无可调强度"
			}
			label += strings.Repeat(" ", col-ansi.StringWidth(label)) + detail
		}
		ids = append(ids, huh.NewOption(ansi.Truncate(label, max(12, width-3), "…"), item.ID))
	}
	ids = append(ids, huh.NewOption("手动输入模型 ID", manual))

	effort := huh.NewSelect[string]().Validate(func(v string) error {
		if !b.permits(v) {
			return errors.New("此模型未提供该强度")
		}
		b.effort = v
		p.commit(p.mode)
		return nil
	})
	effortPage := huh.NewGroup(effort).Title("自定义配置  ·  推理强度").WithHideFunc(hidden)
	update := func(id string) {
		if b.model != id {
			b.retained = ""
			if len(b.catalog.Models) > 0 {
				b.effort = ""
			}
		}
		b.model = id
		opts, source := b.options()
		choices := []huh.Option[string]{huh.NewOption("继承默认强度", "")}
		for _, v := range opts {
			choices = append(choices, huh.NewOption(one(v), v))
		}
		if b.retained != "" && len(b.catalog.Models) == 0 && !slices.Contains(opts, b.retained) {
			choices = append(choices, huh.NewOption(one(b.retained)+" · 保留原设置", b.retained))
		}
		if !b.permits(b.effort) {
			b.effort = ""
		}
		value := b.effort
		effort.Title("推理强度  ·  " + source).Options(choices...)
		b.effort = value
		effort.Value(&b.effort)
		if id == "" {
			id = "默认模型"
		}
		effortPage.Description(pickerHints(width, [2]string{"底座", one(b.agent.Name)}, [2]string{"模型", one(id)}, [2]string{"范围", p.scope}))
	}
	update(b.model)
	input := huh.NewInput().Title("模型 ID").Key("model-input").Placeholder("留空使用默认模型").Value(&manualID).Validate(func(v string) error {
		v = strings.TrimSpace(v)
		if err := pickerModelError(v); err != nil {
			return err
		}
		update(v)
		p.commit(p.mode)
		return nil
	})
	heading := func() string {
		return pickerHints(width, [2]string{"底座", one(b.agent.Name)}, [2]string{"范围", p.scope})
	}
	if len(b.catalog.Models) == 0 {
		reason := "未读取到模型，可手动输入"
		if b.catalog.Status == "timeout" {
			reason = "读取超时，可手动输入"
		}
		return []*huh.Group{huh.NewGroup(input, effort).
			Title("自定义配置").Description(heading() + "\n" + fieldBlock("模型列表", reason, width)).WithHideFunc(hidden)}
	}
	choose := huh.NewSelect[string]().Title("模型 ID  ·  / 搜索").Key("model-list").
		Options(ids...).Value(&selected).Height(9).
		Validate(func(v string) error {
			if v != manual {
				update(v)
				p.commit(p.mode)
			}
			return nil
		})
	modelPage := huh.NewGroup(choose).Title("自定义配置  ·  模型").
		Description(heading() + "\n" + fieldBlock("实时读取", fmt.Sprintf("%d 个模型 · %s", len(b.catalog.Models), one(b.catalog.Source)), width)).WithHideFunc(hidden)
	manualPage := huh.NewGroup(input).Title("手动输入模型 ID").Description(heading()).WithHideFunc(func() bool { return hidden() || selected != manual })

	return []*huh.Group{modelPage, manualPage, effortPage}
}
