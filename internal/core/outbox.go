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

func saveReply(tx *sql.Tx, e Entry, agent, text string, now time.Time) error {
	m := Message{ID: "msg-" + e.ID, Agent: agent, EventID: e.ID, Thread: e.Thread, Text: text, Kind: "message", At: now}
	return routeMessage(tx, m, chatChoice(e))
}

// A management conversation is its own destination. Keep its history
// without scheduling delivery, even for wakeups and question reminders.
func routeMessage(tx *sql.Tx, m Message, chatAgent string) error {
	if chatAgent == "" {
		return queueMessage(tx, m)
	}
	m.State = "delivered"
	return put(tx, "message", m.ID, m)
}

// Resolve pre-upgrade messages by their origin. A task notification can
// share the same thread and must still be delivered.
const chatMessageSQL = `(EXISTS (
    SELECT 1 FROM records e
    WHERE e.kind='event' AND e.id=records.data->>'event_id'
      AND records.data->>'kind'='message'` + chatEventFilter + `)
    OR EXISTS (
    SELECT 1 FROM records q
    WHERE q.kind='question' AND q.id=records.data->>'question_id'
      AND records.data->>'kind' IN ('question','reminder')
      AND coalesce(q.data->>'chat_agent','')<>''
    ))`

func recoverMessages(tx *sql.Tx) error {
	if err := recoverRecords[Message](tx, "message", "sending", "pending"); err != nil {
		return err
	}
	// Retire old queued replies locally, preserving prior attempts and receipts.
	rows, err := tx.Query(`UPDATE records SET data=json_set(data,'$.state','delivered')
		WHERE kind='message' AND data->>'state'='pending' AND ` + chatMessageSQL + ` RETURNING id,data`)
	if err != nil {
		return err
	}
	return logRestoredRows[Message](tx, rows, "message", "pending")
}

func (s *Store) Messages() ([]Message, error) {
	return list[Message](s.db, "message", "AND NOT "+chatMessageSQL+" ORDER BY seq DESC LIMIT 100")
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
		items, err := list[Message](tx, "message", `AND data->>'state'='pending' AND data->>'ready_ms'<=?
			AND NOT `+chatMessageSQL+` ORDER BY seq LIMIT 1`, s.clock().UnixMilli())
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
