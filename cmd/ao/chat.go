package main

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"strings"
)

// chatSend posts an asynchronous user message to the fixed project chat endpoint.
// It never waits for a run or an answer.
func (c *client) chatSend(args []string) error {
	project, _, _, rest, err := target(args)
	if err != nil {
		return err
	}
	f := flags()
	text := f.String("text", "", "")
	file := f.String("file", "", "")
	agent := f.String("agent", "", "")
	thread := f.String("thread", "chat", "")
	key := f.String("key", "", "")
	if err := parse(f, rest); err != nil {
		return err
	}
	if (*text == "") == (*file == "") || !idPattern.MatchString(*thread) {
		return errUsage
	}
	if *file != "" {
		b, err := c.readText(*file, fileLimit)
		if err != nil {
			return err
		}
		*text = string(b)
	}
	if strings.TrimSpace(*text) == "" {
		return errUsage
	}
	if *key == "" {
		*key = rand.Text()
	}
	body := object{"thread_id": *thread, "key": *key, "text": *text}
	if *agent != "" {
		body["agent"] = *agent
	}
	return c.send("POST", "/projects/"+project+"/chat", body)
}

func (c *client) chatHistory(args []string) error {
	project, _, _, rest, err := target(args)
	if err != nil {
		return err
	}
	f := flags()
	thread := f.String("thread", "chat", "")
	if err := parse(f, rest); err != nil {
		return err
	}
	if !idPattern.MatchString(*thread) {
		return errUsage
	}
	return c.send("GET", "/projects/"+project+"/threads/"+*thread, nil)
}

func artifactPath(path string) bool {
	name, ok := strings.CutPrefix(path, "artifacts/")
	return ok && idPattern.MatchString(name)
}

// dispatchID derives a stable short work ID from the current event so that a
// retried dispatch in the same project session reuses the same idempotency key.
func dispatchID(eventID string) string {
	sum := sha256.Sum256([]byte(eventID))
	return fmt.Sprintf("dispatch-%x", sum[:8])
}

func (c *client) workDispatch(args []string) error {
	project, _, _, rest, err := target(args)
	if err != nil {
		return err
	}
	f := flags()
	goal := f.String("goal", "", "")
	output := f.String("output", "", "")
	contains := f.String("contains", "", "")
	steps := f.Int("steps", 4, "")
	id := f.String("id", "", "")
	thread := f.String("thread", "", "")
	if err := parse(f, rest); err != nil {
		return err
	}
	if strings.TrimSpace(*goal) == "" || strings.TrimSpace(*contains) == "" || !artifactPath(*output) {
		return errUsage
	}
	if *steps < 1 || *steps > 100 {
		return fmt.Errorf("--steps 范围为 1 至 100，%w", errUsage)
	}
	sameProject := project == env("PROJECT_ID")
	if *thread == "" {
		*thread = "chat"
		if sameProject && env("THREAD_ID") != "" {
			*thread = env("THREAD_ID")
		}
	}
	if !idPattern.MatchString(*thread) {
		return fmt.Errorf("线程 ID 无效，%w", errUsage)
	}
	if *id == "" {
		if sameProject && env("EVENT_ID") != "" {
			*id = dispatchID(env("EVENT_ID"))
		} else {
			*id = rand.Text()
		}
	}
	if !idPattern.MatchString(*id) {
		return fmt.Errorf("任务 ID 无效，%w", errUsage)
	}
	body := object{
		"work_id": *id, "thread_id": *thread, "goal": *goal,
		"output": *output, "must_contain": *contains, "max_steps": *steps,
	}
	return c.send("POST", "/projects/"+project+"/work", body)
}
