package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"alwayson/internal/core"
	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
)

const wakeupHelp = `3 唤醒
  Chat 按 w 查看本线程跟进，f 返回全部
  n 新增定时   w 任务完成后跟进
  Enter 解释条件   v 回执历史
  ! 立即复核（可能启动运行）
  e 调整截止时间   x 取消选中项`

// Timer IDs cannot contain a colon. Preserve the selection even when a rule
// and a legacy timer have identical keys or the list changes on a poll.
func wakeupRowKey(key string) string { return "w:" + key }

func wakeupSource(r core.Wakeup) string {
	if r.SourceRunID != "" {
		return r.SourceRunID
	}
	if r.Thread != "" {
		return "#" + r.Thread
	}
	return r.SourceEventID
}

func wakeupTarget(r core.Wakeup) string {
	switch r.Target.Kind {
	case "chat":
		return "Chat #" + r.Thread
	case "task":
		return "任务 " + r.Target.TaskID
	case "script":
		return "脚本 " + r.Target.ScriptID
	}
	return r.Target.Kind
}

func wakeupCondition(t core.WakeupTrigger) string {
	switch t.Kind {
	case "at":
		if t.At != nil {
			return "定时 " + t.At.Local().Format(time.DateTime)
		}
		return fmt.Sprintf("%d 秒后", t.After)
	case "on":
		switch t.Event {
		case "file.changed", "file.deleted":
			return t.Event + " " + t.Path
		case "signal":
			return "signal " + t.Source + " " + t.SignalType
		}
		return strings.TrimSpace(t.Event + " " + t.TaskID + t.ScriptID)
	case "until":
		if c := t.Condition; c != nil {
			text := strings.Join(c.IDs, ", ") + " 全部" + state(c.All)
			switch c.Type {
			case "file":
				text = "file " + c.All + " " + c.Path
			case "check":
				text = fmt.Sprintf("check %s · 每 %d 秒", c.CheckID, c.Interval)
			case "script_event":
				text = "脚本事件 " + c.EventID + " 终态"
			}
			if c.WakeOnBlocked {
				text += "（阻塞或取消也唤醒）"
			}
			if t.Match == "next" {
				text = "下次 " + text
			}
			return text
		}
	}
	return t.Kind
}

func wakeupDeadline(r core.Wakeup) *time.Time {
	if r.Deadline != nil {
		return r.Deadline
	}
	return r.ExpiresAt
}

func wakeupTime(r core.Wakeup) string {
	if d := wakeupDeadline(r); d != nil {
		return stamp(*d)
	}
	if r.Trigger.At != nil {
		return stamp(*r.Trigger.At)
	}
	if r.DueMS > 0 {
		return stamp(time.UnixMilli(r.DueMS))
	}
	return "—"
}

// Reserve space for a mode/count column only when the original table
// still fits. Compact tables show the selected route and condition below.
const modeColumnWidth = 16

func (s snapshot) wakeupTableWidth(w int) int {
	if s.hasSubscriptions && w >= 32+modeColumnWidth+2 {
		return w - modeColumnWidth - 2
	}
	return w
}

func wakeupColumns(w int) []table.Column {
	// Each visible column uses two padding cells.
	if w < 72 {
		return []table.Column{{Title: "规则/定时", Width: w - 23}, {Title: "状态", Width: 6}, {Title: "截止 / 时间", Width: 11}}
	}
	extra := w - 72
	return []table.Column{
		{Title: "规则 / 定时", Width: 12 + extra/4}, {Title: "来源", Width: 10 + extra/4},
		{Title: "条件", Width: 11 + extra - 3*(extra/4)}, {Title: "去向", Width: 10 + extra/4},
		{Title: "状态", Width: 6}, {Title: "截止 / 时间", Width: 11},
	}
}

func wakeupRow(w int, key, source, condition, target, status, at string) table.Row {
	if w < 72 {
		return table.Row{one(key), state(status), at}
	}
	return table.Row{one(key), one(source), one(condition), one(target), state(status), at}
}

type wakeupRevision struct {
	Revision int64 `json:"revision"`
}
type wakeupUpdate struct {
	core.WakeupSpec
	wakeupRevision
}

type wakeupOpened struct {
	key         string
	history     bool
	explanation core.WakeupExplanation
	receipts    []core.WakeupReceipt
	err         error
}

func (m *model) openWakeup(key string, history bool) tea.Cmd {
	m.busy = true
	m.generation++
	m.loading = false
	api, path := m.api, m.loc.path("wakeups/"+url.PathEscape(key))
	return func() tea.Msg {
		msg := wakeupOpened{key: key, history: history}
		if history {
			msg.err = api.do(context.Background(), "GET", path+"/receipts", nil, &msg.receipts)
		} else {
			msg.err = api.do(context.Background(), "GET", path+"/explain", nil, &msg.explanation)
			if msg.err == nil && msg.explanation.Rule.Key != key {
				msg.err = errors.New("唤醒规则不匹配，请刷新")
			}
		}
		return msg
	}
}

func (m *model) wakeupKey(key string) tea.Cmd {
	i := m.grid.Cursor()
	if !m.data.hasWakeups || i < 0 || i >= len(m.data.wakeups) {
		return nil
	}
	r := m.data.wakeups[i]
	if key == "enter" || key == "v" {
		return m.openWakeup(r.Key, key == "v")
	}
	paused := r.State == "paused" && m.subscriptionSelected()
	allowed := r.State == "armed" || (paused && key != "!") || (r.State == "fired" && key == "x")
	if r.Revision < 1 || !allowed {
		m.notice = "当前状态不支持此操作"
		return nil
	}
	var op, prompt, note string
	switch key {
	case "p":
		if !m.subscriptionSelected() {
			return nil
		}
		if paused {
			op, prompt, note = "resume", "恢复并复核？可能立即唤醒", "已恢复订阅并请求复核"
		} else {
			op, prompt, note = "pause", "暂停订阅？将撤回未领取的唤醒", "已暂停订阅"
		}
	case "e":
		if r.Target.Kind == "task" {
			m.notice = "任务等待不可改期，按 x 取消并阻塞原任务"
			return nil
		}
		if r.Trigger.Kind == "at" && wakeupDeadline(r) == nil {
			m.notice = "定时唤醒没有截止时间"
			return nil
		}
		return m.editWakeup(r)
	case "!":
		op, prompt, note = "check", "立即复核？可能启动运行", "已复核条件"
	case "x":
		op, prompt, note = "cancel", "取消唤醒？", "已请求取消唤醒"
		if r.Target.Kind == "task" {
			prompt = "取消等待？可能阻塞原任务"
		}
	default:
		return nil
	}
	return m.confirm(fmt.Sprintf("%s\n%s · v%d", prompt, one(r.Key), r.Revision), func() tea.Cmd {
		return m.post("wakeups/"+url.PathEscape(r.Key)+"/"+op, wakeupRevision{r.Revision}, m.loc, note)
	})
}

func wakeupDetail(e core.WakeupExplanation, width int) string {
	r := e.Rule
	var lines []string
	add := func(label, value string) {
		if value != "" {
			lines = append(lines, fieldBlock(label, value, width))
		}
	}
	add("规则", fmt.Sprintf("%s · v%d", r.Key, r.Revision))
	add("状态", state(r.State))
	add("模式", r.Mode)
	if repeating(r.WakeupSpec) {
		add("触发次数", subscriptionCount(r))
		add("冷却时间", fmt.Sprintf("%d 秒", r.Cooldown))
	}
	if r.LastFired != nil {
		add("上次触发", r.LastFired.Local().Format(time.RFC3339))
	}
	add("条件", wakeupCondition(r.Trigger))
	met := "未满足"
	if r.CheckState == "unknown" {
		met = "未知"
	} else if e.Met {
		met = "已满足"
	}
	add("复核", met)
	add("说明", e.Detail)
	if r.CheckVersion > 0 {
		add("检查版本", fmt.Sprintf("v%d", r.CheckVersion))
	}
	add("检查状态", r.CheckState)
	add("检查摘要", r.CheckSummary)
	add("结果指纹", r.CheckFingerprint)
	if r.CheckFailures > 0 {
		add("失败次数", fmt.Sprint(r.CheckFailures))
	}
	if r.CheckedAt != nil {
		add("上次检查", r.CheckedAt.Local().Format(time.RFC3339))
	}
	if r.CheckDueMS > 0 && r.State == "armed" {
		add("下次检查", time.UnixMilli(r.CheckDueMS).Local().Format(time.RFC3339))
	}
	add("触发链", strings.Join(r.Lineage, " → "))
	add("最近错误", r.LastError)
	add("去向", wakeupTarget(r))
	if d := wakeupDeadline(r); d != nil {
		add("截止时间", d.Local().Format(time.RFC3339))
	}
	if r.DueMS > 0 && r.State == "armed" {
		add("下次复核", time.UnixMilli(r.DueMS).Local().Format(time.RFC3339))
	}
	add("超时处理", r.OnTimeout)
	add("指令", r.Instruction)
	add("来源线程", r.Thread)
	add("来源运行", r.SourceRunID)
	add("来源事件", r.SourceEventID)
	add("回执", r.ReceiptID)
	if len(e.Observed) > 0 {
		add("观察证据", wakeupEvidence(e.Observed))
	}
	return strings.Join(lines, "\n")
}

func wakeupEvidence(v map[string]any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func wakeupHistory(receipts []core.WakeupReceipt, width int) string {
	if len(receipts) == 0 {
		return "暂无唤醒回执"
	}
	var lines []string
	for _, r := range receipts {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		add := func(label, value string) {
			if value != "" {
				lines = append(lines, fieldBlock(label, value, width))
			}
		}
		add("回执", fmt.Sprintf("%s · v%d", r.ID, r.Revision))
		if r.Sequence > 0 {
			add("触发序号", fmt.Sprint(r.Sequence))
		}
		add("主回执", r.LeaderID)
		add("触发链", strings.Join(r.Lineage, " → "))
		add("触发键", r.TriggerKey)
		add("状态", r.State)
		add("触发原因", r.Reason)
		add("观察时间", r.At.Local().Format(time.RFC3339))
		add("来源事件", r.SourceEventID)
		add("目标事件", r.EventID)
		add("任务", r.TaskID)
		add("关联运行", r.RunID)
		if r.ProcessedAt != nil {
			add("处理时间", r.ProcessedAt.Local().Format(time.RFC3339))
		}
		add("指令", r.Instruction)
		if len(r.Observed) > 0 {
			add("观察证据", wakeupEvidence(r.Observed))
		}
	}
	return strings.Join(lines, "\n")
}

// A merged event already includes its leader in wakeups. Wrap the legacy
// single receipt so that the two formats render in exactly the same way.
func wakeupChat(payload map[string]any, width int) string {
	raw := payload["wakeups"]
	if raw == nil {
		raw = []any{payload["wakeup"]}
	}
	var receipts []core.WakeupReceipt
	data, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(data, &receipts) != nil {
		return ""
	}
	var blocks []string
	for _, r := range receipts {
		if r.Key == "" {
			continue
		}
		key := r.Key
		if r.Sequence > 0 {
			key += fmt.Sprintf(" · #%d", r.Sequence)
		}
		blocks = append(blocks, fieldBlock("规则", key, width),
			fieldBlock("触发原因", r.Reason, width), fieldBlock("指令", r.Instruction, width))
	}
	return strings.Join(blocks, "\n")
}
