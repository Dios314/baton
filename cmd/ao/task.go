package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"alwayson/internal/core"
)

const taskHelp string = `
  task list [PROJECT]                            列出全部任务
  task ready [PROJECT]                           按优先级从高到低列出可领取任务
  task show [PROJECT] ID                         查看任务详情、验收脚本、验收次数和事件 ID
  task add [PROJECT] --title TEXT [--id ID] [--thread ID]
      [--description TEXT] [--acceptance TEXT] [--priority 0-100] [--depends A,B]
      [--verify SCRIPT]
      创建时省略 --thread 则使用任务 ID 作为线程 ID。
  task update [PROJECT] ID [--version N] [--title TEXT] [--description TEXT]
      [--acceptance TEXT] [--priority 0-100] [--depends A,B | --clear-depends]
      [--verify SCRIPT | --clear-verify]
      --verify 绑定已发布且关闭自动修复的脚本版本。--clear-verify 移除验收脚本。
  task claim [ID] [--run ID]                     领取本轮任务，指定 ID 时必须匹配
  task wait [PROJECT] ID --instruction TEXT [--run ID]
      (--run-script NAME | 下方任一唤醒条件，仅一次) [--expires-in 20m | --expires-at RFC3339]
      [--on-timeout wake|block]  仅已领取任务的活动运行可用。成功后立即退出本轮。
  task complete [PROJECT] ID [--result TEXT] [--run ID | --version N]
      绑定验收脚本的任务提交后进入 waiting，验收通过后自动完成。手工操作不能跳过验收。
  task release [PROJECT] ID [--run ID]           释放本次运行领取的任务
  task reopen [PROJECT] ID [--version N]         重新打开任务
  task block [PROJECT] ID [--version N]          阻塞任务
  task cancel [PROJECT] ID [--version N]         取消任务
      项目默认取 BATON_PROJECT_ID，所有 task 命令均可在末尾用 --project ID 指定项目。
      claim、wait、release 和运行中任务的 complete 默认使用同项目 BATON_RUN_ID。
      手工完成可指定 --version。手工操作和更新省略版本时先读取当前版本（从 1 起）。
`

func (c *client) taskCommand(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	verb, args := args[0], args[1:]
	switch verb {
	case "list", "ready", "show":
		project, id, err := taskTarget(flags(), verb, args)
		if err != nil {
			return err
		}
		path := "/projects/" + project + "/tasks"
		if verb == "ready" {
			path += "?ready=true"
		} else if verb == "show" {
			path += "/" + id
		}
		return c.send("GET", path, nil)
	case "add", "update":
		return c.taskEdit(verb, args)
	case "wait":
		return c.taskWait(args)
	case "claim", "complete", "release", "reopen", "block", "cancel":
		return c.taskAction(verb, args)
	default:
		return errUsage
	}
}

func (c *client) taskWait(args []string) error {
	f := flags()
	var in core.TaskWait
	f.StringVar(&in.RunID, "run", "", "")
	f.StringVar(&in.RunScript, "run-script", "", "")
	opts := wakeupFlags(f)
	project, id, err := taskTarget(f, "wait", args)
	if err != nil {
		return err
	}
	if err := checkFlagValues(f); err != nil {
		return err
	}
	if !specified(f, "run") {
		in.RunID = taskSessionRun(project)
	}
	if !validToken(in.RunID) {
		return fmt.Errorf("需要同项目的 BATON_RUN_ID 或 --run ID，%w", errUsage)
	}
	if err := opts.validate("task", id, in.RunScript); err != nil {
		return err
	}
	in.Trigger, in.Instruction = opts.Trigger, opts.Instruction
	in.ExpiresAt, in.ExpiresIn, in.OnTimeout = opts.ExpiresAt, opts.ExpiresIn, opts.OnTimeout
	return c.send("POST", "/projects/"+project+"/tasks/"+id+"/wait", in)
}

// Positional arguments precede the flags. A lone argument to claim is always
// a task ID, so a project override for claim must use --project.
func taskTarget(f *flag.FlagSet, verb string, args []string) (project, id string, err error) {
	n := 0
	for n < len(args) && !strings.HasPrefix(args[n], "-") {
		if !validToken(args[n]) {
			return "", "", errUsage
		}
		n++
	}
	pos := args[:n]
	f.StringVar(&project, "project", env("PROJECT_ID"), "")
	// An update can explicitly clear description and acceptance with "".
	if f.Parse(args[n:]) != nil || f.NArg() != 0 {
		return "", "", errUsage
	}
	switch verb {
	case "list", "ready", "add":
	case "claim":
		if len(pos) > 1 {
			return "", "", errUsage
		}
		if len(pos) == 1 {
			id, pos = pos[0], nil
		}
	default:
		if len(pos) == 0 {
			return "", "", fmt.Errorf("需要任务 ID，%w", errUsage)
		}
		id, pos = pos[len(pos)-1], pos[:len(pos)-1]
	}
	if len(pos) > 1 || len(pos) == 1 && specified(f, "project") {
		return "", "", errUsage
	}
	if len(pos) == 1 {
		project = pos[0]
	}
	if !validToken(project) {
		return "", "", fmt.Errorf("需要项目 ID 或有效的会话环境，%w", errUsage)
	}
	return project, id, nil
}

func (c *client) taskEdit(verb string, args []string) error {
	f := flags()
	var spec core.TaskSpec
	f.StringVar(&spec.Title, "title", "", "")
	f.StringVar(&spec.Description, "description", "", "")
	f.StringVar(&spec.Acceptance, "acceptance", "", "")
	f.StringVar(&spec.Verify, "verify", "", "")
	f.IntVar(&spec.Priority, "priority", 0, "")
	depends := f.String("depends", "", "")
	var clearDepends, clearVerify bool
	var version int
	if verb == "add" {
		f.StringVar(&spec.ID, "id", "", "")
		f.StringVar(&spec.Thread, "thread", "", "")
	} else {
		f.BoolVar(&clearDepends, "clear-depends", false, "")
		f.BoolVar(&clearVerify, "clear-verify", false, "")
		f.IntVar(&version, "version", 0, "")
	}
	project, id, err := taskTarget(f, verb, args)
	if err != nil {
		return err
	}
	if (verb == "add" || specified(f, "title")) && strings.TrimSpace(spec.Title) == "" {
		return fmt.Errorf("任务标题不能为空，%w", errUsage)
	}
	if spec.Priority < 0 || spec.Priority > 100 {
		return fmt.Errorf("--priority 范围为 0 至 100，%w", errUsage)
	}
	setVerify := specified(f, "verify")
	if setVerify {
		if clearVerify {
			return fmt.Errorf("--verify 和 --clear-verify 不能同时使用，%w", errUsage)
		}
		if !validToken(spec.Verify) {
			return fmt.Errorf("--verify 需要有效的脚本 ID，%w", errUsage)
		}
	}
	if verb == "add" {
		if specified(f, "id") && !validToken(spec.ID) || specified(f, "thread") && !validToken(spec.Thread) {
			return errUsage
		}
		id = spec.ID
	}
	if specified(f, "depends") {
		if clearDepends {
			return fmt.Errorf("--depends 和 --clear-depends 不能同时使用，%w", errUsage)
		}
		seen := make(map[string]bool)
		for _, part := range strings.Split(*depends, ",") {
			dep := strings.TrimSpace(part)
			if !validToken(dep) || dep == id || seen[dep] {
				return fmt.Errorf("依赖 ID 必须有效且不能重复或指向自身，%w", errUsage)
			}
			seen[dep] = true
			spec.DependsOn = append(spec.DependsOn, dep)
		}
	} else if clearDepends {
		spec.DependsOn = []string{}
	}
	path := "/projects/" + project + "/tasks"
	if verb == "add" {
		return c.send("POST", path, spec)
	}

	// Only fields explicitly supplied by the caller belong in the patch.
	var patch core.TaskPatch
	if specified(f, "title") {
		patch.Title = &spec.Title
	}
	if specified(f, "description") {
		patch.Description = &spec.Description
	}
	if specified(f, "acceptance") {
		patch.Acceptance = &spec.Acceptance
	}
	if clearVerify || setVerify {
		patch.Verify = &spec.Verify
	}
	if specified(f, "priority") {
		patch.Priority = &spec.Priority
	}
	if spec.DependsOn != nil {
		patch.DependsOn = &spec.DependsOn
	}
	if patch == (core.TaskPatch{}) {
		return fmt.Errorf("请至少指定一个要更新的字段，%w", errUsage)
	}
	path += "/" + id
	patch.Version, err = c.taskVersion(f, path, id, version)
	if err != nil {
		return err
	}
	return c.send("PATCH", path, patch)
}

func taskSessionRun(project string) string {
	if project != env("PROJECT_ID") {
		return ""
	}
	if run := os.Getenv("BATON_RUN_ID"); run != "" {
		return run
	}
	// A legacy run may still be present after switching BATON_PROJECT_ID.
	if legacy := os.Getenv("AO_PROJECT_ID"); legacy != "" && legacy != project {
		return ""
	}
	return os.Getenv("AO_RUN_ID")
}

func (c *client) taskAction(verb string, args []string) error {
	f := flags()
	var in core.TaskAction
	requiresRun := verb == "claim" || verb == "release"
	if requiresRun || verb == "complete" {
		f.StringVar(&in.RunID, "run", "", "")
	}
	if !requiresRun {
		f.IntVar(&in.Version, "version", 0, "")
	}
	if verb == "complete" {
		f.StringVar(&in.Result, "result", "", "")
	}
	project, id, err := taskTarget(f, verb, args)
	if err != nil {
		return err
	}
	explicitRun := specified(f, "run")
	if explicitRun && specified(f, "version") {
		return fmt.Errorf("--run 和 --version 不能同时使用，%w", errUsage)
	}
	// An explicit version selects manual completion even within a session.
	if !explicitRun && (requiresRun || verb == "complete" && !specified(f, "version")) {
		in.RunID = taskSessionRun(project)
	}
	if (requiresRun || explicitRun || in.RunID != "") && !validToken(in.RunID) {
		return fmt.Errorf("需要同项目的 BATON_RUN_ID 或 --run ID，%w", errUsage)
	}
	path := "/projects/" + project + "/tasks"
	if verb == "claim" {
		return c.send("POST", path+"/claim", core.TaskClaim{ID: id, RunID: in.RunID})
	}
	path += "/" + id
	if in.RunID == "" {
		in.Version, err = c.taskVersion(f, path, id, in.Version)
		if err != nil {
			return err
		}
	}
	return c.send("POST", path+"/"+verb, in)
}

// Read the version once, without printing the lookup or retrying a conflict.
func (c *client) taskVersion(f *flag.FlagSet, path, id string, version int) (int, error) {
	if specified(f, "version") {
		if version < 1 {
			return 0, fmt.Errorf("--version 需要正整数，%w", errUsage)
		}
		return version, nil
	}
	var task struct {
		ID      string `json:"task_id"`
		Version int    `json:"version"`
	}
	if _, err := c.readJSON(context.Background(), "GET", path, nil, &task); err != nil {
		return 0, err
	}
	if task.Version < 1 || task.ID != "" && task.ID != id {
		return 0, fmt.Errorf("未收到匹配的任务版本")
	}
	return task.Version, nil
}
