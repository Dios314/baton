package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

type values []string

func inCurrentSession(path string) bool {
	// Bash 执行环境有事件 ID，但可能没有运行 ID。
	return path == "/projects/"+env("PROJECT_ID") && (env("RUN_ID") != "" || env("EVENT_ID") != "")
}

func defaultThread(path string) string {
	if thread := env("THREAD_ID"); thread != "" && path == "/projects/"+env("PROJECT_ID") {
		return thread
	}
	return "main"
}

func (s *values) String() string { return strings.Join(*s, ",") }
func (s *values) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return errUsage
	}
	*s = append(*s, v)
	return nil
}

func target(args []string) (project, thread, run string, rest []string, err error) {
	project, thread, run = env("PROJECT_ID"), env("THREAD_ID"), env("RUN_ID")
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		if args[0] != project {
			thread, run = "", ""
		}
		project, args = args[0], args[1:]
	}
	if !idPattern.MatchString(project) {
		err = fmt.Errorf("需要项目 ID 或有效的会话环境，%w", errUsage)
	}
	return project, thread, run, args, err
}

// 项目摘要不携带当前线程和运行，两个入口只接受可选的项目 ID。
func (c *client) projectOverview(args []string) error {
	project := env("PROJECT_ID")
	if len(args) > 1 {
		return errUsage
	}
	if len(args) == 1 {
		project = args[0]
	}
	if !validToken(project) {
		return fmt.Errorf("需要项目 ID 或有效的会话环境，%w", errUsage)
	}
	return c.send("GET", "/projects/"+project+"/overview", nil)
}

func (c *client) showContext(args []string) error {
	if len(args) > 0 && args[0] == "--project" {
		return c.projectOverview(args[1:])
	}
	project, thread, run, rest, err := target(args)
	if err != nil {
		return err
	}
	f := flags()
	currentThread, currentRun := thread, run
	f.StringVar(&thread, "thread", thread, "")
	f.StringVar(&run, "run", run, "")
	if err = parse(f, rest); err != nil {
		return err
	}
	// 显式查询其他线程时，当前运行的快照不适用。反之亦然。
	if thread != currentThread && !specified(f, "run") {
		run = ""
	}
	if run != currentRun && !specified(f, "thread") {
		thread = ""
	}
	if (thread != "" && !idPattern.MatchString(thread)) || (run != "" && !idPattern.MatchString(run)) {
		return errUsage
	}
	query := url.Values{}
	if thread != "" {
		query.Set("thread", thread)
	}
	if run != "" {
		query.Set("run_id", run)
	}
	path := "/projects/" + project + "/context"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return c.send("GET", path, nil)
}

// ask supports a concise single question or a full card. The active run and
// thread come from the host, never from the card file.
func (c *client) ask(args []string) error {
	project, thread, run, rest, err := target(args)
	if err != nil {
		return err
	}
	if env("RUN_ID") != "" && project != env("PROJECT_ID") {
		return fmt.Errorf("会话只能在当前项目中提问，%w", errUsage)
	}
	f := flags()
	title := f.String("title", "", "")
	file := f.String("file", "", "")
	key := f.String("key", "", "")
	content := f.String("content", "", "")
	explain := f.String("content-file", "", "")
	multi := f.Bool("multiple", false, "")
	var opts, attachments values
	f.Var(&opts, "option", "")
	f.Var(&attachments, "attachment", "")
	f.StringVar(&thread, "thread", thread, "")
	f.StringVar(&run, "run", run, "")
	if err = parse(f, rest); err != nil {
		return err
	}
	if (thread != "" && !idPattern.MatchString(thread)) || (run != "" && !idPattern.MatchString(run)) {
		return errUsage
	}
	if (*title == "") == (*file == "") || *content != "" && *explain != "" || *file != "" && (specified(f, "multiple") || len(opts) > 0) || *file == "-" && *explain == "-" {
		return errUsage
	}
	body := object{}
	if *file != "" {
		b, err := c.readText(*file, jsonLimit)
		if err != nil {
			return err
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		if !json.Valid(b) || dec.Decode(&body) != nil || body == nil {
			return fmt.Errorf("无效的问题卡，%w", errUsage)
		}
		for k := range body {
			switch k {
			case "key", "context", "questions", "resume", "attachments", "remind_at", "expires_at":
			default:
				return fmt.Errorf("问题卡有未知字段，%w", errUsage)
			}
		}
		items, ok := body["questions"].([]any)
		if !ok || len(items) == 0 || len(items) > 10 {
			return fmt.Errorf("问题卡需要 1 至 10 道题，%w", errUsage)
		}
		seen := make(map[string]bool)
		for _, item := range items {
			q, ok := item.(map[string]any)
			id, _ := q["id"].(string)
			title, _ := q["title"].(string)
			if !ok || !idPattern.MatchString(id) || seen[id] || strings.TrimSpace(title) == "" {
				return fmt.Errorf("每道题需要独立的有效 ID 和非空标题，%w", errUsage)
			}
			seen[id] = true
			if _, exists := q["type"]; !exists {
				q["type"] = "text"
				if options, _ := q["options"].([]any); len(options) > 0 {
					q["type"] = "single"
				}
			}
			if _, exists := q["required"]; !exists {
				q["required"] = true
			}
		}
	} else {
		q := object{"id": "answer", "type": "text", "title": *title, "required": true}
		if len(opts) > 0 || *multi {
			if len(opts) < 2 || len(opts) > 6 {
				return fmt.Errorf("需要 2 至 6 个选项，%w", errUsage)
			}
			q["type"] = "single"
			if *multi {
				q["type"] = "multiple"
			}
			var options []object
			for i, label := range opts {
				options = append(options, object{"id": fmt.Sprintf("choice-%d", i+1), "label": label})
			}
			q["options"] = options
		}
		body["questions"] = []object{q}
	}
	if *explain != "" {
		b, e := c.readText(*explain, fileLimit)
		if e != nil {
			return e
		}
		*content = string(b)
	}
	if *content != "" {
		body["context"] = *content
	}
	if len(attachments) > 0 {
		body["attachments"] = attachments
	}
	if *key != "" {
		body["key"] = *key
	}
	if run != "" {
		body["run_id"] = run
	} else if body["key"] == nil {
		body["key"] = rand.Text()
	}
	if thread != "" {
		body["thread_id"] = thread
	}
	return c.send("POST", "/projects/"+project+"/questions", body)
}

func (c *client) submit(cmd string, args []string) error {
	f := flags()
	project := f.String("project", env("PROJECT_ID"), "")
	run := f.String("run", env("RUN_ID"), "")
	action := map[string]string{"message send": "send", "run silent": "silent", "work checkpoint": "checkpoint", "work complete": "complete", "operation execute": "execute"}[cmd]
	var text, file string
	key := "message"
	if action == "checkpoint" || action == "complete" {
		key = "summary"
	}
	if action != "silent" && action != "execute" {
		opt := "text"
		if key == "summary" {
			opt = key
		}
		f.StringVar(&text, opt, "", "")
		f.StringVar(&file, "file", "", "")
	}
	body := object{"action": action}
	suffix := "/actions"
	if action == "execute" {
		if len(args) < 2 || strings.TrimSpace(args[0]) == "" {
			return errUsage
		}
		b, err := c.jsonArg(args[1])
		if err != nil {
			return err
		}
		if !bytes.HasPrefix(bytes.TrimSpace(b), []byte("{")) {
			return errUsage
		}
		body = object{"key": args[0], "args": b}
		args = args[2:]
		suffix = "/operations"
	}
	if err := parse(f, args); err != nil {
		return err
	}
	if !idPattern.MatchString(*project) || !idPattern.MatchString(*run) || (*project != env("PROJECT_ID") && !specified(f, "run")) {
		return fmt.Errorf("此动作需要 BATON_PROJECT_ID 和 BATON_RUN_ID（兼容 AO_PROJECT_ID 和 AO_RUN_ID）或 --project 和 --run，%w", errUsage)
	}
	if action != "silent" && action != "execute" {
		if (text == "") == (file == "") {
			return errUsage
		}
		if file != "" {
			b, err := c.readText(file, fileLimit)
			if err != nil {
				return err
			}
			text = string(b)
		}
		if strings.TrimSpace(text) == "" {
			return errUsage
		}
		body[key] = text
	}
	return c.send("POST", "/projects/"+*project+"/runs/"+*run+suffix, body)
}

// Convenience form for one-item cards. Read the actual item ID and revision.
// Multi-item answers are supplied as complete JSON through the original route.
func (c *client) answer(project, id string, args []string) error {
	if !idPattern.MatchString(id) {
		return errUsage
	}
	f := flags()
	text := f.String("text", "", "")
	var selected values
	f.Var(&selected, "select", "")
	if parse(f, args) != nil || (*text == "" && len(selected) == 0) {
		return errUsage
	}
	seen := make(map[string]bool)
	for _, option := range selected {
		if !idPattern.MatchString(option) || seen[option] {
			return fmt.Errorf("请提供有效且不重复的选项 ID，%w", errUsage)
		}
		seen[option] = true
	}
	path := "/projects/" + project + "/questions/" + id
	var q struct {
		ID      string `json:"question_id"`
		Rev     int    `json:"question_rev"`
		Request struct {
			Items []struct {
				ID         string `json:"id"`
				Type       string `json:"type"`
				AllowOther *bool  `json:"allow_other"`
				Options    []struct {
					ID string `json:"id"`
				} `json:"options"`
			} `json:"questions"`
		} `json:"request"`
	}
	if _, err := c.readJSON(context.Background(), "GET", path, nil, &q); err != nil {
		return err
	}
	if q.ID != id || q.Rev < 1 || len(q.Request.Items) != 1 || !idPattern.MatchString(q.Request.Items[0].ID) {
		return fmt.Errorf("请按完整问题卡提交答案 JSON，%w", errUsage)
	}
	item := q.Request.Items[0]
	if item.Type == "text" && len(selected) > 0 ||
		item.Type == "single" && (len(selected) > 1 || len(selected) > 0 && *text != "") ||
		item.AllowOther != nil && !*item.AllowOther && *text != "" {
		return fmt.Errorf("答复与题型或自定义答案设置不符，%w", errUsage)
	}
	for _, option := range item.Options {
		delete(seen, option.ID)
	}
	if len(item.Options) > 0 && len(seen) > 0 {
		return fmt.Errorf("请使用卡片上的选项 ID，%w", errUsage)
	}
	choice := object{"id": item.ID}
	if *text != "" {
		choice["text"] = *text
	}
	if len(selected) > 0 {
		choice["selected"] = selected
	}
	return c.send("POST", path+"/answer", object{"question_id": id, "question_rev": q.Rev, "answers": []object{choice}})
}
