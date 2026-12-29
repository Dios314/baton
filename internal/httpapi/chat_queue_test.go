package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"alwayson/internal/core"
)

type queueHost struct {
	*apiHost
	started chan string
	release chan struct{}
}

func (h *queueHost) Run(ctx context.Context, in core.Turn, tools *core.Tools) (core.Output, error) {
	if in.Event.Key == "first" || in.Event.Key == "stop" {
		if err := tools.BeginExternal(); err != nil {
			return core.Output{}, err
		}
		defer tools.BindSession(ctx, in, func(*core.Tools) error { return nil })()
		select {
		case h.started <- in.RunID:
		case <-ctx.Done():
			return core.Output{}, ctx.Err()
		}
		select {
		case <-h.release:
		case <-ctx.Done():
			return core.Output{}, ctx.Err()
		}
	}
	return core.Output{Outcome: "send", Message: in.Event.Key}, nil
}

func TestChatQueueHTTP(t *testing.T) {
	host := &queueHost{&apiHost{infos: apiChatInfos()}, make(chan string), make(chan struct{}, 1)}
	srv, _, stop := serveAgent(t, t.TempDir(), host)
	defer stop()
	root := srv.URL + "/api/projects"
	req(t, "POST", root, Create{ID: "p", Title: "Chat"}, 200)
	base := root + "/p"
	chat := base + "/chat"
	post := func(path string, body any) core.Entry {
		t.Helper()
		var e core.Entry
		if err := json.Unmarshal(req(t, "POST", chat+path, body, 200), &e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	start := func(key string) string {
		t.Helper()
		post("", core.ChatInput{Thread: "custom", Key: key, Text: key})
		select {
		case id := <-host.started:
			return id
		case <-time.After(5 * time.Second):
			t.Fatal("no active run")
		}
		return ""
	}
	run := start("first")
	later := post("", core.ChatInput{Thread: "custom", Key: "later", Text: "private"})
	steer := post("", map[string]string{"thread_id": "custom", "key": "extra", "text": "extra", "steer_run_id": run})
	view := read[core.Thread](t, base+"/threads/custom")
	if view.ActiveChatRunID != run || len(view.ChatQueue) != 2 || view.ChatQueue[0].ID != later.ID ||
		view.ChatQueue[1].SteerRun != run || len(view.Events) != 1 {
		t.Fatal(view)
	}
	if raw := req(t, "GET", base+"/context?run_id="+run, nil, 200); bytes.Contains(raw, []byte("private")) {
		t.Fatal("ordinary queued message in live context")
	}
	req(t, "POST", chat+"/queue", map[string]string{"thread_id": "custom", "event_id": later.ID, "action": "now"}, 400)
	req(t, "POST", chat+"/queue", map[string]string{"thread_id": "wrong", "event_id": later.ID, "action": "cancel"}, 409)
	req(t, "POST", chat+"/queue", map[string]string{"thread_id": "custom", "event_id": later.ID, "action": "edit"}, 400)
	edit := post("/queue", map[string]string{"thread_id": "custom", "event_id": steer.ID, "action": "edit", "text": "updated"})
	if edit.Payload["text"] != "updated" || edit.SteerRun != run {
		t.Fatal(edit)
	}
	req(t, "POST", chat+"/pull", map[string]string{"run_id": "other"}, 409)
	req(t, "POST", chat+"/pull", map[string]string{"run_id": run, "thread_id": "custom"}, 400)
	req(t, "POST", chat+"/pull", map[string]string{}, 400)
	pull := map[string]string{"run_id": run}
	var batch []core.Entry
	raw := req(t, "POST", chat+"/pull", pull, 200)
	if err := json.Unmarshal(raw, &batch); err != nil || len(batch) != 1 || batch[0].ID != steer.ID ||
		batch[0].Payload["text"] != "updated" || bytes.Contains(raw, []byte("chat_input_hash")) {
		t.Fatal(err, batch)
	}
	if raw = req(t, "POST", chat+"/pull", pull, 200); string(bytes.TrimSpace(raw)) != "[]" {
		t.Fatal(string(raw))
	}
	req(t, "POST", chat+"/queue", map[string]string{"thread_id": "custom", "event_id": steer.ID, "action": "cancel"}, 409)
	post("/queue", map[string]string{"thread_id": "custom", "event_id": later.ID, "action": "cancel"})
	req(t, "POST", base+"/runs/"+run+"/actions", core.RunAction{Action: "send", Message: "ok"}, 200)
	req(t, "POST", chat+"/pull", pull, 409)
	host.release <- struct{}{}
	idle(t, base, 0)
	if e := read[core.Entry](t, base+"/events/"+steer.ID); e.State != "consumed" || e.LastRun != run || e.SteerRun != run {
		t.Fatal(e)
	}

	run = start("stop")
	next := post("", core.ChatInput{Thread: "custom", Key: "replacement", Text: "new"})
	post("/queue", map[string]string{"thread_id": "custom", "event_id": next.ID, "action": "now", "run_id": run})
	idle(t, base, 0)
	if r := read[core.Run](t, base+"/runs/"+run); r.State != "interrupted" {
		t.Fatal(r)
	}
	view = read[core.Thread](t, base+"/threads/custom")
	if view.ActiveChatRunID != "" || len(view.ChatQueue) != 0 || len(view.Messages) != 2 || view.Messages[0].Text != "replacement" {
		t.Fatal(view)
	}
}
