package core

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Option struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}
type Item struct {
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required"`
	Options     []Option `json:"options,omitempty"`
	Other       *bool    `json:"allow_other,omitempty"`
}
type Resume struct {
	Work string `json:"work_ref"`
	Step string `json:"step"`
}
type Ask struct {
	Key         string     `json:"key"`
	Context     string     `json:"context"`
	Items       []Item     `json:"questions"`
	Resume      Resume     `json:"resume"`
	Attachments []string   `json:"attachments,omitempty"`
	RemindAt    *time.Time `json:"remind_at,omitempty"`
	Expires     *time.Time `json:"expires_at,omitempty"`
}
type Choice struct {
	ID       string   `json:"id"`
	Selected []string `json:"selected,omitempty"`
	Text     string   `json:"text,omitempty"`
}
type Answer struct {
	QuestionID string   `json:"question_id"`
	Rev        int      `json:"question_rev"`
	Choices    []Choice `json:"answers"`
}
type Receipt struct {
	Answer
	ID string `json:"answer_id"`
}
type Question struct {
	TaskID        string           `json:"task_id,omitempty"`
	Execution     Execution        `json:"execution,omitzero"`
	ScriptEvent   string           `json:"script_event_id,omitempty"`
	ScriptVersion int64            `json:"script_version,omitempty"`
	ChatAgent     string           `json:"chat_agent,omitempty"`
	WorkID        string           `json:"work_id,omitempty"`
	ID            string           `json:"question_id"`
	Thread        string           `json:"thread_id"`
	Rev           int              `json:"question_rev"`
	Request       Ask              `json:"request"`
	State         string           `json:"state"`
	Asked         time.Time        `json:"asked_at"`
	Refs          map[string]int64 `json:"refs"`
	Reply         *Receipt         `json:"reply,omitempty"`
	Reason        string           `json:"reason,omitempty"`
	Reminded      bool             `json:"reminded,omitempty"`
}

func (a Ask) Validate() error {
	if strings.TrimSpace(a.Key) == "" || strings.TrimSpace(a.Context) == "" || !strings.HasPrefix(a.Resume.Work, "work/") || !ValidPath(a.Resume.Work) || strings.TrimSpace(a.Resume.Step) == "" || len(a.Items) < 1 || len(a.Items) > 10 {
		return invalid("ask_user needs a key, context, work reference, resume step and 1-10 questions")
	}
	seen := map[string]bool{}
	for _, q := range a.Items {
		if !identifier.MatchString(q.ID) || seen[q.ID] || strings.TrimSpace(q.Title) == "" {
			return invalid("question id or title")
		}
		seen[q.ID] = true
		switch q.Type {
		case "text":
			if len(q.Options) > 0 || q.Other != nil {
				return invalid("text question options")
			}
		case "single", "multiple":
			if len(q.Options) < 2 || len(q.Options) > 6 {
				return invalid("2-6 options required")
			}
			ids, labels := map[string]bool{}, map[string]bool{}
			recommended := 0
			for _, o := range q.Options {
				if !identifier.MatchString(o.ID) || strings.TrimSpace(o.Label) == "" || ids[o.ID] || labels[o.Label] {
					return invalid("option id or label")
				}
				ids[o.ID] = true
				labels[o.Label] = true
				if o.Recommended {
					recommended++
				}
			}
			if q.Type == "single" && recommended > 1 {
				return invalid("at most one recommendation")
			}
		default:
			return invalid("question type")
		}
	}
	return nil
}

func (a Ask) check(answer Answer) error {
	if answer.Choices == nil {
		return invalid("answers required")
	}
	items := map[string]Item{}
	for _, q := range a.Items {
		items[q.ID] = q
	}
	for _, v := range answer.Choices {
		q, ok := items[v.ID]
		if !ok {
			return invalid("unknown or duplicate answer %s", v.ID)
		}
		delete(items, v.ID)
		hasText := strings.TrimSpace(v.Text) != ""
		if !hasText && len(v.Selected) == 0 {
			return invalid("empty answer")
		}
		if q.Type == "text" {
			if len(v.Selected) > 0 {
				return invalid("text only")
			}
			continue
		}
		if hasText && q.Other != nil && !*q.Other {
			return invalid("custom answer disabled")
		}
		if q.Type == "single" && (len(v.Selected) > 1 || hasText && len(v.Selected) > 0) {
			return invalid("single choice")
		}
		opts := map[string]bool{}
		for _, o := range q.Options {
			opts[o.ID] = true
		}
		for _, id := range v.Selected {
			if !opts[id] {
				return invalid("unknown or duplicate option")
			}
			delete(opts, id)
		}
	}
	for id, q := range items {
		if q.Required {
			return invalid("missing answer %s", id)
		}
	}
	return nil
}

func (q Question) validRefs(tx *sql.Tx) (bool, error) {
	for path, rev := range q.Refs {
		d, err := get[Document](tx, "doc", path)
		if errors.Is(err, ErrMissing) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if d.Revision != rev || d.Deleted {
			return false, nil
		}
	}
	return true, nil
}
func saveQuestion(tx *sql.Tx, q Question, now time.Time) error {
	if q.State == "open" {
		return put(tx, "question", q.ID, q)
	}
	if q.TaskID != "" {
		if err := resolveTaskQuestion(tx, q, now); err != nil {
			return err
		}
	}

	if q.ScriptEvent != "" {
		e, err := get[Entry](tx, "event", q.ScriptEvent)
		if err != nil {
			return err
		}
		if e.State == "waiting_human" && e.ScriptQuestion == q.ID {
			e.State, e.Error = "failed", "script question "+q.State
			if q.State == "answered" {
				e.State, e.Error, e.Ready = "pending", "", 0
			}
			if err = put(tx, "event", e.ID, e); err != nil {
				return err
			}
		}
	}
	if q.WorkID != "" {
		w, err := get[Work](tx, "work", q.WorkID)
		if err != nil {
			return err
		}
		if w.State == "waiting_human" && w.Question == q.ID {
			w.State = "blocked"
			if q.State == "answered" {
				w.State = "ready"
			}
			if err = put(tx, "work", w.ID, w); err != nil {
				return err
			}
		}
	}
	return put(tx, "question", q.ID, q)
}

func invalidateQuestions(tx *sql.Tx, now time.Time) error {
	open, err := list[Question](tx, "question", "AND data->>'state'='open'")
	if err != nil {
		return err
	}
	for _, q := range open {
		ok, err := q.validRefs(tx)
		if err != nil {
			return err
		}
		if !ok {
			q.State = "superseded"
			if err = saveQuestion(tx, q, now); err != nil {
				return err
			}
		}
	}
	return nil
}

func priorQuestion(tx *sql.Tx, thread string, a Ask) (Question, error) {
	prior, err := list[Question](tx, "question", "AND data->>'thread_id'=? AND data->>'$.request.key'=?", thread, a.Key)
	if err != nil {
		return Question{}, err
	}
	if len(prior) > 0 {
		if fingerprint(prior[0].Request) != fingerprint(a) {
			return Question{}, ErrConflict
		}
		return prior[0], nil
	}
	return Question{}, nil
}

// Both callers validate before staging the resume document.
func createQuestion(tx *sql.Tx, thread string, a Ask, now time.Time, chatAgent string) (Question, error) {
	if a.Expires != nil && !a.Expires.After(now) {
		return Question{}, invalid("question expired")
	}
	q := Question{ID: ID("q"), Rev: 1, Thread: thread, ChatAgent: chatAgent, State: "open", Asked: now, Request: a, Refs: map[string]int64{}}
	for _, path := range append([]string{a.Resume.Work, "goal.md"}, a.Attachments...) {
		d, err := get[Document](tx, "doc", path)
		if err != nil {
			return q, err
		}
		if d.Deleted {
			return q, ErrMissing
		}
		q.Refs[path] = d.Revision
	}
	if err := saveQuestion(tx, q, now); err != nil {
		return q, err
	}
	return q, routeMessage(tx, Message{ID: q.ID, Thread: thread, Kind: "question", QuestionID: q.ID, Text: a.Context, At: now}, q.ChatAgent)
}
func maintainQuestions(tx *sql.Tx, now time.Time) error {
	open, err := list[Question](tx, "question", "AND data->>'state'='open' AND (data->>'$.request.expires_at' IS NOT NULL OR (data->>'$.request.remind_at' IS NOT NULL AND data->>'reminded' IS NULL))")
	if err != nil {
		return err
	}
	for _, q := range open {
		switch {
		case q.Request.Expires != nil && !now.Before(*q.Request.Expires):
			q.State = "expired"
		case !q.Reminded && q.Request.RemindAt != nil && !now.Before(*q.Request.RemindAt):
			q.Reminded = true
			if err = routeMessage(tx, Message{ID: q.ID + "-remind", Thread: q.Thread, QuestionID: q.ID, Kind: "reminder", Text: q.Request.Context, At: now}, q.ChatAgent); err != nil {
				return err
			}
		default:
			continue
		}
		if err = saveQuestion(tx, q, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Answer(id string, a Answer) (reply Receipt, err error) {
	if a.QuestionID != id {
		return reply, invalid("question_id mismatch")
	}
	err = s.transaction(func(tx *sql.Tx) error {
		c, e := control(tx)
		if e != nil {
			return e
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		q, e := get[Question](tx, "question", id)
		if e != nil {
			return e
		}
		if q.Reply != nil && fingerprint(q.Reply.Answer) == fingerprint(a) {
			reply = *q.Reply
			return nil
		}
		now := s.clock()
		if q.State != "open" || q.Rev != a.Rev || q.Request.Expires != nil && !now.Before(*q.Request.Expires) {
			return ErrConflict
		}
		if ok, e := q.validRefs(tx); e != nil {
			return e
		} else if !ok {
			return ErrConflict
		}
		if e = q.Request.check(a); e != nil {
			return e
		}
		reply = Receipt{Answer: a, ID: ID("ans")}
		q.Reply = &reply
		q.State = "answered"
		if e = saveQuestion(tx, q, now); e != nil {
			return e
		}
		entry, e := enqueue(tx, Event{ProjectID: c.ID, Thread: q.Thread, Type: "question.answered", Source: "question-service", ChatAgent: q.ChatAgent, Execution: q.Execution, Key: fmt.Sprintf("%s/v%d/answered", q.ID, q.Rev), Payload: payload(reply)}, now)
		if e == nil && (q.ScriptEvent != "" || q.TaskID != "") {
			// The linked script or task was already woken by saveQuestion.
			entry.State = "consumed"
			return put(tx, "event", entry.ID, entry)
		}
		if e == nil && q.WorkID != "" {
			entry.WorkID = q.WorkID
			return put(tx, "event", entry.ID, entry)
		}
		return e
	})
	if err == nil {
		s.signal()
	}
	return
}
func (s *Store) Dismiss(id, reason string) error {
	return s.transaction(func(tx *sql.Tx) error {
		c, e := control(tx)
		if e != nil {
			return e
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		q, e := get[Question](tx, "question", id)
		if e != nil {
			return e
		}
		if q.State == "dismissed" {
			return nil
		}
		if q.State != "open" {
			return ErrConflict
		}
		q.State = "dismissed"
		q.Reason = reason
		return saveQuestion(tx, q, s.clock())
	})
}
func (s *Store) Questions() ([]Question, error) {
	return list[Question](s.db, "question", "ORDER BY seq DESC")
}
