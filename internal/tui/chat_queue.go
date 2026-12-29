package tui

import (
	"fmt"
	"slices"
	"strings"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) currentChatThread() bool {
	return m.ready && m.loc.page == chatView && m.data.chat &&
		(m.data.thread.ID == "" || m.data.thread.ID == m.loc.thread) &&
		(m.data.status.ID == "" || m.data.status.ID == m.loc.project)
}

func (m *model) activeChatRun() string {
	if m.currentChatThread() {
		return m.data.thread.ActiveChatRunID
	}
	return ""
}

// ChatQueue is in delivery order and may extend beyond the recent Events
// window. Never offer an action for a message already claimed in that window.
func (m *model) chatQueue() []core.Entry {
	t := m.data.thread
	if !m.currentChatThread() || len(t.ChatQueue) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	for _, e := range t.Events {
		if e.State != "pending" {
			seen[e.ID] = true
		}
	}
	var queue []core.Entry
	for _, e := range t.ChatQueue {
		if e.ID == "" || seen[e.ID] || e.State != "pending" || e.Source != "chat" || e.Type != "user.message" ||
			e.Thread != m.loc.thread || e.ProjectID != "" && e.ProjectID != m.loc.project ||
			e.TaskID != "" || e.WorkID != "" || e.ScriptID != "" {
			continue
		}
		seen[e.ID] = true
		queue = append(queue, e)
	}
	return queue
}

func queueLine(e core.Entry, run string, width int) string {
	status := "排队中"
	if run != "" && e.SteerRun == run {
		status = "等待插话"
	}
	text, _ := e.Payload["text"].(string)
	if len(e.Images) > 0 {
		text = fmt.Sprintf("[图片 ×%d] %s", len(e.Images), text)
	}
	return ansi.Truncate(fieldRow(status, one(text)), width, "…")
}

func renderChatQueue(queue []core.Entry, run string, width int) string {
	lines := []string{gold.Render(fmt.Sprintf("▌ 排队消息 · %d", len(queue)))}
	for _, e := range queue {
		lines = append(lines, "  "+queueLine(e, run, width-2))
	}
	return strings.Join(lines, "\n")
}

type chatQueueRequest struct {
	Thread  string `json:"thread_id"`
	EventID string `json:"event_id"`
	Action  string `json:"action"`
	RunID   string `json:"run_id,omitempty"`
}

func (m *model) chooseQueuedMessage(action string) tea.Cmd {
	queue := m.chatQueue()
	loc, run := m.loc, m.activeChatRun()
	if len(queue) == 0 || action == "now" && run == "" {
		return nil
	}
	title, prompt, note := "选择要撤回的消息", "撤回这条排队消息？", "消息已撤回"
	req := chatQueueRequest{Thread: loc.thread, Action: action, EventID: queue[0].ID}
	if action == "now" {
		title, prompt, note = "选择要立即发送的消息", "立即发送将停止当前回复，并将这条消息置顶。确认发送？", "消息已置顶"
		req.RunID = run
	}

	// Pin the selection to its event and the reply shown when the menu
	// opened. An in-flight poll may finish while either dialog is open.
	selected := func(e core.Entry) bool { return e.ID == req.EventID }
	confirm := func() tea.Cmd {
		i := slices.IndexFunc(queue, selected)
		if i < 0 {
			return nil
		}
		return m.confirm(prompt+"\n"+queueLine(queue[i], run, m.width-10), func() tea.Cmd {
			if m.loc != loc || !slices.ContainsFunc(m.chatQueue(), selected) || req.RunID != "" && req.RunID != m.activeChatRun() {
				m.notice = "消息队列或当前回复已变化，请重新选择"
				return m.refresh()
			}
			return m.post("chat/queue", req, loc, note)
		})
	}
	if len(queue) == 1 {
		return confirm()
	}
	options := make([]huh.Option[string], 0, len(queue))
	for _, e := range queue {
		options = append(options, huh.NewOption(queueLine(e, run, m.width-10), e.ID))
	}
	field := huh.NewSelect[string]().Title(title).Options(options...).Value(&req.EventID)
	return m.dialog([]*huh.Group{huh.NewGroup(field)}, confirm)
}
