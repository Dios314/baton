package main

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"alwayson/internal/core"
)

const wakeupHelp = `
  wakeup create [PROJECT] --key KEY --target chat|script:NAME --instruction TEXT
      [--thread THREAD] [--run ID] [--expires-in 10m | --expires-at RFC3339]
      [--on-timeout wake|end]  脚本目标只支持 end。一次性唤醒条件任选一项
      --after 3m | --at RFC3339
      --on task.done|task.blocked|task.cancelled [--task-id ID]
      --on script.succeeded|script.failed [--script-id NAME]
      --until-tasks A,B --state done [--next] [--wake-on-blocked]（提前汇报仅限 chat）
      --until-script-event EVENT_ID --state terminal [--next]
      项目默认取 BATON_PROJECT_ID。chat 使用同项目 BATON_RUN_ID，手工指定已有会话用 --thread。
      事件和条件默认 24 小时到期。收到登记回执后才能确认跟进，同一请求复用原 key。
  wakeup update [PROJECT] KEY --revision N       其余参数同创建，完整替换
  wakeup list [PROJECT]                          列出唤醒规则
  wakeup get|explain|history [PROJECT] KEY       查看规则、解释或回执
  wakeup cancel|check [PROJECT] KEY [--revision N]
      省略版本时先读取当前版本。check 可能触发真实运行。
`

func (c *client) wakeupCommand(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	verb, args := args[0], args[1:]
	project, key := env("PROJECT_ID"), ""
	if verb == "list" || verb == "create" {
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			project, args = args[0], args[1:]
		}
	} else {
		if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
			project, args = args[0], args[1:]
		}
		if len(args) == 0 || !validToken(args[0]) {
			return fmt.Errorf("需要有效的唤醒 key，%w", errUsage)
		}
		key, args = args[0], args[1:]
	}
	if !validToken(project) {
		return fmt.Errorf("需要项目 ID 或有效的会话环境，%w", errUsage)
	}
	path := "/projects/" + project + "/wakeups"
	if key != "" {
		path += "/" + key
	}
	switch verb {
	case "list", "get", "history", "explain":
		if len(args) != 0 {
			return errUsage
		}
		if verb == "history" {
			path += "/receipts"
		} else if verb == "explain" {
			path += "/explain"
		}
		return c.send("GET", path, nil)
	case "create", "update":
		return c.saveWakeup(project, path, key, args)
	case "cancel", "check":
		f := flags()
		rev := f.Int64("revision", 0, "")
		if err := parse(f, args); err != nil {
			return err
		}
		if !specified(f, "revision") {
			// Read once. Never retry a mutation against a newer revision.
			var rule struct {
				Key      string `json:"key"`
				Revision int64  `json:"revision"`
			}
			if _, err := c.readJSON(context.Background(), "GET", path, nil, &rule); err != nil {
				return err
			}
			if rule.Key != key || rule.Revision < 1 {
				return fmt.Errorf("未收到匹配的唤醒规则版本")
			}
			*rev = rule.Revision
		}
		if *rev < 1 {
			return fmt.Errorf("--revision 需要正整数，%w", errUsage)
		}
		return c.send("POST", path+"/"+verb, object{"revision": *rev})
	default:
		return errUsage
	}
}

func (c *client) saveWakeup(project, path, key string, args []string) error {
	f := flags()
	opts := wakeupFlags(f)
	spec := &opts.WakeupSpec
	spec.Mode = "once"
	target := f.String("target", "", "")
	f.StringVar(&spec.Thread, "thread", "", "")
	f.StringVar(&spec.SourceRunID, "run", "", "")
	var revision int64
	if key == "" {
		f.StringVar(&spec.Key, "key", "", "")
	} else {
		spec.Key = key
		f.Int64Var(&revision, "revision", 0, "")
	}
	if err := parse(f, args); err != nil {
		return err
	}
	if !validToken(spec.Key) || spec.Thread != "" && !validToken(spec.Thread) {
		return fmt.Errorf("请检查唤醒 key 和线程 ID，%w", errUsage)
	}
	if *target == "chat" {
		spec.Target.Kind = "chat"
		if !specified(f, "run") {
			spec.SourceRunID = taskSessionRun(project)
		}
		if spec.SourceRunID == "" && spec.Thread == "" || spec.SourceRunID != "" && !validToken(spec.SourceRunID) {
			return fmt.Errorf("chat 目标需要当前运行、--run ID 或 --thread THREAD，%w", errUsage)
		}
	} else if name, ok := strings.CutPrefix(*target, "script:"); ok && validToken(name) && !specified(f, "run") {
		spec.Target = core.WakeupTarget{Kind: "script", ScriptID: name}
	} else {
		return fmt.Errorf("--target 需要 chat 或 script:NAME，--run 仅用于 chat，%w", errUsage)
	}
	if err := opts.validate(spec.Target.Kind, "", ""); err != nil {
		return err
	}
	if key == "" {
		return c.send("POST", path, spec)
	}
	if revision < 1 {
		return fmt.Errorf("更新需要正整数 --revision，%w", errUsage)
	}
	return c.send("PUT", path, struct {
		core.WakeupSpec
		Revision int64 `json:"revision"`
	}{*spec, revision})
}

// Both commands use the same trigger syntax. Keep relative times relative so
// replaying a request does not move the deadline.
type wakeupOptions struct {
	core.WakeupSpec
	tasks, scriptEvent, state       string
	after, at, expiresIn, expiresAt string
	next, wakeOnBlocked             bool
}

func wakeupFlags(f *flag.FlagSet) *wakeupOptions {
	o := new(wakeupOptions)
	f.StringVar(&o.Instruction, "instruction", "", "")
	f.StringVar(&o.OnTimeout, "on-timeout", "", "")
	f.StringVar(&o.Trigger.Event, "on", "", "")
	f.StringVar(&o.Trigger.TaskID, "task-id", "", "")
	f.StringVar(&o.Trigger.ScriptID, "script-id", "", "")
	f.StringVar(&o.tasks, "until-tasks", "", "")
	f.StringVar(&o.scriptEvent, "until-script-event", "", "")
	f.StringVar(&o.state, "state", "", "")
	f.BoolVar(&o.wakeOnBlocked, "wake-on-blocked", false, "")
	f.BoolVar(&o.next, "next", false, "")
	f.StringVar(&o.after, "after", "", "")
	f.StringVar(&o.expiresIn, "expires-in", "", "")
	f.StringVar(&o.at, "at", "", "")
	f.StringVar(&o.expiresAt, "expires-at", "", "")
	return o
}

func wakeupTime(relative, absolute string) (int64, *time.Time, error) {
	if relative != "" && absolute != "" {
		return 0, nil, fmt.Errorf("相对时间和绝对时间不能同时使用，%w", errUsage)
	}
	if relative != "" {
		d, err := time.ParseDuration(relative)
		if err != nil || d <= 0 || d%time.Second != 0 {
			return 0, nil, fmt.Errorf("时长必须为正整数秒，如 30s 或 3m，%w", errUsage)
		}
		return int64(d / time.Second), nil, nil
	}
	if absolute != "" {
		t, err := time.Parse(time.RFC3339, absolute)
		if err != nil {
			return 0, nil, fmt.Errorf("需要 RFC3339 时间，%w", errUsage)
		}
		return 0, &t, nil
	}
	return 0, nil, nil
}

func (o *wakeupOptions) validate(kind, task, runScript string) error {
	if strings.TrimSpace(o.Instruction) == "" {
		return fmt.Errorf("需要 --instruction，%w", errUsage)
	}
	var err error
	o.ExpiresIn, o.ExpiresAt, err = wakeupTime(o.expiresIn, o.expiresAt)
	if err != nil {
		return err
	}
	o.Trigger.After, o.Trigger.At, err = wakeupTime(o.after, o.at)
	if err != nil {
		return err
	}
	if v := o.OnTimeout; v != "" && !(v == "wake" && kind != "script" ||
		v == "end" && kind != "task" || v == "block" && kind == "task") {
		return fmt.Errorf("--on-timeout 不适用于该目标，%w", errUsage)
	}
	t := &o.Trigger
	n := 0
	for _, set := range []bool{t.At != nil, t.After != 0, t.Event != "", o.tasks != "", o.scriptEvent != "", runScript != ""} {
		if set {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("请指定且只指定一种唤醒条件或脚本调用，%w", errUsage)
	}
	if t.Event == "" && (t.TaskID != "" || t.ScriptID != "") {
		return fmt.Errorf("--task-id 和 --script-id 需搭配相应的 --on 事件，%w", errUsage)
	}
	if o.tasks == "" && o.scriptEvent == "" && (o.state != "" || o.next) {
		return fmt.Errorf("--state 和 --next 仅用于等待条件，%w", errUsage)
	}
	if o.wakeOnBlocked && (kind != "chat" || o.tasks == "") {
		return fmt.Errorf("--wake-on-blocked 仅用于 chat 等待任务集合，%w", errUsage)
	}
	switch {
	case runScript != "":
		if !validToken(runScript) {
			return errUsage
		}
	case t.After != 0 || t.At != nil:
		t.Kind = "at"
	case t.Event != "":
		t.Kind = "on"
		switch t.Event {
		case "task.done", "task.blocked", "task.cancelled":
			if t.ScriptID != "" || t.TaskID != "" && (!validToken(t.TaskID) || t.TaskID == task) {
				return errUsage
			}
		case "script.succeeded", "script.failed":
			if t.TaskID != "" || t.ScriptID != "" && !validToken(t.ScriptID) {
				return errUsage
			}
		default:
			return fmt.Errorf("不支持的 --on 事件，%w", errUsage)
		}
	default:
		t.Kind = "until"
		if o.next {
			t.Match = "next"
		}
		if o.scriptEvent != "" {
			if !validToken(o.scriptEvent) || o.state != "" && o.state != "terminal" {
				return fmt.Errorf("脚本事件需要有效 ID，状态仅支持 terminal，%w", errUsage)
			}
			t.Condition = &core.WakeupCondition{Type: "script_event", EventID: o.scriptEvent, All: "terminal"}
			return nil
		}
		if o.state != "" && o.state != "done" {
			return fmt.Errorf("任务集合仅支持 --state done，%w", errUsage)
		}
		t.Condition = &core.WakeupCondition{Type: "tasks", All: "done", WakeOnBlocked: o.wakeOnBlocked}
		seen := make(map[string]bool)
		for _, part := range strings.Split(o.tasks, ",") {
			id := strings.TrimSpace(part)
			if !validToken(id) || seen[id] || id == task {
				return fmt.Errorf("任务 ID 必须有效且不能重复或指向自身，%w", errUsage)
			}
			seen[id] = true
			t.Condition.IDs = append(t.Condition.IDs, id)
		}
	}
	return nil
}
