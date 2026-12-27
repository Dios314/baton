package main

import (
	"bytes"
	"fmt"
	"strings"
)

const signalHelp = `
  signal emit [PROJECT] --source SOURCE --type TYPE --key KEY [--data JSON]
      --data 为 JSON 对象，默认 {}。整个请求体最多 64 KiB。
      同一来源重试须复用原 key 和内容，项目默认取 BATON_PROJECT_ID。
      信号只匹配已有的 --on signal 规则，数据不能指定执行动作。
  signal list [PROJECT]                          列出已接收的信号
`

func (c *client) signalCommand(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	verb, args := args[0], args[1:]
	project := env("PROJECT_ID")
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		project, args = args[0], args[1:]
	}
	if !validToken(project) {
		return fmt.Errorf("需要项目 ID 或有效的会话环境，%w", errUsage)
	}
	path := "/projects/" + project + "/signals"
	switch verb {
	case "list":
		if len(args) != 0 {
			return errUsage
		}
		return c.send("GET", path, nil)
	case "emit":
		f := flags()
		source := f.String("source", "", "")
		typ := f.String("type", "", "")
		key := f.String("key", "", "")
		data := f.String("data", "{}", "")
		if err := parse(f, args); err != nil {
			return err
		}
		if !validToken(*source) || !validToken(*typ) || *key == "" {
			return fmt.Errorf("信号需要有效的 --source、--type 和 --key，%w", errUsage)
		}
		payload, err := c.jsonArg(*data)
		if err != nil {
			return err
		}
		if !bytes.HasPrefix(bytes.TrimSpace(payload), []byte("{")) {
			return fmt.Errorf("--data 需要 JSON 对象，%w", errUsage)
		}
		if run := taskSessionRun(project); run != "" {
			if !validToken(run) {
				return errUsage
			}
			path += "?run_id=" + run
		}
		return c.send("POST", path, object{
			"source": *source, "type": *typ, "source_event_id": *key, "payload": payload,
		})
	default:
		return errUsage
	}
}
