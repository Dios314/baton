package main

import (
	"context"
	"fmt"
	"strings"
)

type chatSessionSummary struct {
	ProjectID string     `json:"project_id"`
	Thread    string     `json:"thread_id"`
	Agent     string     `json:"chat_agent"`
	Execution *execution `json:"execution,omitempty"`
}

// chatSessions lists Chat sessions, preferring the current project when no
// project argument is supplied.
func (c *client) chatSessions(args []string) error {
	if len(args) == 0 {
		project := env("PROJECT_ID")
		if project == "" {
			return c.send("GET", "/chat/sessions", nil)
		}
		if !idPattern.MatchString(project) {
			return fmt.Errorf("无效项目 ID，%w", errUsage)
		}
		return c.send("GET", "/projects/"+project+"/chat/sessions", nil)
	}
	if len(args) != 1 || strings.HasPrefix(args[0], "-") || !idPattern.MatchString(args[0]) {
		return errUsage
	}
	return c.send("GET", "/projects/"+args[0]+"/chat/sessions", nil)
}

// chatSessionArgs resolves the optional PROJECT that may precede the required
// THREAD argument.
func chatSessionArgs(args []string) (project, thread string, err error) {
	switch len(args) {
	case 1:
		project, thread = env("PROJECT_ID"), args[0]
	case 2:
		project, thread = args[0], args[1]
	default:
		return "", "", errUsage
	}
	if strings.HasPrefix(project, "-") || !idPattern.MatchString(project) {
		return "", "", fmt.Errorf("需要项目 ID 或有效的会话环境，%w", errUsage)
	}
	if strings.HasPrefix(thread, "-") || !idPattern.MatchString(thread) {
		return "", "", errUsage
	}
	return project, thread, nil
}

func (c *client) chatSession(args []string) error {
	project, thread, err := chatSessionArgs(args)
	if err != nil {
		return err
	}
	return c.send("GET", "/projects/"+project+"/chat/sessions/"+thread, nil)
}

// chatResume validates that the project session exists, then either shows its
// thread history or sends a message through chatSend using the session's
// chat_agent unless explicitly overridden.
func (c *client) chatResume(args []string) error {
	var positional []string
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		positional = append(positional, args[0])
		args = args[1:]
	}
	project, thread, err := chatSessionArgs(positional)
	if err != nil {
		return err
	}
	return c.sendToChat(project, thread, args)
}

func (c *client) resumeSummary(project, thread string) (chatSessionSummary, error) {
	var s chatSessionSummary
	if _, err := c.readJSON(context.Background(), "GET", "/projects/"+project+"/chat/sessions/"+thread, nil, &s); err != nil {
		return s, err
	}
	if s.ProjectID != project || s.Thread != thread {
		return s, fmt.Errorf("返回会话与请求不符")
	}
	if s.Agent == "" {
		s.Agent = "default"
	}
	return s, nil
}
