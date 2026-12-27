package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

const drainHelp = `
本机守护进程升级（支持 --api，双入口请使用 /cli/api）
  daemon drain [--timeout 30s]                   暂停所有项目领取新工作，默认立即返回
  daemon drain-status                            查看排空状态和仍在执行的工作数
  daemon resume                                  取消排空，恢复领取
      指定正时长可等待 drained=true。超时后保持排空，不自动重启。
      确认排空后切换版本，再执行 baton daemon restart，服务启动后自动恢复。
`

func (c *client) daemonDrain(args []string) error {
	f := flags()
	base := f.String("api", c.base, "")
	var timeout time.Duration
	method, path := "POST", "/daemon/drain"
	switch args[0] {
	case "drain":
		f.DurationVar(&timeout, "timeout", 0, "")
	case "drain-status":
		method = "GET"
	case "resume":
		path = "/daemon/resume"
	default:
		return errUsage
	}
	if err := parse(f, args[1:]); err != nil {
		return err
	}
	if specified(f, "timeout") && timeout <= 0 {
		return fmt.Errorf("--timeout 需要正时长，例如 30s，%w", errUsage)
	}
	u, ok := parseAPI(*base)
	if !ok || (!net.ParseIP(u.Hostname()).IsLoopback() && u.Hostname() != "localhost") {
		return fmt.Errorf("排空操作需要本机 API，%w", errUsage)
	}
	c.base = strings.TrimRight(u.String(), "/")
	ctx := context.Background()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	// 写入只发一次。等待期间只读状态，不能把服务重启或中途恢复误报为排空。
	for {
		var status struct {
			Draining *bool `json:"draining"`
			Active   *int  `json:"active"`
			Drained  *bool `json:"drained"`
		}
		body, err := c.readJSON(ctx, method, path, nil, &status)
		if ctx.Err() != nil {
			return errDrainTimeout
		}
		if err != nil {
			return err
		}
		if status.Draining == nil || status.Active == nil || status.Drained == nil ||
			*status.Active < 0 || *status.Drained != (*status.Draining && *status.Active == 0) {
			return errors.New("守护进程返回的排空状态无效")
		}
		if args[0] == "drain" && !*status.Draining {
			return errors.New("守护进程已退出排空状态，请重新确认")
		}
		if timeout == 0 || *status.Drained {
			_, err = c.out.Write(body)
			return err
		}
		select {
		case <-ctx.Done():
			return errDrainTimeout
		case <-time.After(100 * time.Millisecond):
			method = "GET"
		}
	}
}

var errDrainTimeout = errors.New("等待排空超时，未重启服务，请用 baton daemon drain-status 确认状态")
