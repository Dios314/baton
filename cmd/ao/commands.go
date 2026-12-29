package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const help = `用法  baton [--api URL] 命令  （Baton 接力，兼容 ao）
地址依次取 --api、BATON_API、AO_API、http://127.0.0.1:8787/cli/api，均为完整 API 地址。
会话变量优先取 BATON_*，兼容 AO_*。context 和 question ask 默认使用当前项目、线程和运行。
以下 PROJECT 是项目 ID。JSON 可写原文、-（标准输入）或 @文件。FILE 可用 -。

  baton                                         进入项目仪表盘，c 新对话，h 历史会话
  daemon upgrade --from DIR [--timeout 20m]     排空后切换本机用户服务的程序
  daemon status|start|stop|restart|logs|install   管理本机用户共享的后台服务
  init [PROJECT] [--title NAME] [--path DIR]     创建项目并绑定目录，默认当前目录
  here [DIR]                                    查找所在项目，优先最近一级绑定
  project workspace PROJECT                     查看本机工作区
  project bind PROJECT [DIR]                    将已有项目绑定至本机目录
  project unbind PROJECT                        解除绑定，保留源码和项目记录
  resume [PROJECT THREAD]                        在终端选择或直接恢复已有会话
  sessions [PROJECT]                             列出会话及执行器（同 chat sessions）
` + logsHelp + `  api METHOD /path [JSON]                       直通 API，导入用 POST /imports - 或 @文件
  health | agents                               查看健康状态或可用执行器
  models [PROVIDER]                             实时读取可用模型和推理强度
  quota [PROVIDER]                              读取 Codex、agy 的 5 小时及周额度
  context [PROJECT] [--thread NAME] [--run ID]   本轮输入或项目上下文
  context --project [PROJECT]                    查看项目全局摘要（同 project overview）
  skill show                                    查看宿主分发给会话的 Skill
  env list PROJECT                              列出项目环境变量名和版本号
  env reveal PROJECT --show-values              明文显示项目层存储的值，保留 ${secret.NAME} 引用
  env replace PROJECT JSON|- --revision N       全量替换项目层环境变量，{} 清空项目层
                                                N 为 env list 返回的正整数版本号，JSON 对象的值须为字符串
                                                建议用 - 从标准输入读取，避免将值写入命令历史
  env set PROJECT KEY VALUE [--revision N]      设置环境变量
  env unset PROJECT KEY [--revision N]          移除环境变量
  skill list PROJECT                            查看技能
  skill install PROJECT DIR [--name NAME] [--version VERSION] [--revision N]
                                                安装目录内技能（含 SKILL.md，最多 1 MiB）
  skill remove PROJECT NAME [--revision N]      移除技能
  skill bind|unbind PROJECT PROFILE NAME [--revision N]  绑定或解绑技能
  mcp list PROJECT                              查看 MCP
  mcp add PROJECT NAME JSON [--revision N]      添加或更新 MCP（JSON 对象）
  mcp remove PROJECT NAME [--revision N]        移除 MCP
  mcp bind|unbind PROJECT PROFILE NAME [--revision N]    绑定或解绑 MCP
  profile list PROJECT                          查看配置档案
  profile put PROJECT NAME JSON [--revision N]  写入档案（JSON 对象）
  profile tune PROJECT NAME --revision N --agent NAME [--model NAME] [--effort NAME]
                                                原子调整并启用项目档案
  profile use PROJECT NAME [--revision N]       启用档案
  profile clear PROJECT [--revision N]          清除当前档案
  profile inspect PROJECT [NAME]                预检执行器、Skill、MCP 和宿主依赖
  profile remove PROJECT NAME [--revision N]    删除档案
  question ask [PROJECT] (--title TEXT [--option LABEL ...] [--multiple] | --file CARD)
      [--thread NAME] [--run ID] [--key KEY] [--content TEXT | --content-file FILE]
      [--attachment PROJECT_PATH ...]            提问并返回问题卡，省略选项为文本题
  question get PROJECT QUESTION_ID               读取问题、选项及答复
  question answer PROJECT QUESTION_ID (--text TEXT | --select OPTION_ID ...)
      适用于单题卡。允许补充的多选题可同时传 --select 和 --text。多题卡使用完整 JSON。
  message send --text TEXT                       提交当前材料并发送回复
  run silent                                     提交当前材料并静默结束
` + taskHelp + wakeupHelp + signalHelp + "\n" + `  work checkpoint --summary TEXT                 提交当前分段进度
  work complete --summary TEXT                   提交交付物并请求验收
  operation execute KEY JSON                     调用已配置的宿主连接器
      会话动作读取 BATON_PROJECT_ID 和 BATON_RUN_ID，也可传 --project ID --run ID。
      回复和进度支持 --file FILE 代替文本。提问、回复、静默和检查点成功后结束本轮。
  project list                                  列出项目
  project overview [PROJECT]                    查看项目全局摘要，默认使用当前项目
  project create PROJECT --title TITLE --goal GOAL [--agent NAME] [--timezone ZONE]
  project status|pause|resume PROJECT            状态、暂停、恢复
  project agent PROJECT NAME                    切换执行器
  project export PROJECT > snapshot.zip         导出已暂停项目
  project import FILE                           导入 ZIP
  project activate PROJECT --source-stopped      确认源实例已停用后接管

  script list PROJECT                           列出脚本
  script get PROJECT NAME                       查看脚本
  script versions PROJECT NAME                  历史版本列表
  script version PROJECT NAME N                 指定版本的配置和源码
  script put PROJECT NAME [--file FILE] [--path PATH] [--goal TEXT]
      [--version N] [--repair[=false]] [--retry-safe] [--timeout SECONDS]
      有文件就发布，只有目标则首次触发时开发，否则从项目路径发布。有目标默认开启修复。
      脚本执行超时默认为 1800 秒，--timeout 可设为 1 至 86400 秒。
  script disable PROJECT NAME --version N       停用脚本
  script run PROJECT NAME [--key KEY] [--data JSON] [--thread NAME]
      [--wait] [--stdout] [--timeout SECONDS]   触发一次，--stdout 等待并只写原始标准输出
      指定 --wait 或 --stdout 时默认等待 600 秒。--timeout 只调整等待时间。
  event list PROJECT                            列出事件
  event send PROJECT JSON                        提交事件
  event get|retry PROJECT EVENT_ID               查看或手动重试
  event wait PROJECT EVENT_ID [--stdout] [--timeout SECONDS]
      默认等待 600 秒。等待人工、失败、抑制或超时均停止等待，不重发。
      同项目会话中 script run 和 timer add 默认使用 BATON_THREAD_ID，其他项目默认 main。
      不能等待本项目未完成的事件。请异步提交脚本，省略 --wait 和 --stdout。
  thread get PROJECT THREAD                      查看线程
  question list PROJECT [--state STATE]          按 open、answered、dismissed、expired 或 superseded 筛选
  question answer PROJECT QUESTION_ID JSON       提交含问题 ID、版本和答案的完整 JSON
  question dismiss PROJECT QUESTION_ID [--reason TEXT]

  file list PROJECT                              列出文件
  file get PROJECT PATH                          读文件
  file put PROJECT PATH --file FILE --revision N 按项目版本写文件
  memory get PROJECT KEY                         读记忆
  memory patch PROJECT KEY JSON                  更新记忆
  memory delete PROJECT KEY --revision N         归档记忆
  timer list PROJECT                             列出定时器
  timer add PROJECT KEY [--script NAME] [--instruction TEXT] [--thread NAME]
      (--daily HH:MM | --at RFC3339 [--every SECONDS])
      默认以脚本名作指令，未指定脚本时须填写指令。周期至少 60 秒。
  timer replace PROJECT KEY JSON                 提交完整安排和原版本
  timer cancel PROJECT KEY --version N           取消定时器
  run list PROJECT                               列出运行
  run get PROJECT RUN_ID                         运行详情
  run draft PROJECT RUN_ID PATH                  读取草稿
  work list PROJECT                              查看长程工作
  work create PROJECT JSON                       创建长程工作
  work dispatch [PROJECT] --goal TEXT --output artifacts/FILE --contains TEXT
      [--steps 4] [--id ID] [--thread NAME]
      [--profile NAME] [--agent NAME] [--model NAME] [--effort NAME]
                                                创建异步分段任务（不等待，默认当前同项目线程或 chat）
  work tune PROJECT WORK_ID --config-version N
      [--profile NAME] [--agent NAME] [--model NAME] [--effort NAME] | --inherit
                                                调整任务执行配置（--inherit 清除覆盖）
  work cancel PROJECT WORK_ID                    取消长程工作
  chat send [PROJECT] (--text TEXT | --file FILE | --image FILE | --image-id ID ...)
      [--agent NAME] [--profile NAME] [--model NAME] [--effort NAME] [--thread NAME] [--key KEY] [--steer-run ID]
                                                发送 Chat 消息（最多 4 张图，异步入队，默认 chat，key 自动生成）
  chat history [PROJECT] [--thread NAME]         查看线程历史、当前管理运行和待处理队列（默认 chat）
  chat sessions [PROJECT]                        列出 Chat 会话（无参数优先当前项目，否则全局）
  chat session [PROJECT] THREAD                  查看 Chat 会话摘要（core.ChatSession JSON）
  chat resume [PROJECT] THREAD [--text TEXT | --file FILE | --image FILE | --image-id ID ...]
      [--agent NAME] [--profile NAME] [--model NAME] [--effort NAME] [--thread NAME] [--key KEY] [--steer-run ID]
                                                恢复会话，发送时沿用 chat_agent 及 execution，以位置参数 THREAD 为准
                                                无文本或图片时只查看该线程历史
      send 和 resume 默认排队之后发送。--steer-run 指定同线程当前管理运行，尝试插话，未接收则排队。
  chat pull [PROJECT] [--run ID]                仅管理 Chat 领取本轮插话，默认使用同项目 BATON_RUN_ID
  chat queue [PROJECT] --thread NAME --event ID --action edit|cancel|now
      edit 用 --text TEXT 或 --file FILE 替换全文，保留图片。cancel 取消排队。
      now 必须指定 --run ID，停止当前回复并将消息置顶。仅能操作同线程尚未领取的消息。
  image upload PROJECT FILE                      上传 PNG/JPEG/GIF/WebP 图片（普通文件，最多 8 MiB）
  image list PROJECT                             列出项目图片
  image download PROJECT ID --out FILE           下载原图（独占创建，校验摘要，最多 8 MiB）
  outbox list PROJECT                            查看出站消息
  operation list PROJECT                         核对外部操作
  operation reconcile PROJECT OP_ID --receipt TEXT
`

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,63}$`)

// 参数仅含项目、可选的资源 ID 和完整 JSON 的接口。
var routes = map[string]struct {
	method, path string
	body         bool
}{
	"project status":  {"GET", "/status", false},
	"project pause":   {"POST", "/pause", false},
	"project resume":  {"POST", "/resume", false},
	"project export":  {"POST", "/export", false},
	"script list":     {"GET", "/scripts", false},
	"script get":      {"GET", "/scripts/{id}", false},
	"script versions": {"GET", "/scripts/{id}/versions", false},
	"event list":      {"GET", "/events", false},
	"event get":       {"GET", "/events/{id}", false},
	"event send":      {"POST", "/events", true},
	"event retry":     {"POST", "/events/{id}/retry", false},
	"thread get":      {"GET", "/threads/{id}", false},
	"question get":    {"GET", "/questions/{id}", false},
	"question answer": {"POST", "/questions/{id}/answer", true},
	"file list":       {"GET", "/files", false},
	"memory get":      {"GET", "/memories/{id}", false},
	"memory patch":    {"PATCH", "/memories/{id}", true},
	"timer list":      {"GET", "/timers", false},
	"timer replace":   {"PATCH", "/timers/{id}", true},
	"run list":        {"GET", "/runs", false},
	"run get":         {"GET", "/runs/{id}", false},
	"work list":       {"GET", "/work", false},
	"work create":     {"POST", "/work", true},
	"work cancel":     {"DELETE", "/work/{id}", false},
	"outbox list":     {"GET", "/outbox", false},
	"operation list":  {"GET", "/operations", false},
}

func (c *client) command(args []string) error {
	if len(args) > 0 && args[0] == "signal" {
		return c.signalCommand(args[1:])
	}
	if len(args) > 0 && args[0] == "wakeup" {
		return c.wakeupCommand(args[1:])
	}
	if len(args) > 0 && args[0] == "task" {
		return c.taskCommand(args[1:])
	}
	if len(args) > 0 && args[0] == "sessions" {
		args = append([]string{"chat"}, args...)
	}
	if len(args) >= 2 {
		switch cmd := args[0] + " " + args[1]; cmd {
		case "project overview":
			return c.projectOverview(args[2:])
		case "skill show":
			if len(args) != 2 {
				return errUsage
			}
			return c.send("GET", "/skill", nil)
		case "question ask":
			return c.ask(args[2:])
		case "chat send":
			return c.chatSend(args[2:])
		case "chat pull":
			return c.chatPull(args[2:])
		case "chat queue":
			return c.chatQueue(args[2:])
		case "chat history":
			return c.chatHistory(args[2:])
		case "chat sessions":
			return c.chatSessions(args[2:])
		case "chat session":
			return c.chatSession(args[2:])
		case "chat resume":
			return c.chatResume(args[2:])
		case "image upload":
			return c.imageUpload(args[2:])
		case "image list":
			return c.imageList(args[2:])
		case "image download":
			return c.imageDownload(args[2:])
		case "work dispatch":
			return c.workDispatch(args[2:])
		case "message send", "run silent", "work checkpoint", "work complete", "operation execute":
			return c.submit(cmd, args[2:])
		}
	}
	switch args[0] {
	case "context":
		return c.showContext(args[1:])
	case "api":
		return c.api(args[1:])
	case "models", "quota":
		path := "/agents/" + args[0]
		if len(args) == 2 && args[1] != "" && !strings.HasPrefix(args[1], "-") {
			path += "?provider=" + url.QueryEscape(args[1])
		} else if len(args) != 1 {
			return errUsage
		}
		return c.send("GET", path, nil)
	case "health", "agents":
		if len(args) != 1 {
			return errUsage
		}
		return c.send("GET", "/"+args[0], nil)
	}
	if len(args) == 2 && args[0] == "project" && args[1] == "list" {
		return c.send("GET", "/projects", nil)
	}
	if len(args) == 2 && env("PROJECT_ID") != "" {
		switch args[0] + " " + args[1] {
		case "env list", "skill list", "mcp list", "profile list", "profile inspect":
			args = append(args, env("PROJECT_ID"))
		}
	}
	if len(args) < 3 {
		return errUsage
	}
	cmd, project, args := args[0]+" "+args[1], args[2], args[3:]
	if cmd == "project import" && len(args) == 0 {
		return c.importZIP("/imports", project)
	}
	if !idPattern.MatchString(project) {
		return fmt.Errorf("无效项目 ID，%w", errUsage)
	}
	p := "/projects/" + project
	if cmd == "profile tune" {
		return c.profileTune(project, args)
	}
	if handled, err := c.runtimeCommand(project, cmd, args); handled {
		return err
	}
	if cmd == "question answer" && len(args) > 1 && strings.HasPrefix(args[1], "--") {
		return c.answer(project, args[0], args[1:])
	}
	if r, ok := routes[cmd]; ok {
		if strings.Contains(r.path, "{id}") {
			if len(args) == 0 || !idPattern.MatchString(args[0]) {
				return errUsage
			}
			r.path = strings.Replace(r.path, "{id}", args[0], 1)
			args = args[1:]
		}
		if !r.body && len(args) == 0 {
			return c.send(r.method, p+r.path, nil)
		}
		if r.body && len(args) == 1 {
			b, err := c.jsonArg(args[0])
			if err != nil {
				return err
			}
			return c.send(r.method, p+r.path, b)
		}
		return errUsage
	}

	f := flags()
	switch cmd {
	case "project create":
		title := f.String("title", "", "")
		goal := f.String("goal", "", "")
		agent := f.String("agent", "", "")
		zone := f.String("timezone", "", "")
		if err := parse(f, args); err != nil {
			return err
		}
		if *title == "" || *goal == "" {
			return fmt.Errorf("创建项目需要 --title 和 --goal，%w", errUsage)
		}
		body := object{"project_id": project, "title": *title, "goal": *goal}
		if *agent != "" {
			body["agent"] = *agent
		}
		if *zone != "" {
			body["timezone"] = *zone
		}
		return c.send("POST", "/projects", body)
	case "project activate":
		stopped := f.Bool("source-stopped", false, "")
		if parse(f, args) != nil || !*stopped {
			return fmt.Errorf("请在源实例停用后显式传入 --source-stopped，%w", errUsage)
		}
		return c.send("POST", p+"/activate", object{"source_stopped": true})
	case "question list":
		state := f.String("state", "", "")
		if err := parse(f, args); err != nil {
			return err
		}
		path := p + "/questions"
		switch *state {
		case "":
		case "open", "answered", "dismissed", "expired", "superseded":
			path += "?state=" + *state
		default:
			return errUsage
		}
		return c.send("GET", path, nil)
	case "file get", "file put":
		if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
			return errUsage
		}
		path := p + "/file?path=" + url.QueryEscape(args[0])
		if cmd == "file get" {
			if len(args) != 1 {
				return errUsage
			}
			return c.send("GET", path, nil)
		}
		name := f.String("file", "", "")
		rev := f.Int64("revision", -1, "")
		if parse(f, args[1:]) != nil || *name == "" || *rev < 1 {
			return fmt.Errorf("写文件需要 --file 和正整数 --revision，%w", errUsage)
		}
		b, err := c.readText(*name, fileLimit)
		if err != nil {
			return err
		}
		return c.send("PUT", path, object{"content": string(b), "expected_revision": *rev})
	}

	if len(args) == 0 || !idPattern.MatchString(args[0]) {
		return errUsage
	}
	id, args := args[0], args[1:]
	switch cmd {
	case "project agent":
		if len(args) == 0 {
			return c.send("PUT", p+"/agent", object{"agent": id})
		}
	case "script put":
		return c.putScript(p, id, args)
	case "script version":
		if len(args) != 1 {
			return errUsage
		}
		v, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil || v <= 0 {
			return errUsage
		}
		return c.send("GET", fmt.Sprintf("%s/scripts/%s/versions/%d", p, id, v), nil)
	case "script run", "event wait":
		return c.runOrWait(p, id, cmd == "script run", args)
	case "question dismiss":
		reason := f.String("reason", "", "")
		if err := parse(f, args); err != nil {
			return err
		}
		body := object{}
		if *reason != "" {
			body["reason"] = *reason
		}
		return c.send("POST", p+"/questions/"+id+"/dismiss", body)
	case "work tune":
		return c.workTune(p, id, args)
	case "operation reconcile":
		receipt := f.String("receipt", "", "")
		if parse(f, args) != nil || *receipt == "" {
			return fmt.Errorf("需要非空 --receipt，%w", errUsage)
		}
		return c.send("POST", p+"/operations/"+id+"/reconcile", object{"receipt": *receipt})
	case "timer add":
		return c.addTimer(p, id, args)
	case "script disable", "timer cancel", "memory delete":
		resource, opt, query := "scripts", "version", "version"
		if cmd == "timer cancel" {
			resource = "timers"
		} else if cmd == "memory delete" {
			resource, opt, query = "memories", "revision", "expected_revision"
		}
		version := f.Int64(opt, -1, "")
		if parse(f, args) != nil || *version < 1 {
			return fmt.Errorf("--%s 需要正整数，%w", opt, errUsage)
		}
		path := fmt.Sprintf("%s/%s/%s?%s=%d", p, resource, id, query, *version)
		return c.send("DELETE", path, nil)
	case "run draft":
		if len(args) == 1 && strings.TrimSpace(args[0]) != "" {
			return c.send("GET", p+"/runs/"+id+"/draft?path="+url.QueryEscape(args[0]), nil)
		}
	}
	return errUsage
}

func (c *client) putScript(p, name string, args []string) error {
	f := flags()
	file := f.String("file", "", "")
	path := f.String("path", "artifacts/"+name+".sh", "")
	goal := f.String("goal", "", "")
	version := f.Int64("version", 0, "")
	repair := f.Bool("repair", false, "")
	safe := f.Bool("retry-safe", false, "")
	timeout := f.Int("timeout", 0, "")
	if err := parse(f, args); err != nil {
		return err
	}
	if *version < 0 || (specified(f, "timeout") && (*timeout <= 0 || *timeout > 86400)) {
		return fmt.Errorf("版本须非负，超时范围为 1 至 86400 秒，%w", errUsage)
	}
	if !specified(f, "repair") {
		*repair = *goal != ""
	}
	body := object{
		"path": *path, "expected_version": *version, "auto_repair": *repair, "retry_safe": *safe,
	}
	if *goal != "" {
		body["goal"] = *goal
	}
	if *timeout > 0 {
		body["timeout_seconds"] = *timeout
	}
	if *file != "" {
		b, err := c.readText(*file, fileLimit)
		if err != nil {
			return err
		}
		// 空文件仍有 content。省略该字段会改变服务端的发布方式。
		body["content"] = string(b)
	}
	if run := taskSessionRun(strings.TrimPrefix(p, "/projects/")); run != "" {
		body["run_id"] = run
	}
	return c.send("PUT", p+"/scripts/"+name, body)
}

func (c *client) addTimer(p, key string, args []string) error {
	f := flags()
	script := f.String("script", "", "")
	thread := f.String("thread", defaultThread(p), "")
	instruction := f.String("instruction", "", "")
	daily := f.String("daily", "", "")
	at := f.String("at", "", "")
	every := f.Int64("every", 0, "")
	if err := parse(f, args); err != nil {
		return err
	}
	if !idPattern.MatchString(*thread) || (*script != "" && !idPattern.MatchString(*script)) {
		return errUsage
	}
	if *instruction == "" {
		*instruction = *script
	}
	if *instruction == "" || (*daily == "") == (*at == "") {
		return fmt.Errorf("需要脚本或指令，并在 --daily 和 --at 中选择一项，%w", errUsage)
	}
	body := object{"key": key, "thread_id": *thread, "instruction": *instruction}
	if *script != "" {
		body["script_id"] = *script
	}
	if *daily != "" {
		if _, err := time.Parse("15:04", *daily); err != nil || len(*daily) != 5 || specified(f, "every") {
			return fmt.Errorf("--daily 使用 HH:MM，不能带 --every，%w", errUsage)
		}
		body["daily"] = *daily
	} else {
		if _, err := time.Parse(time.RFC3339, *at); err != nil {
			return fmt.Errorf("--at 需要 RFC3339 时间，%w", errUsage)
		}
		body["due_at"] = *at
		if specified(f, "every") {
			if *every < 60 || *every > 31536000 {
				return fmt.Errorf("--every 范围为 60 至 31536000 秒，%w", errUsage)
			}
			body["every_seconds"] = *every
		}
	}
	return c.send("POST", p+"/timers", body)
}

func (c *client) runOrWait(p, id string, submit bool, args []string) error {
	f := flags()
	stdout := f.Bool("stdout", false, "")
	timeout := f.Int64("timeout", 600, "")
	var key, data, thread string
	var wait bool
	if submit {
		f.StringVar(&key, "key", "", "")
		f.StringVar(&data, "data", "{}", "")
		f.StringVar(&thread, "thread", defaultThread(p), "")
		f.BoolVar(&wait, "wait", false, "")
	}
	if err := parse(f, args); err != nil {
		return err
	}
	if *timeout <= 0 || *timeout > (1<<63-1)/int64(time.Second) {
		return fmt.Errorf("--timeout 需要有效的正秒数，%w", errUsage)
	}
	if submit {
		if !idPattern.MatchString(thread) {
			return errUsage
		}
		if (wait || *stdout) && inCurrentSession(p) {
			return fmt.Errorf("当前项目需在本轮结束后才会执行脚本，请异步提交，%w", errUsage)
		}
		if !wait && !*stdout && specified(f, "timeout") {
			return fmt.Errorf("等待超时需配合 --wait 或 --stdout，%w", errUsage)
		}
		payload, err := c.jsonArg(data)
		if err != nil {
			return err
		}
		if !bytes.HasPrefix(bytes.TrimSpace(payload), []byte("{")) {
			return fmt.Errorf("--data 需要 JSON 对象，%w", errUsage)
		}
		if key == "" {
			key = rand.Text()
		}
		// source 是事件去重键的一部分，新旧命令必须保持一致。
		body := object{
			"script_id": id, "type": "script.run", "thread_id": thread,
			"source": "ao", "source_event_id": key, "payload": payload,
		}
		if !wait && !*stdout {
			return c.send("POST", p+"/events", body)
		}
		var receipt struct {
			EventID string `json:"event_id"`
		}
		if _, err := c.readJSON(context.Background(), "POST", p+"/events", body, &receipt); err != nil {
			return err
		}
		if !idPattern.MatchString(receipt.EventID) {
			return errors.New("受理回执缺少有效 event_id，请核对事件列表，勿重复提交")
		}
		id = receipt.EventID
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*timeout)*time.Second)
	defer cancel()
	if err := c.wait(ctx, p, id, *stdout); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("等待事件 %s 超时，可用 baton event wait 继续查询", id)
		}
		return fmt.Errorf("事件 %s，%w", id, err)
	}
	return nil
}

// 投递完成后只做 GET，等待人工或失败时由调用方决定下一步。
func (c *client) wait(ctx context.Context, p, id string, stdout bool) error {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		var event struct {
			State string `json:"state"`
			RunID string `json:"last_run_id"`
			Error string `json:"error"`
		}
		_, err := c.readJSON(ctx, "GET", p+"/events/"+id, nil, &event)
		if err != nil {
			return err
		}
		switch event.State {
		case "pending", "claimed":
			if inCurrentSession(p) {
				return fmt.Errorf("当前项目的事件尚未完成（%s），本轮结束前不能等待，请用 baton event get 查询", event.State)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
			}
		case "consumed":
			if !idPattern.MatchString(event.RunID) {
				return errors.New("事件已处理，但缺少有效 last_run_id")
			}
			return c.result(ctx, p, event.RunID, stdout)
		case "failed", "suppressed", "waiting_human":
			reason := map[string]string{"failed": "执行失败", "suppressed": "事件已被抑制", "waiting_human": "等待人工答复"}
			run := ""
			if idPattern.MatchString(event.RunID) {
				run = "，运行 " + event.RunID
			}
			return fmt.Errorf("%s（%s）%s%s", reason[event.State], event.State, run, detail(event.Error))
		default:
			return errors.New("事件状态缺失或未知，已停止等待")
		}
	}
}

func (c *client) result(ctx context.Context, p, id string, stdout bool) error {
	var run struct {
		State     string `json:"state"`
		Stdout    string `json:"stdout"`
		Truncated bool   `json:"truncated"`
		ExitCode  *int   `json:"exit_code"`
		Error     string `json:"error"`
	}
	b, err := c.readJSON(ctx, "GET", p+"/runs/"+id, nil, &run)
	if err != nil {
		return fmt.Errorf("读取运行 %s 失败，%w", id, err)
	}
	if run.ExitCode != nil && *run.ExitCode != 0 {
		return fmt.Errorf("运行 %s 失败，exit_code=%d%s", id, *run.ExitCode, detail(run.Error))
	}
	if run.State == "failed" || run.Error != "" {
		return fmt.Errorf("运行 %s 失败%s", id, detail(run.Error))
	}
	if stdout {
		if run.Truncated {
			return fmt.Errorf("运行 %s 输出已截断，请读取运行详情", id)
		}
		_, err = io.WriteString(c.out, run.Stdout)
	} else {
		_, err = c.out.Write(b)
	}
	return err
}
