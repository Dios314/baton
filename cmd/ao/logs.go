package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"alwayson/internal/logbook"
)

const logsHelp = `  baton logs [PROJECT] [--system] [--follow]     查询本机结构化日志，默认输出一页 JSON
      项目默认取 BATON_PROJECT_ID 或 AO_PROJECT_ID，也可用 --project ID。
      baton logs --system 查看全部守护进程和 HTTP 日志，显式指定项目时只看该项目。
      baton daemon logs 仍查看本机用户服务日志。
      [--state STATE] [--reason CODE] [--event-type TYPE]
      [--kind KIND] [--action ACTION] [--level info|warn|error] [--since RFC3339]
      [--event ID] [--run ID] [--task ID] [--thread ID] [--script ID] [--wakeup ID]
      [--receipt ID] [--timer ID] [--question ID] [--work ID] [--object ID] [--request ID]
      [--after SEQ | --before SEQ] [--limit N]    默认最新 100 条，N 为 1–500
      项目与系统独立编号，均按 seq 升序输出。--after 取序号后一页，--before 取序号前一页。
      JSON 日志最多保留 30 天，每个项目上限 1 GiB，系统日志上限 5 GiB。超限时清理最旧的记录。
      游标不含边界，--after 0 从最早保留的记录开始。
      --follow 先输出一页，再按 next 跟随新增记录，每行一条 JSON（NDJSON）。
      日志间断（gap）在标准错误提示，按 Ctrl+C 停止。
`

func (c *client) logsCommand(args []string, auto bool) error {
	f := flags()
	system := f.Bool("system", false, "")
	follow := f.Bool("follow", false, "")
	q := url.Values{}
	for _, key := range []string{
		"after", "before", "limit", "since", "state", "reason", "event_type", "level", "kind", "action", "project_id",
		"object_id", "thread_id", "event_id", "run_id", "task_id", "wakeup_id",
		"receipt_id", "question_id", "script_id", "timer_id", "work_id", "request_id",
	} {
		f.Func(strings.ReplaceAll(strings.TrimSuffix(key, "_id"), "_", "-"), "", func(value string) error {
			if q.Has(key) || strings.TrimSpace(value) == "" || strings.HasPrefix(value, "--") {
				return errUsage
			}
			q.Set(key, value)
			return nil
		})
	}
	// 支持 logs PROJECT --system 和 logs --system PROJECT，项目只能指定一次。
	if f.Parse(args) != nil {
		return errUsage
	}
	if f.NArg() > 0 {
		if f.Set("project", f.Arg(0)) != nil || f.Parse(f.Args()[1:]) != nil || f.NArg() != 0 {
			return errUsage
		}
	}
	path := "/logs"
	project := q.Get("project_id")
	if !*system {
		if project == "" {
			project = env("PROJECT_ID")
		}
		q.Del("project_id")
		path = "/projects/" + project + "/logs"
	}
	if (!*system || project != "") && !validToken(project) {
		return fmt.Errorf("需要有效项目 ID 或 --system，%w", errUsage)
	}
	query, err := logbook.Parse(q)
	if err != nil {
		return fmt.Errorf("日志筛选条件无效，%w", errUsage)
	}
	if !c.localAPI() {
		return fmt.Errorf("日志查询需要本机 API，%w", errUsage)
	}
	if auto {
		if err := ensureLocal(); err != nil {
			return err
		}
	}

	ctx := context.Background()
	if *follow {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
	}
	var after int64
	if query.After != nil {
		after = *query.After
	}
	return c.readLogs(ctx, path, q, after, *follow)
}

func (c *client) readLogs(ctx context.Context, path string, q url.Values, after int64, follow bool) error {
	const interval = 250 * time.Millisecond
	delay := interval
	enc := json.NewEncoder(c.out)
	for ctx.Err() == nil {
		uri := path
		if len(q) != 0 {
			uri += "?" + q.Encode()
		}
		var page logbook.Page
		_, err := c.readJSON(ctx, "GET", uri, privateRead{}, &page)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if page.Items == nil {
			return errors.New("日志响应缺少记录列表")
		}
		if !follow {
			if enc.Encode(page) != nil {
				return errors.New("输出日志失败")
			}
			return nil
		}
		if page.Gap {
			if _, err := fmt.Fprintln(c.diag, "警告：日志已轮转，游标后存在缺口（gap），将继续读取保留的记录"); err != nil {
				return errors.New("输出日志间断警告失败")
			}
		}
		// 筛选后序号允许不连续。非空页只能推进到最后一条，不能跳到 latest。
		last := after
		for _, item := range page.Items {
			if item.Seq <= last {
				return errors.New("日志序号未递增，已停止跟随")
			}
			last = item.Seq
		}
		empty := len(page.Items) == 0
		if (!empty && page.Next != last) || (empty && (page.More || page.Next < after)) {
			return errors.New("日志分页游标无效，已停止跟随")
		}
		for _, item := range page.Items {
			if ctx.Err() != nil {
				return nil
			}
			if enc.Encode(item) != nil {
				return errors.New("输出日志失败")
			}
		}

		// 首次尾页的 more 指向历史；只有向前翻页时才连续请求。
		catchUp := q.Has("before") || (q.Has("after") && page.More)
		after = page.Next
		q.Del("before")
		q.Set("after", strconv.FormatInt(after, 10))
		if !empty {
			delay = interval
			if catchUp {
				continue
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
			if empty {
				delay = min(2*delay, 2*time.Second)
			}
		}
	}
	return nil
}
