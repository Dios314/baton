package tui

import (
	"fmt"
	"strings"

	"alwayson/internal/core"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) selectedTaskWaitsForVerification() bool {
	i := m.grid.Cursor()
	return i >= 0 && i < len(m.data.tasks) && m.data.tasks[i].VerificationPending()
}

func taskVerificationDetail(t core.Task, add func(string, string)) {
	if t.Verify == "" && t.VerifyAttempts == 0 && t.VerifyEventID == "" && !t.VerificationPending() {
		return
	}
	if t.Verify != "" {
		add("验收脚本", "Bash · "+t.Verify)
	}
	add("验收次数", fmt.Sprintf("%d 次", t.VerifyAttempts))
	if t.VerifyEventID != "" {
		add("验收事件", t.VerifyEventID)
	}
	switch {
	case t.VerificationPending():
		add("验收结果", "等待 Bash 验收")
	case t.Status == "done":
		add("验收结果", "已通过")
	case t.VerifyAttempts > 0:
		add("验收结果", "未通过")
	default:
		add("验收结果", "尚未执行")
	}
}

func verificationInput(id *string) *huh.Input {
	return huh.NewInput().Title("Bash 验收脚本 ID（可留空）").
		Placeholder("已发布且关闭自动修复").Value(id).Validate(func(value string) error {
		if value = strings.TrimSpace(value); value != "" {
			return validID(value)
		}
		return nil
	})
}

func verificationPrompt(id string) string {
	if id == "" {
		return "\n清除 Bash 验收脚本"
	}
	return "\nBash 验收 · " + ansi.Truncate(one(id), 16, "…")
}

func verificationWrite(body any) bool {
	switch v := body.(type) {
	case core.TaskSpec:
		return v.Verify != ""
	case core.TaskPatch:
		return v.Verify != nil
	}
	return false
}
