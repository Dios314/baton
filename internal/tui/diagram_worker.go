package tui

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

const diagramFlag = "--baton-render-mermaid"

// DiagramWorker handles the private TUI subprocess. The graph library can
// write diagnostics to stdout or spend considerable time routing dense graphs.
// Keep these effects out of the UI and pass only text to the renderer.
func DiagramWorker(args []string) bool {
	if len(args) != 2 || args[0] != diagramFlag {
		return false
	}
	width, err := strconv.Atoi(args[1])
	if err != nil || width < 1 || width > 4096 {
		return true
	}
	src, err := io.ReadAll(io.LimitReader(os.Stdin, maxMermaidBytes+1))
	if err == nil && len(src) <= maxMermaidBytes {
		body := renderMermaid(string(src), width)
		if len(body) <= 256<<10 {
			_ = json.NewEncoder(os.Stdout).Encode(body)
		}
	}
	return true
}

func isolatedDiagram(src string, width int) string {
	binary, err := os.Executable()
	if err == nil && len(src) <= maxMermaidBytes {
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, diagramFlag, strconv.Itoa(width))
		cmd.Env = []string{"GOMEMLIMIT=64MiB", "GORACE=atexit_sleep_ms=0", "NO_COLOR=1"}
		cmd.Stdin = strings.NewReader(src)
		out, err := cmd.Output()
		var rendered string
		if err == nil && json.Unmarshal(out, &rendered) == nil && rendered != "" {
			return clean(rendered)
		}
	}
	return ansi.Hardwrap("Mermaid · 无法预览，显示源码\n"+clean(src), width, true)
}
