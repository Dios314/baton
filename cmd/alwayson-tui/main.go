// Command baton-tui opens the Baton terminal client.
package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"

	"alwayson/internal/tui"
	tea "charm.land/bubbletea/v2"
)

const defaultServer = "http://127.0.0.1:8787/cli"

func serverFromEnv() string {
	for _, key := range []string{"BATON_API", "AO_API"} {
		if api := os.Getenv(key); api != "" {
			return strings.TrimSuffix(strings.TrimRight(api, "/"), "/api")
		}
	}
	return defaultServer
}

func main() {
	if tui.DiagramWorker(os.Args[1:]) {
		return
	}
	server := serverFromEnv()
	flag.Func("server", "Baton（接力）服务地址，不含 /api。覆盖 BATON_API、AO_API，默认 "+defaultServer, func(value string) error {
		server = value
		return nil
	})
	flag.Parse()
	u, err := url.Parse(server)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		fmt.Fprintln(os.Stderr, "请用 -server 指定 Baton 服务地址，例如 "+defaultServer)
		os.Exit(2)
	}
	tui.ConfigureImageProtocol()
	if _, err := tea.NewProgram(tui.NewDashboard(server)).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
