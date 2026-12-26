package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestWorkspaceDashboard(t *testing.T) {
	s := snapshot{
		status:     dashStatus("first", "测试 Repo", "active", 0, 1, ""),
		workspaces: true,
		workspace:  "/" + strings.Repeat("项目目录/project/", 8) + "app-b",
	}
	for _, width := range []int{42, 72, 108} {
		body := dashboardBody(s, nil, width, 22)
		for _, line := range strings.Split(body, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatal(line)
			}
		}
		text := ansi.Strip(body)
		if !strings.Contains(text, fieldRow("工作区", "…")) || !strings.Contains(text, "app-b") || !strings.Contains(text, "b 工作区") {
			t.Fatal(text)
		}
	}
	for _, server := range []string{"https://example.invalid", "https://localhost.bad.example", "http://127.0.0.1@other.invalid"} {
		if (client{base: server}).localServer() {
			t.Fatal(server)
		}
	}
}
