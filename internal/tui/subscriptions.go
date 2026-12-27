package tui

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

const subscriptionHelp = `订阅 · 唤醒页
  b 新建文件、信号或脚本检查订阅，发送到已有 Chat
  once 单次，repeat 每个新事件或结果，edge 仅条件从假变真
  选中重复订阅后，p 暂停或恢复并复核，P 打开项目列表
  暂停会撤回未领取的唤醒，已消费回执保留`

func repeating(r core.WakeupSpec) bool {
	return r.Mode == "repeat" || r.Mode == "edge"
}

func (m *model) subscriptionSelected() bool {
	i := m.grid.Cursor()
	return m.loc.page == timers && m.data.hasSubscriptions && i >= 0 && i < len(m.data.wakeups) && repeating(m.data.wakeups[i].WakeupSpec)
}

// A health refresh can finish while a dialog is open or before a retry.
func subscriptionWrite(op action) bool {
	var spec core.WakeupSpec
	switch v := op.body.(type) {
	case core.WakeupSpec:
		spec = v
	case wakeupUpdate:
		spec = v.WakeupSpec
	case wakeupRevision:
		return strings.HasSuffix(op.path, "/pause") || strings.HasSuffix(op.path, "/resume")
	}
	t := spec.Trigger
	return repeating(spec) || t.Event == "signal" || t.Event == "file.changed" || t.Event == "file.deleted" ||
		t.Condition != nil && (t.Condition.Type == "file" || t.Condition.Type == "check")
}

func subscriptionMode(r core.Wakeup) string {
	if repeating(r.WakeupSpec) {
		return r.Mode + " " + subscriptionCount(r)
	}
	if r.Mode == "" {
		return "once"
	}
	return one(r.Mode)
}

func subscriptionCount(r core.Wakeup) string {
	limit := r.MaxFires
	if limit == 0 {
		limit = 100
	}
	return fmt.Sprintf("%d/%d", r.Fires, limit)
}

func subscriptionSeconds(s string, interval bool) (int64, error) {
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if interval && (err != nil || d%time.Second != 0 || d < 5*time.Second || d > 24*time.Hour) {
		return 0, errors.New("检查间隔应为 5s 到 24h 的整秒时长")
	}
	if err != nil || d%time.Second != 0 || d < 0 {
		return 0, errors.New("冷却时间请填非负整秒时长，如 0s、5m")
	}
	return int64(d / time.Second), nil
}

func (m *model) newSubscription() tea.Cmd {
	thread := m.wakeThread
	if thread == "" {
		thread = m.chatLoc().thread
	}
	var key, instruction, path, source, signalType, script string
	kind, event, fileState, match := "event", "file.changed", "exists", "current"
	interval, cooldown, maxFires, expiry := "60s", "0s", "100", "24h"
	eventMode, conditionMode, timeout := "once", "once", "end"
	conditional := func() bool { return kind == "file" || kind == "check" }
	mode := func() string {
		if conditional() {
			return conditionMode
		}
		return eventMode
	}
	pathField := func() *huh.Input {
		return field("受管文件路径", &path).Placeholder("artifacts/report.json").Validate(func(s string) error {
			if !core.ValidPath(s) {
				return errors.New("请填受管路径，如 artifacts/report.json")
			}
			return nil
		})
	}
	modes := []huh.Option[string]{huh.NewOption("once · 单次", "once"), huh.NewOption("repeat · 新事件或结果", "repeat")}
	groups := []*huh.Group{
		huh.NewGroup(
			huh.NewSelect[string]().Title("新建 Chat 订阅").Options(
				huh.NewOption("文件事件 · on file", "event"),
				huh.NewOption("文件状态 · until file", "file"),
				huh.NewOption("外部信号 · signal", "signal"),
				huh.NewOption("脚本检查 · check", "check"),
			).Value(&kind),
		),
		huh.NewGroup(pathField(),
			huh.NewSelect[string]().Title("文件事件").Options(
				huh.NewOption("内容变化", "file.changed"), huh.NewOption("删除", "file.deleted"),
			).Value(&event),
		).WithHideFunc(func() bool { return kind != "event" }),
		huh.NewGroup(pathField(),
			huh.NewSelect[string]().Title("文件状态").Options(
				huh.NewOption("存在", "exists"), huh.NewOption("内容变化", "changed"), huh.NewOption("已删除", "deleted"),
			).Value(&fileState),
			huh.NewSelect[string]().Title("匹配时机").Options(huh.NewOption("当前或之后", "current"), huh.NewOption("仅下次", "next")).Value(&match),
		).WithHideFunc(func() bool { return kind != "file" }),
		huh.NewGroup(
			field("信号来源", &source).Placeholder("ci").Validate(validID),
			field("信号类型", &signalType).Placeholder("build.completed").Validate(validID),
		).WithHideFunc(func() bool { return kind != "signal" }),
		huh.NewGroup(
			field("检查脚本 ID", &script).Description("已发布且关闭自动修复的 Bash").Validate(validID),
			field("间隔（5s 至 24h）", &interval).Validate(func(s string) error {
				_, err := subscriptionSeconds(s, true)
				return err
			}),
		).WithHideFunc(func() bool { return kind != "check" }),
		huh.NewGroup(huh.NewSelect[string]().Title("事件模式").Options(modes...).Value(&eventMode)).WithHideFunc(conditional),
		huh.NewGroup(huh.NewSelect[string]().Title("条件模式").Options(append(modes, huh.NewOption("edge · 从假变真", "edge"))...).Value(&conditionMode)).WithHideFunc(func() bool { return !conditional() }),
		huh.NewGroup(
			field("冷却时间（如 5m）", &cooldown).Validate(func(s string) error {
				_, err := subscriptionSeconds(s, false)
				return err
			}),
			field("触发上限（1–1000）", &maxFires).Validate(func(s string) error {
				n, err := strconv.Atoi(s)
				if err != nil || n < 1 || n > 1000 {
					return errors.New("请填 1 到 1000 的整数")
				}
				return nil
			}),
		).WithHideFunc(func() bool { return mode() == "once" }),
		huh.NewGroup(
			field("规则 key", &key).Validate(validID),
			field("已有 Chat 线程 ID", &thread).Validate(validID),
			field("唤醒指令", &instruction),
			wakeupExpiryField(&expiry),
			huh.NewSelect[string]().Title("超时处理").Options(huh.NewOption("结束", "end"), huh.NewOption("唤醒并汇报", "wake")).Value(&timeout),
		),
	}
	return m.dialog(groups, func() tea.Cmd {
		seconds, at, err := parseWakeupExpiry(expiry)
		if err != nil {
			m.notice = err.Error()
			return nil
		}
		spec := core.WakeupSpec{
			Key: key, Thread: thread, Target: core.WakeupTarget{Kind: "chat"}, Mode: mode(),
			Instruction: strings.TrimSpace(instruction), ExpiresIn: seconds, ExpiresAt: at, OnTimeout: timeout,
		}
		if repeating(spec) {
			spec.MaxFires, _ = strconv.Atoi(maxFires)
			spec.Cooldown, _ = subscriptionSeconds(cooldown, false)
		}
		switch kind {
		case "event":
			spec.Trigger = core.WakeupTrigger{Kind: "on", Event: event, Path: path}
		case "file":
			spec.Trigger = core.WakeupTrigger{Kind: "until", Match: match, Condition: &core.WakeupCondition{Type: "file", Path: path, All: fileState}}
		case "signal":
			spec.Trigger = core.WakeupTrigger{Kind: "on", Event: "signal", Source: source, SignalType: signalType}
		case "check":
			every, _ := subscriptionSeconds(interval, true)
			spec.Trigger = core.WakeupTrigger{Kind: "until", Condition: &core.WakeupCondition{Type: "check", CheckID: script, Interval: every}}
		}
		return m.confirm(fmt.Sprintf("创建 %s 订阅？可能立即唤醒\n%s → #%s", spec.Mode, one(key), one(thread)), func() tea.Cmd {
			return m.post("wakeups", spec, m.loc, "已创建订阅")
		})
	})
}
