// Command alwayson-tui attaches a terminal to a running Always-on Agent service.
package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"

	"alwayson/internal/tui"
	tea "charm.land/bubbletea/v2"
)

func main() {
	server := flag.String("server", "http://127.0.0.1:8787", "Always-on Agent service URL (without /api)")
	flag.Parse()
	u, err := url.Parse(*server)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		fmt.Fprintln(os.Stderr, "请用 -server 指定服务地址，例如 http://127.0.0.1:8787")
		os.Exit(2)
	}
	if _, err := tea.NewProgram(tui.New(*server)).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
