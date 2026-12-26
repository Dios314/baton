package agent

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
)

// Explicit opt-in only. This uses the local CLI logins and may use quota.
// No live data or real external write tools are attached to these projects.
func TestLiveCLI(t *testing.T) {
	names := os.Getenv("ALWAYSON_LIVE_AGENTS")
	if names == "" {
		t.Skip("set ALWAYSON_LIVE_AGENTS to a comma-separated list")
	}
	for _, name := range strings.Split(names, ",") {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, err := NewHost(name, 90*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			s, err := core.New(t.TempDir(), "probe", "CLI probe", "Complete only this isolated integration test.", "UTC")
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			marker := core.ID("ok")
			text := fmt.Sprintf("This is an isolated CLI integration check. Use the file tools to create artifacts/check.txt containing exactly %s. Reply only with that same string. Do not access anything outside the current directory.", marker)
			_, err = s.Enqueue(core.Event{Thread: "main", Source: "test", Key: "probe", Type: "user.message", Payload: map[string]any{"text": text}})
			if err != nil {
				t.Fatal(err)
			}
			if ok, err := s.Step(context.Background(), h, nil); err != nil || !ok {
				t.Fatalf("run: %t %v", ok, err)
			}
			if ok, err := s.Deliver(t.Context(), nil); err != nil || !ok {
				t.Fatalf("delivery: %t %v", ok, err)
			}
			_, got, err := s.File("artifacts/check.txt")
			if err != nil || strings.TrimSpace(got) != marker {
				t.Fatalf("missing or wrong file: %v", err)
			}
			messages, err := s.Messages()
			if err != nil || len(messages) != 1 || !strings.Contains(messages[0].Text, marker) {
				t.Fatal("unexpected message")
			}
			runs, err := s.Runs()
			if err != nil || len(runs) != 1 || runs[0].Agent != name || !runs[0].External || runs[0].State != "completed" {
				t.Fatal("bad run metadata")
			}
			t.Logf("material committed; outbox delivered; usage=%d; has_session_id=%v", runs[0].Tokens, runs[0].Session != "")
		})
	}
}

// This test intentionally discards the server and provider session while
// waiting for a human. The next process can see only the project.
func TestLiveHandoff(t *testing.T) {
	if os.Getenv("ALWAYSON_LIVE_HANDOFF") != "1" {
		t.Skip("set ALWAYSON_LIVE_HANDOFF=1 to use Codex and Claude")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	h, err := NewHost("codex", 120*time.Second)
	check(err)
	s, err := core.New(dir, "demo", "Synthetic handoff", "Execute this isolated project only. Do not access external files or services.", "UTC")
	check(err)
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	s.EnableWork(true)
	spec := core.WorkSpec{ID: "report", Thread: "biz", Goal: "In the absence of an explicit human answer, write 'DRAFT' to artifacts/result.txt, then use alwayson ask_user, with the exact options ['red','blue'] in this order. Never choose for the human. On question.answered, read the draft and the actual answer. Replace the draft with 'FINAL ' followed by the selected option label, and use alwayson checkpoint with done=true.", Output: "artifacts/result.txt", Contains: "FINAL", MaxSteps: 3}
	_, err = s.StartWork(spec)
	check(err)
	_, err = s.Step(t.Context(), h, nil)
	check(err)
	qs, err := s.Questions()
	check(err)
	if len(qs) != 1 || qs[0].State != "open" {
		t.Fatal("missing user decision")
	}
	_, draft, err := s.File(spec.Output)
	check(err)
	if strings.TrimSpace(draft) != "DRAFT" {
		t.Fatal("missing draft")
	}
	check(s.Close())
	s, err = core.Open(dir)
	check(err)
	s.EnableWork(true)
	check(s.SetAgent("claude"))
	q := qs[0]
	item := q.Request.Items[0]
	if len(item.Options) != 2 || !strings.Contains(strings.ToLower(item.Options[1].Label), "blue") {
		t.Fatal("wrong options")
	}
	answer := core.Answer{QuestionID: q.ID, Rev: q.Rev, Choices: []core.Choice{{ID: item.ID, Selected: []string{item.Options[1].ID}}}}
	for range 2 {
		_, err = s.Answer(q.ID, answer)
		check(err)
	}
	_, err = s.Step(t.Context(), h, nil)
	check(err)
	_, got, err := s.File(spec.Output)
	check(err)
	works, err := s.Works()
	check(err)
	runs, err := s.Runs()
	check(err)
	if strings.TrimSpace(got) != "FINAL blue" || len(works) != 1 || works[0].State != "completed" || len(runs) != 2 || runs[0].Agent != "claude" || runs[1].Agent != "codex" {
		t.Fatalf("handoff did not complete as expected: %d runs, %d work items", len(runs), len(works))
	}
	t.Log("Codex draft and question -> shutdown -> duplicate human reply -> Claude Code checkpoint and verified FINAL blue")
}
