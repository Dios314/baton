package core

import (
	"database/sql"
	"sort"
	"strings"
	"time"
)

const (
	chatTitleRunes  = 60
	chatImageTitle  = "[图片]"
	chatEmptyTitle  = "未命名会话"
	chatStateReady  = "ready"
	chatStateWait   = "waiting_human"
	chatStateRun    = "running"
	chatStateQueued = "pending"
	chatStateFailed = "failed"
)

type chatEventRow struct {
	Execution Execution
	Source    string
	Type      string
	Agent     string
	State     string
	Error     string
	At        time.Time
	Text      string
	Images    int
	Seq       int64
}

type chatRunRow struct {
	RunID   string
	Agent   string
	Model   string
	Effort  string
	Session string
	Seq     int64
}

type chatSessionAcc struct {
	title   string
	turns   int
	hasMsg  bool
	open    bool
	last    chatEventRow
	hasLast bool
	run     chatRunRow
	hasRun  bool
}

func chatTitle(text string, images bool) string {
	clean := strings.Join(strings.Fields(text), " ")
	if clean == "" {
		if images {
			return chatImageTitle
		}
		return chatEmptyTitle
	}
	r := []rune(clean)
	if len(r) > chatTitleRunes {
		return string(r[:chatTitleRunes]) + "…"
	}
	return clean
}

func chatEventAfter(a, b chatEventRow) bool {
	if !a.At.Equal(b.At) {
		return a.At.After(b.At)
	}
	return a.Seq > b.Seq
}

func chatState(state, failure string) string {
	switch state {
	case "claimed":
		return chatStateRun
	case "pending":
		if failure != "" {
			return chatStateFailed
		}
		return chatStateQueued
	case "failed", "suppressed":
		return chatStateFailed
	case "consumed":
		return chatStateReady
	case "waiting_human":
		return chatStateWait
	default:
		return chatStateQueued
	}
}

// ChatSessions summarizes the project's management conversations from the
// existing records. It performs a fixed number of field-only reads and does
// not mutate or cache anything.
func (s *Store) ChatSessions() ([]ChatSession, error) {
	return s.chatSessions("")
}

// ChatSession returns the summary for one conversation thread.
func (s *Store) ChatSession(thread string) (ChatSession, error) {
	if !identifier.MatchString(thread) {
		return ChatSession{}, invalid("thread_id")
	}
	found, err := s.chatSessions(thread)
	if err != nil {
		return ChatSession{}, err
	}
	if len(found) == 0 {
		return ChatSession{}, ErrMissing
	}
	return found[0], nil
}

func (s *Store) chatSessions(thread string) ([]ChatSession, error) {
	var project string
	acc := map[string]*chatSessionAcc{}
	err := s.transaction(func(tx *sql.Tx) error {
		// Relevant executions are chat messages and answers to questions that
		// were originally asked by a management conversation. Script and
		// ordinary events never select a chat provider.
		evFilter := `
			WHERE kind='event'
			  AND coalesce(data->>'chat_agent','')<>''
			  AND coalesce(data->>'script_id','')=''
			  AND ((data->>'source'='chat' AND data->>'type'='user.message')
			    OR data->>'type'='question.answered')`
		evArgs := []any{}
		if thread != "" {
			evFilter += ` AND data->>'thread_id'=?`
			evArgs = append(evArgs, thread)
		}
		rows, err := tx.Query(`
			SELECT coalesce(data->>'thread_id',''),
			       coalesce(data->>'source',''), coalesce(data->>'type',''), coalesce(data->>'chat_agent',''),
        coalesce(data->>'$.execution.profile',''),coalesce(data->>'$.execution.model',''),coalesce(data->>'$.execution.effort',''),
			       coalesce(data->>'state',''), coalesce(data->>'error',''), coalesce(data->>'occurred_at',''),
			       coalesce(json_extract(data,'$.payload.text'),''),
			       CASE WHEN json_type(data,'$.images')='array' THEN json_array_length(data,'$.images') ELSE 0 END,
			       seq
			FROM records`+evFilter+` ORDER BY seq`, evArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var th, atText string
			var ev chatEventRow
			if err = rows.Scan(&th, &ev.Source, &ev.Type, &ev.Agent, &ev.Execution.Profile, &ev.Execution.Model, &ev.Execution.Effort, &ev.State, &ev.Error, &atText, &ev.Text, &ev.Images, &ev.Seq); err != nil {
				return err
			}
			if atText != "" {
				ev.At, err = time.Parse(time.RFC3339Nano, atText)
				if err != nil {
					return invalid("event occurred_at: %v", err)
				}
			}
			a := acc[th]
			if a == nil {
				a = &chatSessionAcc{}
				acc[th] = a
			}
			if !a.hasLast || chatEventAfter(ev, a.last) {
				a.last, a.hasLast = ev, true
			}
			if ev.Source == "chat" && ev.Type == "user.message" {
				if !a.hasMsg {
					a.hasMsg = true
					a.title = chatTitle(ev.Text, ev.Images > 0)
				}
				a.turns++
			}
		}
		if err = rows.Err(); err != nil {
			return err
		}

		if len(acc) == 0 {
			return nil
		}
		c, err := control(tx)
		if err != nil {
			return err
		}
		project = c.ID
		qFilter := `
			WHERE kind='question' AND data->>'state'='open'
			  AND coalesce(data->>'chat_agent','')<>''`
		qArgs := []any{}
		if thread != "" {
			qFilter += ` AND data->>'thread_id'=?`
			qArgs = append(qArgs, thread)
		}
		qrows, err := tx.Query(`SELECT DISTINCT data->>'thread_id' FROM records`+qFilter, qArgs...)
		if err != nil {
			return err
		}
		for qrows.Next() {
			var th string
			if err = qrows.Scan(&th); err != nil {
				qrows.Close()
				return err
			}
			if a := acc[th]; a != nil {
				a.open = true
			}
		}
		err = qrows.Err()
		qrows.Close()
		if err != nil {
			return err
		}

		// Only the selected scalar fields are read, never run stdout/stderr.
		runFilter := `
			AND coalesce(e.data->>'chat_agent','')<>''
			AND coalesce(e.data->>'script_id','')=''
			AND ((e.data->>'source'='chat' AND e.data->>'type'='user.message')
			  OR e.data->>'type'='question.answered')`
		runArgs := []any{}
		if thread != "" {
			runFilter += ` AND e.data->>'thread_id'=?`
			runArgs = append(runArgs, thread)
		}
		rrows, err := tx.Query(`
			SELECT coalesce(r.data->>'run_id',''), coalesce(e.data->>'thread_id',''),
			       coalesce(r.data->>'agent',''), coalesce(r.data->>'model',''),
			       coalesce(r.data->>'effort',''), coalesce(r.data->>'session_id',''), r.seq
			FROM records r
			JOIN records e ON e.kind='event' AND e.id=r.data->>'event_id'
			WHERE r.kind='run'`+runFilter+` ORDER BY r.seq`, runArgs...)
		if err != nil {
			return err
		}
		defer rrows.Close()
		for rrows.Next() {
			var th string
			var run chatRunRow
			if err = rrows.Scan(&run.RunID, &th, &run.Agent, &run.Model, &run.Effort, &run.Session, &run.Seq); err != nil {
				return err
			}
			a := acc[th]
			if a == nil {
				continue
			}
			if !a.hasRun || run.Seq > a.run.Seq {
				a.run, a.hasRun = run, true
			}
		}
		return rrows.Err()
	})
	if err != nil {
		return nil, err
	}
	sessions := []ChatSession{}
	for th, a := range acc {
		if !a.hasMsg {
			continue
		}
		item := ChatSession{
			ProjectID: project,
			Thread:    th,
			Title:     a.title,
			Updated:   a.last.At,
			Turns:     a.turns,
			State:     chatState(a.last.State, a.last.Error),
			Agent:     a.last.Agent, Execution: a.last.Execution,
		}
		if a.open {
			item.State = chatStateWait
		}
		if a.hasRun {
			item.LastAgent = a.run.Agent
			item.Model = a.run.Model
			item.Effort = a.run.Effort
			item.Session = a.run.Session
			item.RunID = a.run.RunID
		}
		sessions = append(sessions, item)
	}
	sort.Slice(sessions, func(i, j int) bool {
		if !sessions[i].Updated.Equal(sessions[j].Updated) {
			return sessions[i].Updated.After(sessions[j].Updated)
		}
		return sessions[i].Thread < sessions[j].Thread
	})
	return sessions, nil
}
