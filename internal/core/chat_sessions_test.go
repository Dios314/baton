package core

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func chatSessionsByThread(t *testing.T, s *Store) map[string]ChatSession {
	t.Helper()
	list, err := s.ChatSessions()
	check(t, err)
	if list == nil {
		t.Fatal("ChatSessions returned nil slice")
	}
	out := make(map[string]ChatSession, len(list))
	for _, item := range list {
		out[item.Thread] = item
	}
	return out
}

func TestChatSessionsIndexAndIsolation(t *testing.T) {
	s, now := testStore(t)
	list, err := s.ChatSessions()
	check(t, err)
	if list == nil || len(list) != 0 {
		t.Fatalf("empty index = %#v", list)
	}
	if _, err = s.ChatSession("chat"); !errors.Is(err, ErrMissing) {
		t.Fatalf("missing session: %v", err)
	}
	for _, bad := range []string{"", "a/b", "../chat", strings.Repeat("a", 65)} {
		if _, err = s.ChatSession(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("ChatSession(%q) = %v, want invalid", bad, err)
		}
	}

	infos := chatInfos()
	host := &chatHost{infos: infos, fn: func(in Turn, _ *Tools) (Output, error) {
		return Output{Outcome: "send", Message: "ok", Session: "native-" + in.Event.Key}, nil
	}}
	base := *now
	long := "第一行\n" + strings.Repeat("长", 80)
	first, err := s.Chat(ChatInput{Thread: "alpha", Key: "a1", Text: long}, host.Agents())
	check(t, err)
	_, err = s.Chat(ChatInput{Thread: "beta", Key: "b1", Text: "Beta question", Agent: "claude"}, host.Agents())
	check(t, err)
	*now = base.Add(time.Minute)
	stepHost(t, s, host)
	stepHost(t, s, host)

	list, err = s.ChatSessions()
	check(t, err)
	if len(list) != 2 || list[0].Thread != "alpha" || list[1].Thread != "beta" {
		t.Fatalf("same-time order: %+v", list)
	}
	alpha, beta := list[0], list[1]
	if alpha.ProjectID != "sample" || alpha.Title == "" || !utf8.ValidString(alpha.Title) ||
		!strings.HasPrefix(alpha.Title, "第一行 长") || !strings.HasSuffix(alpha.Title, "…") ||
		utf8.RuneCountInString(alpha.Title) != chatTitleRunes+1 {
		t.Fatalf("alpha title %q", alpha.Title)
	}
	runs, err := s.Runs()
	check(t, err)
	runByEvent := map[string]Run{}
	for _, r := range runs {
		runByEvent[r.EventID] = r
	}
	alphaRun := runByEvent[first.ID]
	if alphaRun.ID == "" {
		t.Fatal("missing alpha run")
	}
	if alpha.Updated != first.At || alpha.Turns != 1 || alpha.State != "ready" || alpha.Agent != "default" ||
		alpha.LastAgent != "codex" || alpha.Model != "host-codex" || alpha.Effort != "low" ||
		alpha.Session != "native-a1" || alpha.RunID != alphaRun.ID {
		t.Fatalf("alpha = %+v, run %+v", alpha, alphaRun)
	}
	if beta.Turns != 1 || beta.State != "ready" || beta.Agent != "claude" || beta.LastAgent != "claude" ||
		beta.Model != "host-claude" || beta.Effort != "high" || beta.Session != "native-b1" {
		t.Fatalf("beta = %+v", beta)
	}
	single, err := s.ChatSession("alpha")
	check(t, err)
	if single != alpha {
		t.Fatalf("single alpha = %+v, list = %+v", single, alpha)
	}

	// A second chat message updates recency, turns and the selected provider.
	*now = base.Add(5 * time.Minute)
	second, err := s.Chat(ChatInput{Thread: "alpha", Key: "a2", Text: "Second", Agent: "claude"}, host.Agents())
	check(t, err)
	byThread := chatSessionsByThread(t, s)
	alpha = byThread["alpha"]
	if alpha.Updated != second.At || alpha.Turns != 2 || alpha.State != "pending" || alpha.Agent != "claude" ||
		alpha.Title != list[0].Title || alpha.LastAgent != "codex" || alpha.Session != "native-a1" {
		t.Fatalf("pending alpha = %+v", alpha)
	}
	*now = base.Add(6 * time.Minute)
	stepHost(t, s, host)
	runs, err = s.Runs()
	check(t, err)
	alpha = chatSessionsByThread(t, s)["alpha"]
	if alpha.Updated != second.At || alpha.State != "ready" || alpha.Agent != "claude" ||
		alpha.LastAgent != "claude" || alpha.Model != "host-claude" || alpha.Effort != "high" ||
		alpha.Session != "native-a2" || alpha.RunID != runs[0].ID {
		t.Fatalf("updated alpha = %+v, latest run %+v", alpha, runs[0])
	}
	if list, err = s.ChatSessions(); err != nil || len(list) != 2 || list[0].Thread != "alpha" {
		t.Fatalf("recent order = %+v, %v", list, err)
	}

	// Pure-image first message still gets a title.
	img, err := s.PutImage("pic.png", sampleImage(t, "png", 2, 2))
	check(t, err)
	pics, err := s.Chat(ChatInput{Thread: "pics", Key: "p1", Images: []string{img.ID}}, host.Agents())
	check(t, err)
	p := chatSessionsByThread(t, s)["pics"]
	if p.Title != chatImageTitle || p.Turns != 1 || p.State != "pending" || p.Updated != pics.At ||
		p.Agent != "default" || p.LastAgent != "" || p.RunID != "" {
		t.Fatalf("image-only session = %+v", p)
	}
	*now = base.Add(7 * time.Minute)
	stepHost(t, s, host)
	p = chatSessionsByThread(t, s)["pics"]
	if p.Title != chatImageTitle || p.State != "ready" || p.LastAgent != "codex" || p.Session != "native-p1" {
		t.Fatalf("completed image-only session = %+v", p)
	}

	// A same-thread ordinary event and its execution must not change the chat
	// session's state, selected agent or last executed runtime.
	*now = base.Add(8 * time.Minute)
	push(t, s, "alpha", "ordinary")
	stepHost(t, s, host)
	alpha = chatSessionsByThread(t, s)["alpha"]
	if alpha.Turns != 2 || alpha.State != "ready" || alpha.Agent != "claude" ||
		alpha.LastAgent != "claude" || alpha.Model != "host-claude" || alpha.Session != "native-a2" {
		t.Fatalf("ordinary event polluted chat session: %+v", alpha)
	}

	// A same-thread work continuation is also excluded from the chat runtime.
	*now = base.Add(9 * time.Minute)
	s.EnableWork(true)
	if _, err = s.StartWork(WorkSpec{ID: "job", Thread: "alpha", Goal: "deliver", Output: "artifacts/w.md", Contains: "DONE", MaxSteps: 1}); err != nil {
		t.Fatal(err)
	}
	_, _ = s.Step(t.Context(), host, nil) // external failure still records its run
	alpha = chatSessionsByThread(t, s)["alpha"]
	if alpha.Turns != 2 || alpha.State != "ready" || alpha.Agent != "claude" ||
		alpha.LastAgent != "claude" || alpha.Model != "host-claude" || alpha.Session != "native-a2" {
		t.Fatalf("work run polluted chat session: %+v", alpha)
	}

	// Invalid single lookup does not fall back to a partial match.
	if _, err = s.ChatSession("missing"); !errors.Is(err, ErrMissing) {
		t.Fatalf("ChatSession(missing) = %v", err)
	}
}

func TestChatSessionsQuestionAnswerAndRetry(t *testing.T) {
	s, now := testStore(t)
	infos := chatInfos()
	host := &chatHost{infos: infos, fn: func(in Turn, _ *Tools) (Output, error) {
		if in.Event.Key == "ask" {
			a := askCard()
			return Output{Outcome: "ask", Request: &a, Session: "native-ask"}, nil
		}
		if in.Event.Type == "question.answered" {
			return Output{Outcome: "send", Message: "ok", Session: "native-answer"}, nil
		}
		return Output{Outcome: "send", Message: "ok", Session: "native-" + in.Event.Key}, nil
	}}
	*now = time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	ask, err := s.Chat(ChatInput{Key: "ask", Text: "please ask", Agent: "claude"}, host.Agents())
	check(t, err)
	stepHost(t, s, host)
	qs, err := s.Questions()
	check(t, err)
	if len(qs) != 1 || qs[0].State != "open" || qs[0].ChatAgent != "claude" {
		t.Fatalf("question = %+v", qs)
	}
	q := qs[0]
	item, err := s.ChatSession("chat")
	check(t, err)
	if item.State != "waiting_human" || item.Agent != "claude" || item.LastAgent != "claude" ||
		item.Model != "host-claude" || item.Session != "native-ask" || item.Turns != 1 || item.Updated != ask.At {
		t.Fatalf("waiting session = %+v", item)
	}

	// The user changes the chat selection while the old card is still open.
	*now = time.Date(2026, 12, 26, 1, 10, 0, 0, time.UTC)
	switched, err := s.Chat(ChatInput{Key: "switch", Text: "use codex", Agent: "codex"}, host.Agents())
	check(t, err)
	stepHost(t, s, host)
	item, err = s.ChatSession("chat")
	check(t, err)
	if item.State != "waiting_human" || item.Agent != "codex" || item.LastAgent != "codex" ||
		item.Model != "host-codex" || item.Session != "native-switch" || item.Turns != 2 ||
		item.Updated != switched.At || item.Title != "please ask" {
		t.Fatalf("switched waiting session = %+v", item)
	}
	priorRun := item.RunID

	// Answering the card creates a management question.answered event whose
	// chat agent (claude) overrides the current selection.
	*now = time.Date(2026, 12, 26, 1, 15, 0, 0, time.UTC)
	if _, err = s.Answer(q.ID, reply(q, "goods")); err != nil {
		t.Fatal(err)
	}
	item, err = s.ChatSession("chat")
	check(t, err)
	if item.State != "pending" || item.Agent != "claude" || item.Turns != 2 ||
		item.LastAgent != "codex" || item.Session != "native-switch" || item.RunID != priorRun ||
		!item.Updated.Equal(*now) {
		t.Fatalf("pending answer session = %+v", item)
	}
	stepHost(t, s, host)
	item, err = s.ChatSession("chat")
	check(t, err)
	runs, err := s.Runs()
	check(t, err)
	if item.State != "ready" || item.Agent != "claude" || item.LastAgent != "claude" ||
		item.Model != "host-claude" || item.Session != "native-answer" ||
		item.RunID == priorRun || item.RunID != runs[0].ID || item.Turns != 2 {
		t.Fatalf("answered session = %+v, latest run %+v", item, runs[0])
	}

	// An unavailable provider fails before any run exists, then a manual retry
	// becomes pending and succeeds with the newly appended run.
	*now = time.Date(2026, 12, 26, 1, 20, 0, 0, time.UTC)
	bad, err := s.Chat(ChatInput{Thread: "retry", Key: "retry", Text: "use qoder", Agent: "qodercli"}, host.Agents())
	check(t, err)
	host.setAgent("qodercli", false)
	ok, err := stepHostErr(t, s, host)
	check(t, err)
	if ok {
		t.Fatal("uninstalled provider ran")
	}
	failed, err := s.ChatSession("retry")
	check(t, err)
	if failed.State != "failed" || failed.Agent != "qodercli" || failed.LastAgent != "" ||
		failed.Model != "" || failed.Session != "" || failed.RunID != "" || failed.Turns != 1 {
		t.Fatalf("failed session = %+v", failed)
	}
	host.setAgent("qodercli", true)
	*now = time.Date(2026, 12, 26, 1, 21, 0, 0, time.UTC)
	check(t, s.Retry(bad.ID))
	failed, err = s.ChatSession("retry")
	check(t, err)
	if failed.State != "pending" || failed.Agent != "qodercli" || failed.Updated != bad.At {
		t.Fatalf("retried pending session = %+v", failed)
	}
	stepHost(t, s, host)
	recovered, err := s.ChatSession("retry")
	check(t, err)
	if recovered.State != "ready" || recovered.Agent != "qodercli" || recovered.LastAgent != "qodercli" ||
		recovered.Model != "host-qoder" || recovered.Session != "native-retry" ||
		recovered.RunID == "" || recovered.Turns != 1 {
		t.Fatalf("recovered session = %+v", recovered)
	}

	// A failed external run records its runtime; retrying the same event must
	// use the latest run instead of the failed one.
	*now = time.Date(2026, 12, 26, 1, 30, 0, 0, time.UTC)
	boom, err := s.Chat(ChatInput{Thread: "boom", Key: "boom", Text: "break"}, host.Agents())
	check(t, err)
	host.mu.Lock()
	boomAttempts := 0
	host.fn = func(in Turn, t *Tools) (Output, error) {
		if in.Event.Key == "boom" && boomAttempts == 0 {
			boomAttempts++
			if err := t.BeginExternal(); err != nil {
				return Output{}, err
			}
			return Output{Session: "native-boom"}, errors.New("provider crashed")
		}
		return Output{Outcome: "send", Message: "ok", Session: "native-fixed"}, nil
	}
	host.mu.Unlock()
	_, _ = s.Step(t.Context(), host, nil)
	broken, err := s.ChatSession("boom")
	check(t, err)
	if broken.State != "failed" || broken.Agent != "default" || broken.LastAgent != "codex" ||
		broken.Session != "native-boom" || broken.RunID == "" {
		t.Fatalf("broken session = %+v", broken)
	}
	brokenRun := broken.RunID
	*now = time.Date(2026, 12, 26, 1, 31, 0, 0, time.UTC)
	check(t, s.Retry(boom.ID))
	stepHost(t, s, host)
	fixed, err := s.ChatSession("boom")
	check(t, err)
	if fixed.State != "ready" || fixed.Agent != "default" || fixed.LastAgent != "codex" ||
		fixed.Session != "native-fixed" || fixed.RunID == "" || fixed.RunID == brokenRun ||
		fixed.Turns != 1 || fixed.Updated != boom.At {
		t.Fatalf("fixed session = %+v (old run %s)", fixed, brokenRun)
	}
}
