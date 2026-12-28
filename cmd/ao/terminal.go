package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"alwayson/internal/tui"
	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"
)

// Do not start a terminal reader in a pipe, a worker subprocess or a script.
func terminalUI(api string, args []string, in io.Reader, out, diag io.Writer, auto bool) int {
	input, iok := in.(*os.File)
	output, ook := out.(*os.File)
	if !iok || !ook || !term.IsTerminal(int(input.Fd())) || !term.IsTerminal(int(output.Fd())) {
		fmt.Fprintln(diag, "交互界面需要终端。请用 baton --help 或 baton chat sessions 查看命令和会话。")
		return 2
	}
	if len(args) > 0 && (len(args) != 1 && len(args) != 3 || len(args) == 3 && (!idPattern.MatchString(args[1]) || !idPattern.MatchString(args[2]))) {
		fmt.Fprintln(diag, "baton resume", errUsage)
		return 2
	}
	if auto {
		if err := ensureLocal(); err != nil {
			fmt.Fprintln(diag, "baton", err)
			return 1
		}
	}
	server := strings.TrimSuffix(strings.TrimRight(api, "/"), "/api")
	var model tea.Model
	var err error
	switch len(args) {
	case 0:
		model = tui.NewDashboard(server)
	case 1:
		model, err = tui.Resume(server, "", "")
	case 3:
		model, err = tui.Resume(server, args[1], args[2])
	default:
		err = errUsage
	}
	if err != nil {
		fmt.Fprintln(diag, "baton resume", err)
		return 2
	}
	tui.ConfigureImageProtocol()
	if _, err = tea.NewProgram(tui.Terminal(model), tea.WithInput(input), tea.WithOutput(output)).Run(); err != nil {
		fmt.Fprintln(diag, "baton", err)
		return 1
	}
	return 0
}
