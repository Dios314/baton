package core

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

type Message struct {
	Agent      string    `json:"agent,omitempty"`
	ID         string    `json:"notification_id"`
	Thread     string    `json:"thread_id"`
	Kind       string    `json:"kind"`
	Text       string    `json:"text"`
	QuestionID string    `json:"question_id,omitempty"`
	EventID    string    `json:"event_id,omitempty"`
	At         time.Time `json:"at"`
	State      string    `json:"state"`
	Attempts   int       `json:"attempts"`
	Ready      int64     `json:"ready_ms"`
	Receipt    string    `json:"receipt,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// Sink implementations must deduplicate by notification_id. ErrUnknown is
// reserved for destinations which cannot safely repeat a request.
type Sink func(context.Context, Message) (string, error)

var ErrUnknown = errors.New("outcome unknown, reconcile before retrying")

func queueMessage(tx *sql.Tx, m Message) error {
	m.State = "pending"
	return put(tx, "message", m.ID, m)
}
func (s *Store) Messages() ([]Message, error) {
	return list[Message](s.db, "message", "ORDER BY seq DESC LIMIT 100")
}
func validMessage(tx *sql.Tx, m Message, now time.Time) (bool, error) {
	if m.QuestionID != "" {
		q, e := get[Question](tx, "question", m.QuestionID)
		return q.State == "open" && (q.Request.Expires == nil || now.Before(*q.Request.Expires)), e
	}
	if m.EventID != "" {
		e, err := get[Entry](tx, "event", m.EventID)
		if err != nil {
			return false, err
		}
		if e.Type == "timer.due" {
			return current(tx, e.Event)
		}
	}
	return true, nil
}
func backoff(attempt int) time.Duration { return time.Second << min(8, max(0, attempt-1)) }

// Deliver is independent of model execution. The default channel is the local
// persistent feed, where the delivered row itself is the receipt.
func (s *Store) Deliver(ctx context.Context, sink Sink) (bool, error) {
	var m Message
	err := s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil || c.Status != "active" {
			return err
		}
		items, err := list[Message](tx, "message", "AND data->>'state'='pending' AND data->>'ready_ms'<=? ORDER BY seq LIMIT 1", s.clock().UnixMilli())
		if err != nil || len(items) == 0 {
			return err
		}
		m = items[0]
		ok, err := validMessage(tx, m, s.clock())
		if err != nil {
			return err
		}
		if !ok {
			m.State = "suppressed"
		} else {
			m.Attempts++
			if sink == nil {
				m.State = "delivered"
				m.Receipt = "local/" + m.ID
			} else {
				m.State = "sending"
			}
		}
		return put(tx, "message", m.ID, m)
	})
	if err != nil || m.State != "sending" {
		return m.ID != "", err
	}
	receipt, sendErr := sink(ctx, m)
	if sendErr == nil && strings.TrimSpace(receipt) == "" {
		// A successful transport without an acknowledgement is ambiguous.
		sendErr = ErrUnknown
	}
	m.State = "delivered"
	m.Receipt = receipt
	m.Error = ""
	if sendErr != nil {
		m.Error = sendErr.Error()
		switch {
		case errors.Is(sendErr, ErrUnknown):
			m.State = "unknown"
		case m.Attempts >= 5:
			m.State = "failed"
		default:
			m.State = "pending"
			m.Ready = s.clock().Add(backoff(m.Attempts)).UnixMilli()
		}
	}
	return true, s.transaction(func(tx *sql.Tx) error { return put(tx, "message", m.ID, m) })
}
