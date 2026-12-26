package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"alwayson/internal/agent"
	"alwayson/internal/core"
)

// Only the upstream generation is scripted. This uses the HTTP API, real Chat
// adapter, scheduler, store, and tool protocol across two server instances.
func TestCheckpointQuestionAndModelHandoff(t *testing.T) {
	root := t.TempDir()
	const path = "artifacts/result.csv"
	const draft = "supplier,amount\n"
	const final = draft + "T42,8800\n"
	var calls atomic.Int32
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		var turn core.Turn
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) < 2 || json.Unmarshal([]byte(req.Messages[1].Content), &turn) != nil || turn.Work == nil {
			t.Errorf("invalid work request: %v", err)
			w.WriteHeader(400)
			return
		}
		var tools []any
		tool := func(name string, args any) {
			b, _ := json.Marshal(args)
			tools = append(tools, map[string]any{"id": name, "type": "function", "function": map[string]string{"name": name, "arguments": string(b)}})
		}
		switch calls.Add(1) {
		case 1:
			if req.Model != "first" || turn.Work.Version != 0 {
				t.Error("missing initial work")
			}
			tool("write_file", map[string]string{"path": path, "content": draft})
			// The first claim of completion must fail the independent file check.
			tool("checkpoint", core.Checkpoint{Summary: "draft", Done: true})
		case 2:
			if len(req.Messages) != 2 || turn.Work.Version != 1 || turn.Work.Evidence == "" {
				t.Error("lost checkpoint")
			}
			tool("write_file", map[string]string{"path": "memory/rule.md", "content": "use explicit answer"})
			tool("ask_user", core.Ask{Key: "basis-v1", Context: "请选择比较口径", Resume: core.Resume{Work: "work/next.json", Step: "quote"},
				Items: []core.Item{{ID: "basis", Type: "single", Title: "比较金额", Required: true, Options: []core.Option{{ID: "landed", Label: "9150", Recommended: true}, {ID: "goods", Label: "8800"}}}}})
		case 3:
			if req.Model != "replacement" || len(req.Messages) != 2 || turn.Event.Type != "question.answered" || turn.Work.Version != 1 || turn.Context["goal.md"] != "prepare quote" || turn.Context["memory/rule.md"] != "use explicit answer" || turn.Context["work/next.json"] == "" {
				t.Error("replacement session did not cold-start from the project")
			}
			qs := turn.Thread.Questions
			if len(qs) != 1 || qs[0].Reply == nil || len(qs[0].Reply.Choices) != 1 || len(qs[0].Reply.Choices[0].Selected) != 1 || qs[0].Reply.Choices[0].Selected[0] != "goods" {
				t.Error("replacement received wrong answer")
			}
			tool("read_file", map[string]string{"path": path})
		case 4:
			last := req.Messages[len(req.Messages)-1]
			if last.Role != "tool" || last.Content != draft {
				t.Error("wrong draft")
			}
			tool("write_file", map[string]string{"path": path, "content": final})
			tool("checkpoint", core.Checkpoint{Summary: "used confirmed goods", Done: true})
		default:
			t.Error("unexpected model invocation")
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "tool_calls": tools}}}})
	}))
	defer fake.Close()
	start := func(model string) (string, func()) {
		service, err := New(root, agent.Chat{Model: model, Endpoint: fake.URL}, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(service.Handler(""))
		return server.URL + "/api/projects", func() { server.Close(); service.Close() }
	}
	var pending core.Question
	func() {
		url, stop := start("first")
		defer stop()
		req(t, "POST", url, Create{ID: "prj", Title: "handoff", Goal: "prepare quote"}, 200)
		base := url + "/prj"
		req(t, "POST", base+"/work", core.WorkSpec{ID: "test", Thread: "quote", Goal: "quote", Output: path, Contains: "T42,8800", MaxSteps: 4}, 200)
		idle(t, base, 1)
		items := read[[]core.Work](t, base+"/work")
		qs := read[[]core.Question](t, base+"/questions")
		if len(items) != 1 || items[0].State != "waiting_human" || len(qs) != 1 || qs[0].State != "open" {
			t.Fatalf("missing wait state: %+v %+v", items, qs)
		}
		pending = qs[0]
	}()
	url, stop := start("replacement")
	defer stop()
	base := url + "/prj"
	answer := core.Answer{QuestionID: pending.ID, Rev: pending.Rev, Choices: []core.Choice{{ID: "basis", Selected: []string{"goods"}}}}
	endpoint := base + "/questions/" + pending.ID + "/answer"
	receipt := req(t, "POST", endpoint, answer, 200)
	idle(t, base, 2)
	if !bytes.Equal(receipt, req(t, "POST", endpoint, answer, 200)) {
		t.Fatal("receipt changed")
	}
	items := read[[]core.Work](t, base+"/work")
	got := read[struct {
		File    core.Document
		Content string
	}](t, base+"/file?path="+path)
	runs := read[[]core.Run](t, base+"/runs")
	if len(items) != 1 || items[0].State != "completed" || items[0].Version != 2 || items[0].Evidence != got.File.SHA || got.Content != final || len(runs) != 3 || runs[0].Model != "replacement" || calls.Load() != 4 {
		t.Fatalf("unexpected handoff result %v %v %v calls=%d", items, got, runs, calls.Load())
	}
}
