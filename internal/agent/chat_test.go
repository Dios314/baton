package agent

import (
	"alwayson/internal/core"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestChatToolLoopAndSessionReplacement(t *testing.T) {
	s, e := core.New(t.TempDir(), "p", "demo", "run tool", "UTC")
	must(t, e)
	defer s.Close()
	fixture, e := os.ReadFile("../../docs/design/tests/ask-user.json")
	must(t, e)
	var request struct {
		Input core.Ask `json:"input"`
	}
	must(t, json.Unmarshal(fixture, &request))
	var calls, ops atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tool" {
			if r.Header.Get("Idempotency-Key") == "" || r.Header.Get("Authorization") != "Bearer tool-secret" {
				t.Error("connector metadata")
			}
			ops.Add(1)
			io.WriteString(w, "record-123")
			return
		}
		if r.Header.Get("Authorization") != "Bearer model-secret" {
			t.Error("model key")
		}
		var b struct {
			Messages []message          `json:"messages"`
			Tools    []toolSpecEnvelope `json:"tools"`
			Model    string             `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Error(err)
			return
		}
		if len(b.Tools) != 7 {
			t.Errorf("unexpected tools %d", len(b.Tools))
		}
		msg := message{Role: "assistant"}
		tool := func(name string, data any) {
			fn := call{ID: name, Type: "function"}
			fn.Function.Name = name
			raw, _ := json.Marshal(data)
			fn.Function.Args = string(raw)
			msg.Calls = append(msg.Calls, fn)
		}
		switch calls.Add(1) {
		case 1:
			tool("invoke", map[string]any{"key": "key", "args": map[string]string{"x": "ok"}})
		case 2:
			if b.Messages[len(b.Messages)-1].Content != "record-123" {
				t.Error("no receipt")
			}
			tool("write_file", map[string]string{"path": "memory/test.md", "content": "handover"})
			tool("ask_user", request.Input)
		case 3:
			if b.Model != "second" || len(b.Messages) != 2 || !strings.Contains(b.Messages[1].Content, "handover") || !strings.Contains(b.Messages[1].Content, "question.answered") {
				t.Error("lost project")
			}
			msg.Content = "done"
		default:
			t.Error("duplicate call")
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg}}, "usage": map[string]int{"total_tokens": 101}})
	}))
	defer mock.Close()
	c := Chat{Endpoint: mock.URL, APIKey: "model-secret", Model: "first", EnableConnector: true}
	_, e = s.Enqueue(core.Event{Thread: "t", Source: "ui", Key: "1", Type: "user.message", Payload: map[string]any{}})
	must(t, e)
	conn := Connector(mock.URL+"/tool", "tool-secret")
	_, e = s.Step(t.Context(), c, conn)
	must(t, e)
	qs, e := s.Questions()
	must(t, e)
	if len(qs) != 1 {
		t.Fatal(qs)
	}
	c.Model = "second"
	_, e = s.Answer(qs[0].ID, core.Answer{QuestionID: qs[0].ID, Rev: 1, Choices: []core.Choice{{ID: "basis", Selected: []string{"goods"}}}})
	must(t, e)
	_, e = s.Step(t.Context(), c, conn)
	must(t, e)
	runs, e := s.Runs()
	must(t, e)
	if calls.Load() != 3 || ops.Load() != 1 || runs[1].Tokens != 202 || runs[0].Model != "second" {
		t.Fatal(runs)
	}
	b, e := s.Export()
	must(t, e)
	if strings.Contains(string(b), "model-secret") {
		t.Fatal("key in archive")
	}
}

type toolSpecEnvelope struct {
	Function toolSpec `json:"function"`
}
