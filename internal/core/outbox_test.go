package core

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

func TestChatRepliesStayInThread(t *testing.T) {
	s, _ := taskFixture(t)
	h := &chatHost{infos: chatInfos(), fn: send}
	chat := func(key string) Entry {
		t.Helper()
		e, err := s.Chat(ChatInput{Thread: "one", Key: key, Text: key}, h.Agents())
		check(t, err)
		stepHost(t, s, h)
		return e
	}
	first := chat("hello")
	h.fn = askAgent
	chat("ask")
	qs, err := s.Questions()
	check(t, err)
	_, err = s.Answer(qs[0].ID, reply(qs[0], "goods"))
	check(t, err)
	h.fn = send
	stepHost(t, s, h)
	answer := h.lastTurn().Event
	history, err := s.Thread("one")
	check(t, err)
	if len(history.Messages) != 3 || history.Messages[1].QuestionID != qs[0].ID {
		t.Fatal(history.Messages)
	}
	for i, e := range map[int]Event{0: answer, 2: first.Event} {
		m := history.Messages[i]
		if m.EventID != e.ID || m.ID != "msg-"+e.ID || m.Kind != "message" || m.Text != e.Key ||
			m.Agent != "codex" || m.State != "delivered" || m.Attempts != 0 || m.Receipt != "" {
			t.Fatal(m)
		}
	}

	// The same conversation also receives project notifications.
	r, end := leaseTask(t, s)
	_, err = s.ActTask("one", "complete", TaskAction{RunID: r.ID})
	end()
	check(t, err)
	first, err = s.Event(first.ID)
	check(t, err)
	_, _, wake := archivedChatWakeup(t, s, first)
	stepHost(t, s, h)
	out, err := s.Messages()
	check(t, err)
	history, err = s.Thread("one")
	check(t, err)
	if len(history.Messages) != 5 || history.Messages[0].EventID != wake.ID || history.Messages[0].Attempts != 0 || history.Messages[0].State != "delivered" {
		t.Fatal(history.Messages)
	}
	if len(out) != 1 || out[0].ID != "done-"+r.EventID {
		t.Fatal(out)
	}
	var sent []string
	for {
		ok, err := s.Deliver(t.Context(), func(_ context.Context, m Message) (string, error) {
			sent = append(sent, m.ID)
			return "ack", nil
		})
		check(t, err)
		if !ok {
			break
		}
	}
	if len(sent) != 1 || sent[0] != out[0].ID {
		t.Fatal(sent)
	}
}

func TestOutboxLegacyChatRepliesBeforeLimit(t *testing.T) {
	s, _ := testStore(t)
	check(t, s.transaction(func(tx *sql.Tx) error {
		for i := range 101 {
			m := Message{ID: fmt.Sprintf("notice-%d", i), Kind: "message", Thread: "chat", State: "delivered"}
			if err := put(tx, "message", m.ID, m); err != nil {
				return err
			}
		}
		// Pre-upgrade rows include both delivered replies and a pending answer.
		for i := range 101 {
			id := fmt.Sprintf("old-%d", i)
			e := Entry{Event: Event{ID: id, Thread: "chat", Key: id, Source: "chat", Type: "user.message", ChatAgent: "default"}, State: "consumed"}
			m := Message{ID: "msg-" + id, EventID: id, Thread: "chat", Kind: "message", State: "delivered", Receipt: "local/msg-" + id, Attempts: 1}
			if i == 100 {
				e.Source, e.Type = "question-service", "question.answered"
				m.State, m.Receipt, m.Attempts = "pending", "", 0
			}
			if err := put(tx, "event", id, e); err != nil {
				return err
			}
			if err := put(tx, "message", m.ID, m); err != nil {
				return err
			}
		}
		return nil
	}))
	out, err := s.Messages()
	check(t, err)
	if len(out) != 100 || out[0].ID != "notice-100" || out[99].ID != "notice-1" {
		t.Fatalf("unexpected outbox page: %v", out)
	}
	plain := push(t, s, "chat", "external")
	step(t, s, send)
	ok, err := s.Deliver(t.Context(), func(_ context.Context, m Message) (string, error) {
		if m.EventID != plain.ID {
			t.Fatalf("unexpected delivery: %+v", m)
		}
		return "ack", nil
	})
	check(t, err)
	if !ok {
		t.Fatal("pending chat reply blocked external notification")
	}
	check(t, s.Close())
	reopened, err := Open(s.dir)
	check(t, err)
	defer reopened.Close()
	th, err := reopened.Thread("chat")
	check(t, err)
	if len(th.Messages) != 30 || th.Messages[0].Receipt != "ack" || th.Messages[1].ID != "msg-old-100" ||
		th.Messages[1].State != "delivered" || th.Messages[1].Attempts != 0 || th.Messages[1].Receipt != "" ||
		th.Messages[2].Receipt != "local/msg-old-99" {
		t.Fatal(th.Messages)
	}
}

func TestChatQuestionAndReminderStayInThread(t *testing.T) {
	s, now := testStore(t)
	h := &chatHost{infos: chatInfos(), fn: func(_ Turn, _ *Tools) (Output, error) {
		card := askCard()
		due := now.Add(time.Minute)
		card.RemindAt = &due
		return Output{Outcome: "ask", Request: &card}, nil
	}}
	_, err := s.Chat(ChatInput{Thread: "custom", Key: "ask", Text: "ask"}, h.Agents())
	check(t, err)
	stepHost(t, s, h)
	*now = now.Add(time.Minute)
	check(t, s.transaction(func(tx *sql.Tx) error { return maintainQuestions(tx, *now) }))
	th, err := s.Thread("custom")
	check(t, err)
	if len(th.Questions) != 1 || th.Questions[0].State != "open" || !th.Questions[0].Reminded ||
		len(th.Messages) != 2 || th.Messages[0].Kind != "reminder" || th.Messages[1].Kind != "question" {
		t.Fatal(th)
	}
	for _, m := range th.Messages {
		if m.State != "delivered" || m.Attempts != 0 || m.Receipt != "" {
			t.Fatal(m)
		}
	}
	// Exercise legacy pending rows, including a still-open card whose
	// ordinary delivery validity check would otherwise permit a send.
	check(t, s.transaction(func(tx *sql.Tx) error {
		for _, m := range th.Messages {
			if err := queueMessage(tx, m); err != nil {
				return err
			}
		}
		return nil
	}))
	msgs, err := s.Messages()
	check(t, err)
	if len(msgs) != 0 {
		t.Fatal(msgs)
	}
	worked, err := s.Deliver(t.Context(), nil)
	check(t, err)
	if worked {
		t.Fatal("chat card entered delivery")
	}
	check(t, s.Close())
	reopened, err := Open(s.dir)
	check(t, err)
	defer reopened.Close()
	th, err = reopened.Thread("custom")
	check(t, err)
	if len(th.Messages) != 2 || th.Messages[0].State != "delivered" || th.Messages[1].State != "delivered" {
		t.Fatal(th)
	}
	_, err = reopened.Answer(th.Questions[0].ID, reply(th.Questions[0], "goods"))
	check(t, err)
}
