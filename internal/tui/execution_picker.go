package tui

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"alwayson/internal/core"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Execution picker modes. Named profiles and custom overrides are encoded in
// the mode select; unavailable bases are never added to the option list.
const (
	executionFollow        = "follow"
	executionCustom        = "custom"
	executionProfilePrefix = "profile:"
)

type executionPickerState struct {
	x        *core.Execution
	scope    string
	bases    []executionPickerBase
	profiles map[string]core.Profile
	current  core.AgentInfo

	mode     string
	provider string
}

type executionPickerBase struct {
	agent  core.AgentInfo
	model  string
	effort string
}

// executionGroups builds the reusable base/model/effort picker for scope.
// x carries prefilled overrides and receives the final selection. Empty values
// follow the project; unmatched or unavailable bases are never offered.
func executionGroups(scope string, x *core.Execution, agents []core.AgentInfo, profiles map[string]core.Profile, current core.AgentInfo, size ...int) []*huh.Group {
	width := 68
	if len(size) > 0 {
		width = max(22, size[0]-10)
	}
	project := scope == "项目默认"
	label := func(name, detail string) string {
		if detail == "" {
			return one(name)
		}
		if width < 46 {
			return ansi.Truncate(one(name)+" · "+one(detail), width, "…")
		}
		return lipgloss.NewStyle().Width(16).Render(ansi.Truncate(one(name), 15, "…")) + ansi.Truncate(one(detail), width-16, "…")
	}

	if x == nil {
		x = &core.Execution{}
	}
	p := &executionPickerState{
		x:        x,
		scope:    pickerScope(scope),
		profiles: profiles,
		current:  current,
	}
	available := pickerAvailableAgents(agents)
	p.bases = make([]executionPickerBase, 0, len(available))

	// A prefill is reusable only when its base is installed. Other prefill
	// values are treated as stale and not carried onto another base.
	prefillBase := ""
	if x.Provider != "" {
		if pickerHasAgent(available, x.Provider) {
			prefillBase = x.Provider
		}
	} else if x.Model != "" || x.Effort != "" {
		if pickerHasAgent(available, current.Name) {
			prefillBase = current.Name
		}
	}

	initialMode := executionFollow
	if x.Profile != "" {
		if _, ok := profiles[x.Profile]; ok {
			initialMode = executionProfilePrefix + x.Profile
		}
	}
	if initialMode == executionFollow && (x.Provider != "" || x.Model != "" || x.Effort != "") && len(available) > 0 {
		initialMode = executionCustom
	}
	p.mode = initialMode

	provider := prefillBase
	if provider == "" {
		if pickerHasAgent(available, current.Name) {
			provider = current.Name
		} else if len(available) > 0 {
			provider = available[0].Name
		}
	}
	p.provider = provider

	for _, a := range available {
		if a.Name == current.Name && current.Model != "" {
			a.Model = current.Model
			a.Effort = current.Effort
		}
		b := executionPickerBase{agent: a, model: pickerDefaultModel(a)}
		if project && a.Name == current.Name {
			b.effort = current.Effort
		}
		if a.Name == prefillBase {
			b.model = strings.TrimSpace(x.Model)
			b.effort = strings.TrimSpace(x.Effort)
		}
		if b.effort != "" && !slices.Contains(core.EffortLevels(a.Name), b.effort) {
			b.effort = ""
		}
		p.bases = append(p.bases, b)
	}

	followLabel := "跟随项目"
	if project {
		followLabel = "项目基础配置"
		if x.Profile != "" {
			followLabel = "停用当前配置"
		}
	}
	modeOptions := []huh.Option[string]{huh.NewOption(followLabel, executionFollow)}
	original := *x
	if x.Profile != "" && (x.Effort != "" || x.Provider != "" || x.Model != "") {
		p.mode = "keep"
		modeOptions = append(modeOptions, huh.NewOption(label("保留当前", requestedExecution(*x)), "keep"))
	}
	for _, name := range slices.Sorted(maps.Keys(profiles)) {
		if name == "" {
			continue
		}
		profile := profiles[name]
		if profile.Provider != "" && !pickerHasAgent(available, profile.Provider) {
			if p.mode == executionProfilePrefix+name {
				p.mode = executionFollow
			}
			continue
		}
		detail := agentDisplay(core.AgentInfo{Name: profile.Provider, Model: profile.Model, Effort: profile.Effort})
		modeOptions = append(modeOptions, huh.NewOption(label(name, detail), executionProfilePrefix+name))
	}
	if len(p.bases) > 0 {
		modeOptions = append(modeOptions, huh.NewOption(label("自定义", "选择底座、模型和推理强度"), executionCustom))
	}

	modeSelect := huh.NewSelect[string]().
		Title("可用配置").
		Options(modeOptions...).
		Value(&p.mode).
		Validate(func(value string) error {
			switch {
			case value == "keep":
				*x = original
				return nil
			case value == executionFollow:
			case value == executionCustom:
				if len(p.bases) == 0 {
					return errors.New("未找到已安装底座")
				}
			case strings.HasPrefix(value, executionProfilePrefix):
				name := strings.TrimPrefix(value, executionProfilePrefix)
				if name == "" {
					return errors.New("请选择配置方式")
				}
				if _, ok := profiles[name]; !ok {
					return errors.New("配置档案不存在")
				}
			default:
				return errors.New("请选择配置方式")
			}
			p.mode = value
			p.commit(value)
			return nil
		})

	modeGroup := huh.NewGroup(modeSelect).
		Title("执行配置  ·  选择配置方式").
		Description(pickerHints(width,
			[2]string{"范围", p.scope},
			[2]string{"默认", pickerCurrentLabel(current)},
		))

	groups := []*huh.Group{modeGroup}
	if len(p.bases) == 0 {
		return groups
	}

	providerOptions := make([]huh.Option[string], 0, len(p.bases))
	for _, b := range p.bases {
		detail := one(b.agent.Model)
		if detail == "" {
			detail = "CLI 默认"
		}
		if b.agent.Effort != "" {
			detail += " · " + one(b.agent.Effort)
		}
		providerOptions = append(providerOptions, huh.NewOption(label(b.agent.Name, detail), b.agent.Name))
	}
	providerSelect := huh.NewSelect[string]().
		Title("Agent CLI").
		Options(providerOptions...).
		Value(&p.provider).
		Validate(func(value string) error {
			if !pickerHasAgent(available, value) {
				return errors.New("请选择已安装底座")
			}
			p.provider = value
			p.commit(p.mode)
			return nil
		})
	groups = append(groups, huh.NewGroup(providerSelect).
		Title("自定义底座  ·  1 / 2").
		Description(pickerHints(width,
			[2]string{"范围", p.scope},
		)).
		WithHideFunc(func() bool { return p.mode != executionCustom }))

	for i := range p.bases {
		b := &p.bases[i]

		modelInput := huh.NewInput().
			Title("模型 ID").
			Placeholder("留空使用默认模型").
			Value(&b.model).
			Validate(func(value string) error {
				model := strings.TrimSpace(value)
				if err := pickerModelError(model); err != nil {
					return err
				}
				b.model = model
				p.commit(p.mode)
				return nil
			})

		effortOptions := []huh.Option[string]{huh.NewOption("继承默认强度", "")}
		for _, level := range core.EffortLevels(b.agent.Name) {
			effortOptions = append(effortOptions, huh.NewOption(level, level))
		}
		effortSelect := huh.NewSelect[string]().
			Title("推理强度").
			Options(effortOptions...).
			Value(&b.effort).
			Validate(func(value string) error {
				if value != "" && !slices.Contains(core.EffortLevels(b.agent.Name), value) {
					return errors.New("该底座不支持此推理强度")
				}
				b.effort = value
				p.commit(p.mode)
				return nil
			})

		groups = append(groups, huh.NewGroup(modelInput, effortSelect).
			Title("自定义配置  ·  2 / 2").
			Description(pickerHints(width,
				[2]string{"底座", one(b.agent.Name)},
				[2]string{"范围", p.scope},
			)).
			WithHideFunc(func() bool {
				return p.mode != executionCustom || p.provider != b.agent.Name
			}))
	}
	return groups
}

func (p *executionPickerState) commit(mode string) {
	if p.x == nil {
		return
	}
	switch {
	case mode == executionFollow:
		*p.x = core.Execution{}
	case strings.HasPrefix(mode, executionProfilePrefix):
		name := strings.TrimPrefix(mode, executionProfilePrefix)
		if name == "" {
			*p.x = core.Execution{}
			return
		}
		if _, ok := p.profiles[name]; !ok {
			*p.x = core.Execution{}
			return
		}
		*p.x = core.Execution{Profile: name}
	case mode == executionCustom:
		b := p.baseFor(p.provider)
		if b == nil {
			*p.x = core.Execution{}
			return
		}
		model := strings.TrimSpace(b.model)
		if pickerModelError(model) != nil {
			model = ""
		}
		effort := strings.TrimSpace(b.effort)
		if effort != "" && !slices.Contains(core.EffortLevels(b.agent.Name), effort) {
			effort = ""
		}
		*p.x = core.Execution{Provider: b.agent.Name, Model: model, Effort: effort}
	default:
		*p.x = core.Execution{}
	}
}

func (p *executionPickerState) baseFor(name string) *executionPickerBase {
	for i := range p.bases {
		if p.bases[i].agent.Name == name {
			return &p.bases[i]
		}
	}
	return nil
}

func pickerAvailableAgents(agents []core.AgentInfo) []core.AgentInfo {
	seen := map[string]bool{}
	out := make([]core.AgentInfo, 0, len(agents))
	for _, a := range agents {
		if !a.Available || a.Name == "" || seen[a.Name] {
			continue
		}
		seen[a.Name] = true
		out = append(out, a)
	}
	return out
}

func pickerHasAgent(agents []core.AgentInfo, name string) bool {
	if name == "" {
		return false
	}
	for _, a := range agents {
		if a.Name == name {
			return true
		}
	}
	return false
}

func pickerDefaultModel(a core.AgentInfo) string {
	return strings.TrimSpace(a.Model)
}

func pickerModelError(model string) error {
	if !core.ValidModelID(model) {
		return errors.New("请填写有效的模型 ID")
	}
	return nil
}

func pickerScope(scope string) string {
	if s := one(scope); s != "" {
		return s
	}
	return "未指定"
}

func pickerCurrentLabel(a core.AgentInfo) string {
	name := one(a.Name)
	if name == "" {
		return "未设置"
	}
	parts := []string{name}
	if model := one(a.Model); model != "" {
		parts = append(parts, model)
	}
	if effort := one(a.Effort); effort != "" {
		parts = append(parts, effort)
	}
	return strings.Join(parts, " · ")
}

func pickerHints(width int, pairs ...[2]string) string {
	lines := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		lines = append(lines, fieldBlock(pair[0], pair[1], width))
	}
	return strings.Join(lines, "\n")
}
