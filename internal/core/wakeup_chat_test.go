package core

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

// Model the scheduler transaction through the shared record contract. Tests
// do not depend on a wall clock tick or a running scheduler.
func archivedChatWakeup(t *testing.T, s *Store, source Entry) (Wakeup, WakeupReceipt, Entry) {
	t.Helper()
	w := Wakeup{
		WakeupSpec: WakeupSpec{Key: "remind", Thread: source.Thread, Target: WakeupTarget{Kind: "chat"},
			Trigger: WakeupTrigger{Kind: "at", After: 60}, Instruction: "check progress", Mode: "once", SourceRunID: source.LastRun},
		Revision: 1, State: "fired", CreatedAt: source.At, ReceiptID: "wr-1", ChatAgent: source.ChatAgent,
		Execution: source.Execution, SourceEventID: source.ID,
	}
	r := WakeupReceipt{ID: w.ReceiptID, Key: w.Key, Revision: w.Revision, TriggerKey: "once", Reason: "time",
		At: s.clock(), Instruction: w.Instruction, SourceEventID: source.ID, State: "pending", EventID: ID("ev"),
		Observed: map[string]any{"count": 1}}
	var e Entry
	check(t, s.transaction(func(tx *sql.Tx) error {
		var err error
		e, err = enqueue(tx, Event{ID: r.EventID, ProjectID: source.ProjectID, Thread: w.Thread, Source: "scheduler",
			Type: "wakeup.fired", Key: "wakeup/" + r.ID, ChatAgent: w.ChatAgent, Execution: w.Execution,
			Payload: map[string]any{"wakeup": payload(r)}}, s.clock())
		if err != nil {
			return err
		}
		if err = put(tx, "wakeup", w.Key, w); err != nil {
			return err
		}
		return put(tx, "wakeup_receipt", r.ID, r)
	}))
	return w, r, e
}

func TestWakeupChatManagementFollowUp(t *testing.T) {
	s, now := testStore(t)
	host := &chatHost{infos: chatInfos(), fn: func(in Turn, _ *Tools) (Output, error) {
		return Output{Outcome: "send", Message: "ok", Session: "session-" + in.Event.ID}, nil
	}}
	x := Execution{Model: "original-model", Effort: "medium"}
	first, err := s.Chat(ChatInput{Thread: "alpha", Key: "one", Text: "Original request", Agent: "claude", Execution: x}, host.Agents())
	check(t, err)
	stepHost(t, s, host)
	first, err = s.Event(first.ID)
	check(t, err)
	*now = now.Add(time.Second)
	_, err = s.Chat(ChatInput{Thread: "alpha", Key: "two", Text: "Other request", Agent: "codex"}, host.Agents())
	check(t, err)
	stepHost(t, s, host)
	*now = now.Add(time.Minute)
	_, _, e := archivedChatWakeup(t, s, first)
	pending, err := s.ChatSession("alpha")
	check(t, err)
	if pending.Title != "Original request" || pending.Turns != 2 || pending.State != "pending" ||
		pending.Execution != x || pending.Agent != "claude" || pending.LastAgent != "codex" || !pending.Updated.Equal(*now) {
		t.Fatalf("pending follow-up: %+v", pending)
	}
	if !stepHost(t, s, host) {
		t.Fatal("follow-up was not claimed")
	}
	turn := host.lastTurn()
	if turn.Event.ID != e.ID || turn.Management == nil || turn.Event.Thread != "alpha" || turn.Agent != "claude" || turn.Event.Execution != x {
		t.Fatalf("management route: %+v", turn.Event)
	}
	done := chatSessionsByThread(t, s)["alpha"]
	if done.State != "ready" || done.Turns != 2 || done.Title != pending.Title || done.LastAgent != "claude" ||
		done.Model != x.Model || done.Effort != x.Effort || done.RunID != turn.RunID || done.Session != "session-"+e.ID {
		t.Fatalf("completed follow-up: %+v", done)
	}
}

func TestWakeupReservedEvents(t *testing.T) {
	s, _ := testStore(t)
	for _, pair := range [][2]string{{"external", "wakeup.fired"}, {"external", "wakeup.other"}, {"scheduler", "custom"}, {"scheduler", "wakeup.fired"}} {
		e := input("chat", "forge")
		e.Source, e.Type = pair[0], pair[1]
		if _, err := s.Enqueue(e); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %v: %v", pair, err)
		}
	}
	e := Entry{Event: Event{Source: "external", Type: "wakeup.fired", ChatAgent: "claude"}}
	if chatChoice(e) != "" {
		t.Fatal("external wakeup selected a chat agent")
	}
	e.Source, e.ScriptID = "scheduler", "verify"
	if chatChoice(e) != "" {
		t.Fatal("script selected a chat agent")
	}
}
