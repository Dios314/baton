package main

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
)

type imageRef struct {
	file string
	id   string
	isID bool
}

// imageRefFlag keeps repeated --image and --image-id flags in command-line
// order while sharing one slice.
type imageRefFlag struct {
	refs *[]imageRef
	isID bool
}

func (f imageRefFlag) String() string {
	if f.refs != nil && len(*f.refs) > 0 {
		return "image"
	}
	return ""
}

func (f imageRefFlag) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return errUsage
	}
	if f.isID {
		*f.refs = append(*f.refs, imageRef{id: v, isID: true})
	} else {
		*f.refs = append(*f.refs, imageRef{file: v})
	}
	return nil
}

// chatSend posts an asynchronous user message to the fixed project chat endpoint.
// It never waits for a run or an answer.
func (c *client) chatSend(args []string) error {
	project, _, _, rest, err := target(args)
	if err != nil {
		return err
	}
	return c.sendToChat(project, "", rest)
}

// Parse and stage text and attachments once, including on resume.
func (c *client) sendToChat(project, resume string, rest []string) error {
	f := flags()
	text := f.String("text", "", "")
	file := f.String("file", "", "")
	agent := f.String("agent", "", "")
	thread := f.String("thread", "chat", "")
	key := f.String("key", "", "")
	var refs []imageRef
	f.Var(imageRefFlag{refs: &refs}, "image", "")
	f.Var(imageRefFlag{refs: &refs, isID: true}, "image-id", "")
	if err := parse(f, rest); err != nil {
		return err
	}
	if *text != "" && *file != "" {
		return errUsage
	}
	if *file != "" {
		b, err := c.readText(*file, fileLimit)
		if err != nil {
			return err
		}
		*text = string(b)
	}
	if *text != "" && strings.TrimSpace(*text) == "" {
		return errUsage
	}
	if !idPattern.MatchString(*thread) {
		return errUsage
	}
	if len(refs) > maxChatImages {
		return fmt.Errorf("一次最多发送 %d 张图片，%w", maxChatImages, errUsage)
	}
	if *text == "" && len(refs) == 0 && (resume == "" || len(rest) > 0) {
		return errUsage
	}

	type upload struct {
		name string
		data []byte
		mime string
	}
	uploads := make([]*upload, len(refs))
	for i, ref := range refs {
		if ref.isID {
			if !imageIDPattern.MatchString(ref.id) {
				return fmt.Errorf("图片 ID 无效，%w", errUsage)
			}
			continue
		}
		data, mime, err := readImageFile(ref.file)
		if err != nil {
			return err
		}
		uploads[i] = &upload{name: filepath.Base(ref.file), data: data, mime: mime}
	}
	if resume != "" {
		chosen, err := c.resumeAgent(project, resume)
		if err != nil {
			return err
		}
		if len(rest) == 0 {
			return c.send("GET", "/projects/"+project+"/threads/"+resume, nil)
		}
		*thread = resume
		if *agent == "" {
			*agent = chosen
		}
	}
	var images []string
	for i, ref := range refs {
		if ref.isID {
			images = append(images, ref.id)
			continue
		}
		info, _, err := c.putImage(project, uploads[i].name, uploads[i].data, uploads[i].mime)
		if err != nil {
			return err
		}
		images = append(images, info.ID)
	}
	if *key == "" {
		*key = rand.Text()
	}
	body := object{"thread_id": *thread, "key": *key, "text": *text}
	if *agent != "" {
		body["agent"] = *agent
	}
	if len(images) > 0 {
		body["images"] = images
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
