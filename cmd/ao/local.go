package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"alwayson/internal/localdaemon"
)

func daemonCommand(args []string, out, diag io.Writer, explicitAPI bool) int {
	if len(args) != 1 || !slices.Contains([]string{"start", "stop", "restart", "status", "logs", "install"}, args[0]) {
		fmt.Fprintln(diag, "用法  baton daemon status|start|stop|restart|logs|install")
		return 2
	}
	if explicitAPI {
		fmt.Fprintln(diag, "daemon 仅管理本机默认服务，请取消 API 覆盖")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := localdaemon.Command(ctx, args[0], out); err != nil {
		fmt.Fprintln(diag, "baton daemon", err)
		return 1
	}
	return 0
}
func ensureLocal() error {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return localdaemon.Ensure(ctx)
}

// Local paths should not be transmitted to arbitrary API endpoints. The raw
// API remains available to an operator who explicitly supplies a server path.
func (c *client) directory(input string) (string, error) {
	u, err := url.Parse(c.base)
	if err != nil || !net.ParseIP(u.Hostname()).IsLoopback() && u.Hostname() != "localhost" {
		return "", fmt.Errorf("工作区需要本机 API")
	}
	path, err := filepath.Abs(input)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

func (c *client) dispatch(args []string, auto bool) error {
	send := func(method, path string, data any) error {
		if auto {
			if err := ensureLocal(); err != nil {
				return err
			}
		}
		return c.send(method, path, data)
	}
	switch args[0] {
	case "here":
		if len(args) > 2 {
			return errUsage
		}
		dir := "."
		if len(args) == 2 {
			dir = args[1]
		}
		path, err := c.directory(dir)
		if err != nil {
			return err
		}
		return send("GET", "/workspace?path="+url.QueryEscape(path), nil)
	case "init":
		id := ""
		rest := args[1:]
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			id, rest = rest[0], rest[1:]
			if !idPattern.MatchString(id) {
				return errUsage
			}
		}
		f := flags()
		title := f.String("title", "", "")
		path := f.String("path", ".", "")
		if err := parse(f, rest); err != nil {
			return err
		}
		dir, err := c.directory(*path)
		if err != nil {
			return err
		}
		body := object{"path": dir}
		if id != "" {
			body["project_id"] = id
		}
		if *title != "" {
			body["title"] = *title
		}
		return send("POST", "/workspace", body)
	case "project":
		if len(args) >= 2 && (args[1] == "workspace" || args[1] == "bind" || args[1] == "unbind") {
			if len(args) < 3 || !idPattern.MatchString(args[2]) || len(args) > 4 || len(args) == 4 && args[1] != "bind" {
				return errUsage
			}
			endpoint := "/projects/" + args[2] + "/workspace"
			switch args[1] {
			case "workspace":
				return send("GET", endpoint, nil)
			case "unbind":
				return send("DELETE", endpoint, nil)
			default:
				path := "."
				if len(args) == 4 {
					path = args[3]
				}
				dir, err := c.directory(path)
				if err != nil {
					return err
				}
				return send("PUT", endpoint, object{"path": dir})
			}
		}
	}
	return c.command(args)
}
