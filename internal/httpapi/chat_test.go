package httpapi

import (
	"alwayson/internal/core"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type apiHost struct {
	mu    sync.Mutex
	infos []core.AgentInfo
	fn    func(core.Turn, *core.Tools) (core.Output, error)
	turns []core.Turn
}

func (h *apiHost) Name() string           { return "codex" }
func (h *apiHost) Timeout() time.Duration { return time.Minute }
func (h *apiHost) Agents() []core.AgentInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]core.AgentInfo(nil), h.infos...)
}
func (h *apiHost) Run(_ context.Context, in core.Turn, tools *core.Tools) (core.Output, error) {
	h.mu.Lock()
	h.turns = append(h.turns, in)
	fn := h.fn
	h.mu.Unlock()
	return fn(in, tools)
}
func (h *apiHost) last() core.Turn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.turns[len(h.turns)-1]
}

func apiChatInfos() []core.AgentInfo {
	return []core.AgentInfo{
		{Name: "codex", Available: true, Model: "host-codex", Effort: "medium"},
		{Name: "claude", Available: true, Model: "host-claude", Effort: "high"},
		{Name: "qodercli", Available: false},
		{Name: "codebuddy", Available: true, Model: "host-cb"},
		{Name: "agy", Available: false},
	}
}

func serveAgent(t *testing.T, root string, a core.Agent) (*httptest.Server, *Service, func()) {
	t.Helper()
	s, err := New(root, a, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s.Handler(""))
	return server, s, func() { server.Close(); s.Close() }
}
func rawReq(t *testing.T, method, url string, body []byte, header map[string]string) (int, []byte) {
	t.Helper()
	r, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		r.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, out
}
func waitQuestion(t *testing.T, base string) core.Question {
	t.Helper()
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		st := read[core.Status](t, base+"/status")
		if st.Failed > 0 {
			t.Fatal(read[[]core.Run](t, base+"/runs"))
		}
		qs := read[[]core.Question](t, base+"/questions")
		if len(qs) == 1 && qs[0].State == "open" {
			return qs[0]
		}
	}
	t.Fatal("question did not appear")
	return core.Question{}
}

func TestChatUploadCannotInvalidateRunningTurn(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	host := &apiHost{infos: apiChatInfos(), fn: func(_ core.Turn, _ *core.Tools) (core.Output, error) {
		close(started)
		<-release
		return core.Output{Outcome: "send", Message: "ok"}, nil
	}}
	srv, _, stop := serveAgent(t, t.TempDir(), host)
	defer stop()
	releaseTurn := sync.OnceFunc(func() { close(release) })
	defer releaseTurn()
	base := srv.URL + "/api/projects/p"
	req(t, "POST", srv.URL+"/api/projects", Create{ID: "p", Title: "Chat"}, 200)
	file := base + "/file?path=inputs/chat-data.txt&if_idle=1"
	req(t, "PUT", file, map[string]any{"content": "first", "expected_revision": 1}, 200)
	req(t, "POST", base+"/chat", core.ChatInput{Key: "k", Text: "hello"}, 200)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not start")
	}
	req(t, "PUT", file, map[string]any{"content": "second", "expected_revision": 2}, 409)
	if status := read[core.Status](t, base+"/status"); status.Revision != 2 || status.Owner == "" {
		t.Fatalf("running turn affected: %+v", status)
	}
	releaseTurn()
}

func TestChatHTTPRouteAndValidation(t *testing.T) {
	demoURL, closeDemo2 := serve(t, t.TempDir())
	defer closeDemo2()
	health := read[map[string]any](t, demoURL+"/api/health")
	if health["chat"] != false {
		t.Fatalf("demo health chat = %v", health["chat"])
	}
	req(t, "POST", demoURL+"/api/projects", Create{ID: "d", Title: "Demo"}, 200)
	code, _ := rawReq(t, "POST", demoURL+"/api/projects/d/chat", []byte(`{"text":"hi","key":"k"}`), nil)
	if code != 404 && code != 405 {
		t.Fatalf("demo chat route status %d", code)
	}

	host := &apiHost{infos: apiChatInfos(), fn: func(in core.Turn, _ *core.Tools) (core.Output, error) {
		return core.Output{Outcome: "send", Message: "ok"}, nil
	}}
	srv, _, closeHost := serveAgent(t, t.TempDir(), host)
	defer closeHost()
	url := srv.URL + "/api"
	health = read[map[string]any](t, url+"/health")
	if health["chat"] != true {
		t.Fatalf("host health chat = %v", health["chat"])
	}
	req(t, "POST", url+"/projects", Create{ID: "chatp", Title: "Chat"}, 200)
	base := url + "/projects/chatp"
	for _, tc := range []struct {
		body []byte
		hdr  map[string]string
		want int
	}{
		{[]byte(`{"text":"   ","key":"blank"}`), nil, 400},
		{[]byte(`{"text":"hi"}`), nil, 400},
		{[]byte(`{"text":"hi","key":"bad","agent":"/usr/bin/codex"}`), nil, 400},
		{[]byte(`{"text":"hi","key":"bad2","agent":"others"}`), nil, 400},
		{[]byte(`{"text":"hi","key":"bad3","agent":"qodercli"}`), nil, 503},
		{[]byte(`{"key":"k","text":"hi","extra":1}`), nil, 400},
	} {
		b, _ := json.Marshal(tc.body)
		code, out := rawReq(t, "POST", base+"/chat", []byte(tc.body), tc.hdr)
		if code != tc.want {
			t.Fatalf("%s body=%s: got %d want %d (%s)", tc.body, b, code, tc.want, out)
		}
	}
	// Default follows the project and uses thread chat.
	code, out := rawReq(t, "POST", base+"/chat", []byte(`{"text":"hello","key":"c1"}`), nil)
	if code != 200 {
		t.Fatalf("chat failed %d %s", code, out)
	}
	var first core.Entry
	if err := json.Unmarshal(out, &first); err != nil {
		t.Fatal(err)
	}
	if first.Thread != "chat" || first.Type != "user.message" || first.Source != "chat" || first.ChatAgent != "default" || first.Payload["text"] != "hello" {
		t.Fatalf("unexpected entry %+v", first)
	}
	idle(t, base, 0)
	if tr := host.last(); tr.Event.ID != first.ID || tr.Event.ChatAgent != "default" {
		t.Fatalf("host turn %+v", tr.Event)
	}
	// Replay is idempotent; changing ChatAgent under the same key conflicts.
	code, out = rawReq(t, "POST", base+"/chat", []byte(`{"thread_id":"chat","text":"hello","key":"c1"}`), nil)
	if code != 200 {
		t.Fatalf("replay failed %d %s", code, out)
	}
	var again core.Entry
	if err := json.Unmarshal(out, &again); err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID {
		t.Fatalf("replay id %s want %s", again.ID, first.ID)
	}
	if code, out = rawReq(t, "POST", base+"/chat", []byte(`{"text":"hello","key":"c1","agent":"claude"}`), nil); code != 409 {
		t.Fatalf("agent replay got %d %s", code, out)
	}
	// Idempotency-Key header is accepted when the body omits key.
	code, out = rawReq(t, "POST", base+"/chat", []byte(`{"text":"via header","agent":"claude"}`), map[string]string{"Idempotency-Key": "c2"})
	if code != 200 {
		t.Fatalf("header key failed %d %s", code, out)
	}
	var second core.Entry
	if err := json.Unmarshal(out, &second); err != nil {
		t.Fatal(err)
	}
	if second.ChatAgent != "claude" {
		t.Fatalf("explicit agent %+v", second)
	}
	idle(t, base, 0)
	history := read[core.Thread](t, base+"/threads/chat")
	if len(history.Messages) != 2 || history.Messages[0].EventID != second.ID || history.Messages[1].EventID != first.ID {
		t.Fatal(history.Messages)
	}
	if tr := host.last(); tr.Event.ID != second.ID || tr.Agent != "claude" {
		t.Fatalf("override turn agent=%s", tr.Agent)
	}
	// Ordinary events cannot carry chat routing fields.
	for _, body := range []string{
		`{"thread_id":"chat","source_event_id":"e1","type":"user.message","payload":{"text":"x"},"chat_agent":"claude"}`,
		`{"thread_id":"chat","source_event_id":"e2","source":"chat","type":"user.message","payload":{"text":"x"},"chat_agent":"claude"}`,
		`{"thread_id":"chat","source_event_id":"e3","source":"chat","type":"user.message","payload":{"text":"x"}}`,
	} {
		if code, out = rawReq(t, "POST", base+"/events", []byte(body), nil); code != 400 {
			t.Fatalf("forged event got %d %s", code, out)
		}
	}
	code, out = rawReq(t, "POST", base+"/events", []byte(`{"thread_id":"chat","source_event_id":"plain","payload":{"text":"plain"}}`), nil)
	if code != 200 {
		t.Fatalf("plain event failed %d %s", code, out)
	}
	var plain core.Entry
	if err := json.Unmarshal(out, &plain); err != nil {
		t.Fatal(err)
	}
	if plain.ChatAgent != "" || plain.Source == "chat" {
		t.Fatalf("plain event got chat fields %+v", plain)
	}
	idle(t, base, 1)
	if tr := host.last(); tr.Event.ID != plain.ID || tr.Event.ChatAgent != "" || tr.Agent != "codex" {
		t.Fatalf("plain turn %+v", tr.Event)
	}
}

func TestChatHTTPQuestionRoutingAndFailure(t *testing.T) {
	host := &apiHost{infos: apiChatInfos()}
	host.fn = func(in core.Turn, tools *core.Tools) (core.Output, error) {
		if in.Event.Source == "chat" && in.Event.Key == "ask" {
			a := core.Ask{
				Key: "ask-card", Context: "请选择口径", Resume: core.Resume{Work: "work/ask.json", Step: "continue"},
				Items: []core.Item{{ID: "basis", Title: "口径", Type: "single", Required: true, Options: []core.Option{{ID: "a", Label: "甲"}, {ID: "b", Label: "乙"}}}},
			}
			return core.Output{Outcome: "ask", Request: &a}, nil
		}
		return core.Output{Outcome: "send", Message: "ok"}, nil
	}
	srv, _, closeFn := serveAgent(t, t.TempDir(), host)
	defer closeFn()
	url := srv.URL + "/api"
	req(t, "POST", url+"/projects", Create{ID: "qa", Title: "QA"}, 200)
	base := url + "/projects/qa"
	code, out := rawReq(t, "POST", base+"/chat", []byte(`{"key":"ask","text":"需要提问","agent":"claude"}`), nil)
	if code != 200 {
		t.Fatalf("ask chat %d %s", code, out)
	}
	q := waitQuestion(t, base)
	if q.ChatAgent != "claude" {
		t.Fatalf("question chat agent %+v", q)
	}
	// Switch the chat selection while the question is open.
	req(t, "POST", base+"/chat", map[string]any{"key": "switch", "text": "改用 codex", "agent": "codex"}, 200)
	// Wait for that run to settle before answering.
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		runs := read[[]core.Run](t, base+"/runs")
		if len(runs) == 2 && runs[0].EventID != "" && runs[0].Agent == "codex" {
			break
		}
	}
	answer := core.Answer{QuestionID: q.ID, Rev: 1, Choices: []core.Choice{{ID: "basis", Selected: []string{"b"}}}}
	req(t, "POST", base+"/questions/"+q.ID+"/answer", answer, 200)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runs := read[[]core.Run](t, base+"/runs")
		if len(runs) >= 3 && runs[0].State == "completed" && host.last().Event.Type == "question.answered" {
			if runs[0].Agent != "claude" {
				t.Fatalf("answer routed to %s", runs[0].Agent)
			}
			if host.last().Agent != "claude" {
				t.Fatalf("answer turn %+v", host.last().Event)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("answer did not run")
}
