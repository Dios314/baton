package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"alwayson/internal/localdaemon"
)

// Installing a release affects only the user service on this machine.
// Explicit API endpoints and provider sessions must never redirect it.
func upgradeCLI(args []string, out, diag io.Writer, explicit bool) int {
	if explicit || env("RUN_ID") != "" {
		fmt.Fprintln(diag, "请在本机操作员终端升级，取消 API 覆盖")
		return 2
	}
	f := flags()
	from := f.String("from", "", "")
	timeout := f.Duration("timeout", 20*time.Minute, "")
	if parse(f, args) != nil || *from == "" || *timeout <= 0 || *timeout > 24*time.Hour {
		fmt.Fprintln(diag, "用法  baton daemon upgrade --from DIR [--timeout 20m]")
		return 2
	}
	if err := localdaemon.Upgrade(context.Background(), *from, *timeout, out); err != nil {
		fmt.Fprintln(diag, "baton daemon upgrade", err)
		return 1
	}
	return 0
}
