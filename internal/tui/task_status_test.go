package tui

import (
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func TestDashboardTaskCounts(t *testing.T) {
	st := dashStatus("tasks", "示例", "active", 1, 2, "")
	st.PendingTasks, st.BlockedTasks = 3, 4
	for _, width := range []int{60, 112} {
		screen := ansi.Strip(dashboardBody(snapshot{status: st, hasTasks: true}, nil, width, 30))
		for _, want := range []string{fieldRow("待处理", "5"), fieldRow("阻塞任务", "4")} {
			if !strings.Contains(screen, want) {
				t.Fatalf("width %d, missing %s in %s", width, want, screen)
			}
		}
	}
}
