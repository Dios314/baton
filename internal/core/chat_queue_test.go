package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func queueMessageForTest(t *testing.T, s *Store, thread, key, run string) Entry {
	t.Helper()
	e, err := s.Chat(ChatInput{Thread: thread, Key: key, Text: key, SteerRun: run}, chatInfos())
	check(t, err)
	return e
}

func checkQueue(t *testing.T, s *Store, thread, active string, want ...string) Thread {
	t.Helper()
	view, err := s.Thread(thread)
	check(t, err)
	var got []string
	for _, e := range view.ChatQueue {
		if e.State != "pending" || e.Thread != thread || slices.ContainsFunc(view.Events, func(v Entry) bool { return v.ID == e.ID }) {
			t.Fatalf("invalid queue item: %+v", e)
		}
		got = append(got, e.Key)
	}
	if !slices.Equal(got, want) || view.ActiveChatRunID != active {
		t.Fatalf("run %q queue %v, want %q %v", view.ActiveChatRunID, got, active, want)
	}
	return view
}

func TestChatPullAndSubmit(t *testing.T) {
	s, _ := testStore(t)
	const thread = "review"
	first := queueMessageForTest(t, s, thread, "first", "")
	later := queueMessageForTest(t, s, thread, "ordinary-private", "")
	var id string
	host := &chatHost{infos: chatInfos(), fn: func(in Turn, tools *Tools) (Output, error) {
		id = in.RunID
		if _, err := s.PullChat(id); !errors.Is(err, ErrConflict) {
			t.Fatal("pull before session bind", err)
		}
		check(t, tools.BeginExternal())
		defer tools.BindSession(t.Context(), in, func(*Tools) error { return nil })()
		one := queueMessageForTest(t, s, thread, "one", id)
		two := queueMessageForTest(t, s, thread, "two", id)
		if one.SteerRun != id || two.SteerRun != id {
			t.Fatal(one, two)
		}
		checkQueue(t, s, thread, id, later.Key, one.Key, two.Key)
		summary, err := s.ChatSession(thread)
		check(t, err)
		if summary.State != "running" || summary.RunID != id {
			t.Fatal(summary)
		}
		for _, run := range []string{"", id} {
			turn, err := s.Context(thread, run)
			check(t, err)
			raw, err := json.Marshal(turn)
			check(t, err)
			if strings.Contains(string(raw), later.Key) || len(turn.Thread.ChatQueue) != 0 || len(turn.Thread.Events) != 0 {
				t.Fatal("queue leaked into context")
			}
		}
		if _, err := s.PullChat("run-wrong"); !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
		edited := "updated"
		_, err = s.UpdateChatQueue(ChatQueueInput{Thread: thread, EventID: one.ID, Action: "edit", Text: &edited})
		check(t, err)
		// Concurrent safe points cannot return the same reservation twice.
		type result struct {
			batch []Entry
			err   error
		}
		results := make(chan result, 2)
		for range 2 {
			go func() {
				batch, err := s.PullChat(id)
				results <- result{batch, err}
			}()
		}
		var all []Entry
		for range 2 {
			res := <-results
			check(t, res.err)
			if res.batch == nil {
				t.Fatal("nil pull")
			}
			all = append(all, res.batch...)
		}
		if len(all) != 2 || all[0].ID != one.ID || all[0].Payload["text"] != edited || all[1].ID != two.ID ||
			all[0].State != "claimed" || all[0].LastRun != id {
			t.Fatal(all)
		}
		for _, req := range []ChatQueueInput{
			{Thread: thread, EventID: one.ID, Action: "cancel"},
			{Thread: thread, EventID: one.ID, Action: "edit", Text: &edited},
			{Thread: thread, EventID: two.ID, Action: "now", RunID: id},
		} {
			if _, err = s.UpdateChatQueue(req); !errors.Is(err, ErrConflict) {
				t.Fatal(req, err)
			}
		}
		checkQueue(t, s, thread, id, later.Key)
		for range 2 {
			_, err = s.Submit(id, RunAction{Action: "send", Message: "done"})
			check(t, err)
		}
		if _, err = s.PullChat(id); err == nil {
			t.Fatal("pull after submission")
		}
		return Output{Session: "receipt"}, nil
	}}
	stepHost(t, s, host)
	view := checkQueue(t, s, thread, "", later.Key)
	if len(view.Events) != 3 || len(view.Messages) != 1 || view.Messages[0].EventID != first.ID {
		t.Fatal(view)
	}
	for _, e := range view.Events {
		if e.State != "consumed" || e.LastRun != id || e.ID != first.ID && e.SteerRun != id {
			t.Fatal(e)
		}
	}
	again := queueMessageForTest(t, s, thread, "one", id)
	if again.Payload["text"] != "updated" || again.State != "consumed" {
		t.Fatalf("replay lost edits: %+v", again)
	}
	if _, err := s.Chat(ChatInput{Thread: thread, Key: later.Key, Text: later.Key, SteerRun: id}, host.Agents()); !errors.Is(err, ErrConflict) {
		t.Fatal("replay changed steering", err)
	}
	summary, err := s.ChatSession(thread)
	check(t, err)
	if summary.State != "pending" || summary.Session != "receipt" {
		t.Fatal(summary)
	}
	host.fn = send
	stepHost(t, s, host)
	if tr := host.lastTurn(); tr.Event.ID != later.ID || len(tr.Thread.Events) != 3 || stepHost(t, s, host) {
		t.Fatal("lost history or repeated a pulled input")
	}
	summary, err = s.ChatSession(thread)
	check(t, err)
	if summary.State != "ready" {
		t.Fatal(summary)
	}
}

func TestChatSteerEligibilityAndMissedPull(t *testing.T) {
	s, _ := testStore(t)
	configureProjectProfile(t, s)
	img, err := s.PutImage("file.png", sampleImage(t, "png", 2, 2))
	check(t, err)
	thread := "custom"
	first := queueMessageForTest(t, s, thread, "owner", "")
	var late Entry
	host := &chatHost{infos: chatInfos(), fn: func(in Turn, tools *Tools) (Output, error) {
		defer tools.BindSession(t.Context(), in, nil)()
		for _, req := range []ChatInput{
			{Key: "stale", SteerRun: "run-stale"},
			{Key: "thread", Thread: "elsewhere"},
			{Key: "agent", Agent: "claude"},
			{Key: "model", Execution: Execution{Model: "other"}},
			{Key: "effort", Execution: Execution{Effort: "low"}},
			{Key: "image", Images: []string{img.ID}},
			{Key: "doc", Text: "see file\n\n[Baton 附件 · v1]\nfile"},
		} {
			if req.Thread == "" {
				req.Thread = thread
			}
			if req.Text == "" {
				req.Text = req.Key
			}
			if req.SteerRun == "" {
				req.SteerRun = in.RunID
			}
			e, err := s.Chat(req, chatInfos())
			check(t, err)
			if e.State != "pending" || e.SteerRun != "" {
				t.Fatal("invalid steer admitted", e)
			}
			if req.Key == "image" {
				text := "new\ncaption"
				e, err = s.UpdateChatQueue(ChatQueueInput{Thread: thread, EventID: e.ID, Action: "edit", Text: &text})
				check(t, err)
				if len(e.Images) != 1 || e.Images[0].ID != img.ID || e.Payload["text"] != text {
					t.Fatal("attachment lost", e)
				}
			}
			for range 2 {
				_, err = s.UpdateChatQueue(ChatQueueInput{Thread: req.Thread, EventID: e.ID, Action: "cancel"})
				check(t, err)
			}
		}
		valid, err := s.Chat(ChatInput{Thread: thread, Key: "same", SteerRun: in.RunID, Text: "yes",
			Execution: Execution{Provider: "codex", Model: "profile-model", Profile: "team"}}, chatInfos())
		check(t, err)
		batch, err := s.PullChat(in.RunID)
		check(t, err)
		if len(batch) != 1 || batch[0].ID != valid.ID {
			t.Fatal(batch)
		}
		late = queueMessageForTest(t, s, thread, "late", in.RunID)
		return Output{Outcome: "silent"}, nil
	}}
	stepHost(t, s, host)
	view := checkQueue(t, s, thread, "", late.Key)
	if view.ChatQueue[0].SteerRun != "" || len(view.Events) != 2 || view.Events[0].State != "consumed" {
		t.Fatal(view)
	}
	again := queueMessageForTest(t, s, thread, late.Key, late.SteerRun)
	if again.ID != late.ID || again.SteerRun != "" {
		t.Fatal(again)
	}
	_, err = s.UpdateChatQueue(ChatQueueInput{Thread: thread, EventID: late.ID, Action: "cancel"})
	check(t, err)
	summary, err := s.ChatSession(thread)
	check(t, err)
	if summary.State != "ready" || summary.Turns != 2 {
		t.Fatal(summary)
	}
	w, err := s.SaveWakeup(WakeupSpec{Key: "follow", Thread: thread, Target: WakeupTarget{Kind: "chat"},
		Trigger: WakeupTrigger{Kind: "at", After: 60}, Instruction: "check"}, 0)
	check(t, err)
	if w.SourceEventID != first.ID {
		t.Fatal("steer became a standalone owner", w)
	}
	transferWakeupStore(t, s, true)
}

func TestChatSteerRestoredOnFailure(t *testing.T) {
	for _, reason := range []string{"error", "pause", "restart", "expiry"} {
		t.Run(reason, func(t *testing.T) {
			s, now := testStore(t)
			queueMessageForTest(t, s, "x", "owner", "")
			_, e, r, err := s.claimFor("codex", time.Minute, chatInfos())
			check(t, err)
			tools := &Tools{s: s, token: r}
			check(t, tools.BeginExternal())
			unbind := tools.BindSession(t.Context(), Turn{Event: e.Event, RunID: r.ID, Management: &Management{}}, nil)
			queueMessageForTest(t, s, "x", "pulled", r.ID)
			batch, err := s.PullChat(r.ID)
			check(t, err)
			if len(batch) != 1 {
				t.Fatal(batch)
			}
			queueMessageForTest(t, s, "x", "missed", r.ID)
			switch reason {
			case "error":
				unbind()
				check(t, s.fail(t.Context(), &chatHost{}, tools, e, errors.New("failed")))
			case "pause":
				check(t, s.Control("pause"))
				if _, err = s.PullChat(r.ID); err == nil {
					t.Fatal("lost owner could pull")
				}
				unbind()
				check(t, s.Control("resume"))
			case "restart":
				unbind()
				check(t, s.Close())
				s, err = Open(s.dir)
				check(t, err)
				defer s.Close()
			case "expiry":
				*now = now.Add(time.Minute)
				if waiting := checkQueue(t, s, "x", "", "missed").ChatQueue[0]; waiting.SteerRun != "" {
					t.Fatal("expired target still shown", waiting)
				}
				if _, err = s.PullChat(r.ID); !errors.Is(err, ErrFenced) {
					t.Fatal("expired owner", err)
				}
				unbind()
				check(t, s.Control("pause"))
				check(t, s.Control("resume"))
			}
			for _, v := range checkQueue(t, s, "x", "", "pulled", "missed").ChatQueue {
				if v.LastRun != "" || v.SteerRun != "" || v.Attempts != 0 {
					t.Fatal(v)
				}
			}
			host := &chatHost{infos: chatInfos(), fn: send}
			for _, key := range []string{"pulled", "missed"} {
				if !stepHost(t, s, host) || host.lastTurn().Event.Key != key {
					t.Fatal("did not recover", key)
				}
			}
		})
	}
}

func TestChatQueueEditReplayAfterRestart(t *testing.T) {
	s, _ := testStore(t)
	queued := queueMessageForTest(t, s, "x", "original", "")
	text := "corrected"
	_, err := s.UpdateChatQueue(ChatQueueInput{Thread: "x", EventID: queued.ID, Action: "edit", Text: &text})
	check(t, err)
	check(t, s.Close())
	s, err = Open(s.dir)
	check(t, err)
	defer s.Close()
	again := queueMessageForTest(t, s, "x", queued.Key, "")
	if again.ID != queued.ID || again.Payload["text"] != text {
		t.Fatal(again)
	}
	if _, err = s.Chat(ChatInput{Thread: "x", Key: queued.Key, Text: text}, chatInfos()); !errors.Is(err, ErrConflict) {
		t.Fatal("reused key for a different input", err)
	}
	checkQueue(t, s, "x", "", queued.Key)
}

func TestChatNowPreservesOtherQueueSlots(t *testing.T) {
	s, _ := testStore(t)
	first := queueMessageForTest(t, s, "review", "stop", "")
	queueMessageForTest(t, s, "b", "b1", "")
	queueMessageForTest(t, s, "review", "a", "")
	queueMessageForTest(t, s, "b", "b2", "")
	plain := push(t, s, "review", "plain")
	host := &chatHost{infos: chatInfos(), fn: func(in Turn, tools *Tools) (Output, error) {
		check(t, tools.BeginExternal())
		defer tools.BindSession(t.Context(), in, nil)()
		queueMessageForTest(t, s, "review", "steer", in.RunID)
		_, err := s.PullChat(in.RunID)
		check(t, err)
		other := queueMessageForTest(t, s, "b", "b3", "")
		selected := queueMessageForTest(t, s, "review", "now", in.RunID)
		for _, req := range []ChatQueueInput{
			{Thread: "b", EventID: other.ID, RunID: in.RunID, Action: "now"},
			{Thread: "review", EventID: other.ID, Action: "cancel"},
			{Thread: "review", EventID: plain.ID, Action: "cancel"},
			{Thread: "review", EventID: first.ID, Action: "cancel"},
			{Thread: "review", EventID: selected.ID, Action: "now"},
			{Thread: "review", EventID: selected.ID, Action: "now", RunID: "run-stale"},
		} {
			if _, err = s.UpdateChatQueue(req); err == nil {
				t.Fatal(req)
			}
		}
		checkQueue(t, s, "b", "", "b1", "b2", "b3")
		checkQueue(t, s, "review", in.RunID, "a", "now")
		req := ChatQueueInput{Thread: "review", EventID: selected.ID, Action: "now", RunID: in.RunID}
		e, err := s.UpdateChatQueue(req)
		check(t, err)
		if e.SteerRun != "" || e.ID != selected.ID || e.State != "pending" {
			t.Fatal(e)
		}
		if _, err = s.UpdateChatQueue(req); !errors.Is(err, ErrConflict) {
			t.Fatal("stale now", err)
		}
		return Output{Outcome: "send", Message: "late reply", Session: "late-receipt"}, nil
	}}
	if _, err := stepHostErr(t, s, host); !errors.Is(err, ErrFenced) || !errors.Is(err, context.Canceled) {
		t.Fatal("run was not stopped", err)
	}
	checkQueue(t, s, "review", "", "now", "a", "steer")
	original, err := s.Event(first.ID)
	check(t, err)
	run, err := s.Run(original.LastRun)
	check(t, err)
	if original.State != "suppressed" || run.State != "interrupted" || run.Session != "late-receipt" ||
		!errors.Is(s.Retry(first.ID), ErrConflict) {
		t.Fatal(original, run)
	}
	messages, err := s.Messages()
	check(t, err)
	if len(messages) != 0 {
		t.Fatal("interrupted output committed", messages)
	}
	host.fn = send
	for _, key := range []string{"b1", "now", "b2", "plain", "a", "b3", "steer"} {
		if !stepHost(t, s, host) || host.lastTurn().Event.Key != key {
			t.Fatalf("expected %s, got %s", key, host.lastTurn().Event.Key)
		}
	}
	if stepHost(t, s, host) {
		t.Fatal("repeated stopped request")
	}
}

func TestChatQueueIndependentOfHistoryLimit(t *testing.T) {
	s, _ := testStore(t)
	first := queueMessageForTest(t, s, "x", "old", "")
	var want []string
	for i := range 35 {
		key := fmt.Sprintf("wait-%d", i)
		queueMessageForTest(t, s, "x", key, "")
		want = append(want, key)
	}
	stepHost(t, s, &chatHost{infos: chatInfos(), fn: func(in Turn, _ *Tools) (Output, error) {
		view := checkQueue(t, s, "x", in.RunID, want...)
		if len(view.Events) != 1 || view.Events[0].ID != first.ID {
			t.Fatal("queue hid owner")
		}
		return send(in, nil)
	}})
	checkQueue(t, s, "x", "", want...)
}

func TestChatQueueCannotTakeOverNonManagementRuns(t *testing.T) {
	for _, kind := range []string{"ordinary", "task", "script"} {
		t.Run(kind, func(t *testing.T) {
			s, _ := testStore(t)
			host := workspaceHost{&chatHost{infos: chatInfos()}}
			switch kind {
			case "ordinary":
				push(t, s, "chat", "plain")
			case "task":
				s.EnableWork(true)
				_, err := s.AddTask(TaskSpec{ID: "job", Thread: "chat", Title: "work"})
				check(t, err)
			case "script":
				body := "echo ok"
				_, err := s.PutScript(t.Context(), host, "hello", ScriptInput{Content: &body})
				check(t, err)
				_, err = s.Enqueue(Event{Thread: "chat", Key: "shell", Source: "cli", Type: "script.run", ScriptID: "hello", Payload: map[string]any{}})
				check(t, err)
			}
			host.fn = func(in Turn, tools *Tools) (Output, error) {
				defer tools.BindSession(t.Context(), in, func(*Tools) error { return nil })()
				e := queueMessageForTest(t, s, in.Event.Thread, "later", in.RunID)
				checkQueue(t, s, in.Event.Thread, "", "later")
				if _, err := s.PullChat(in.RunID); err == nil || e.SteerRun != "" {
					t.Fatal("non-management steer", err, e)
				}
				if _, err := s.UpdateChatQueue(ChatQueueInput{Thread: in.Event.Thread, EventID: e.ID, Action: "now", RunID: in.RunID}); !errors.Is(err, ErrConflict) {
					t.Fatal("non-management now", err)
				}
				if in.Task != nil {
					_, err := s.ClaimTask(TaskClaim{RunID: in.RunID})
					check(t, err)
					_, err = s.ActTask(in.Task.ID, "complete", TaskAction{RunID: in.RunID})
					check(t, err)
				}
				return send(in, nil)
			}
			if !stepHost(t, s, host) {
				t.Fatal("missing run")
			}
		})
	}
}
