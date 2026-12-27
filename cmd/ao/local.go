package main

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"alwayson/internal/localdaemon"
)

func (c *client) daemonCommand(args []string, explicitAPI bool) error {
	if len(args) > 0 {
		switch args[0] {
		case "drain", "drain-status", "resume":
			return c.daemonDrain(args)
		}
	}
	if len(args) != 1 || !slices.Contains([]string{"start", "stop", "restart", "status", "logs", "install"}, args[0]) {
		return fmt.Errorf("daemon status|start|stop|restart|logs|install|drain|drain-status|resume，%w", errUsage)
	}
	if explicitAPI {
		return fmt.Errorf("daemon 仅管理本机默认服务，请取消 API 覆盖，%w", errUsage)
	}
	if err := localdaemon.Command(context.Background(), args[0], c.out); err != nil {
		return fmt.Errorf("daemon %w", err)
	}
	return nil
}
func ensureLocal() error {
	return localdaemon.Ensure(context.Background())
}

func (c *client) localAPI() bool {
	u, err := url.Parse(c.base)
	return err == nil && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost")
}

// Local paths should not be transmitted to arbitrary API endpoints. The raw
// API remains available to an operator who explicitly supplies a server path.
func (c *client) directory(input string) (string, error) {
	if !c.localAPI() {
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
	case "logs":
		return c.logsCommand(args[1:], auto)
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
