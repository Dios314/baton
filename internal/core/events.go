package core

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Event struct {
	ScriptID  string         `json:"script_id,omitempty"`
	ID        string         `json:"event_id"`
	ProjectID string         `json:"project_id"`
	Thread    string         `json:"thread_id"`
	Source    string         `json:"source"`
	Key       string         `json:"source_event_id"`
	Type      string         `json:"type"`
	At        time.Time      `json:"occurred_at"`
	Payload   map[string]any `json:"payload"`
}
type Entry struct {
	LastRun        string `json:"last_run_id,omitempty"`
	RepairRun      string `json:"repair_run_id,omitempty"`
	Repaired       bool   `json:"repaired,omitempty"`
	ScriptQuestion string `json:"script_question_id,omitempty"`
	WorkID         string `json:"work_id,omitempty"`
	DraftRun       string `json:"draft_run_id,omitempty"`
	Event
	State    string `json:"state"`
	Attempts int    `json:"attempts"`
	Ready    int64  `json:"ready_ms"`
	Error    string `json:"error,omitempty"`
}

func enqueue(tx *sql.Tx, e Event, now time.Time) (Entry, error) {
	if !identifier.MatchString(e.Thread) || e.Key == "" || e.Source == "" || e.Type == "" || e.Payload == nil {
		return Entry{}, invalid("thread_id, source, source_event_id, type and payload required")
	}
	prior, err := list[Entry](tx, "event", "AND data->>'source'=? AND data->>'source_event_id'=?", e.Source, e.Key)
	if err != nil {
		return Entry{}, err
	}
	if len(prior) > 0 {
		a := prior[0]
		if a.ScriptID != e.ScriptID || a.Type != e.Type || e.Thread != a.Thread || fingerprint(a.Payload) != fingerprint(e.Payload) || (!e.At.IsZero() && !e.At.Equal(a.At)) {
			return Entry{}, ErrConflict
		}
		return a, nil
	}
	if e.Type == "script.run" && e.ScriptID == "" {
		return Entry{}, invalid("missing script_id")
	}
	if e.ScriptID != "" && e.Type != "timer.due" {
		if _, err := activeScript(tx, e.ScriptID); err != nil {
			return Entry{}, err
		}
	}
	if e.ID == "" {
		e.ID = ID("ev")
	}
	if !identifier.MatchString(e.ID) {
		return Entry{}, invalid("event_id")
	}
	if _, err = get[Entry](tx, "event", e.ID); !errors.Is(err, ErrMissing) {
		if err == nil {
			err = ErrConflict
		}
		return Entry{}, err
	}
	if e.At.IsZero() {
		e.At = now
	}
	entry := Entry{Event: e, State: "pending"}
	if err = put(tx, "event", e.ID, entry); err != nil {
		return entry, err
	}
	// An event can satisfy a reminder even while the model is busy.
	if e.Type != "timer.due" && e.Type != "work.continue" {
		timers, err := list[Timer](tx, "timer", "AND data->>'thread_id'=? AND data->>'cancel_on'=? AND data->>'state'!='cancelled'", e.Thread, e.Type)
		if err != nil {
			return entry, err
		}
		for _, t := range timers {
			if err = cancelTimer(tx, t.ID, t.Version); err != nil {
				return entry, err
			}
		}
	}
	return entry, nil
}

func (s *Store) Enqueue(e Event) (entry Entry, err error) {
	if strings.HasPrefix(e.Type, "question.") || strings.HasPrefix(e.Type, "timer.") || e.Source == "question-service" || e.Source == "scheduler" || e.Type == "work.continue" || e.Source == "runtime" {
		return entry, invalid("reserved event")
	}
	err = s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		if e.ProjectID != "" && e.ProjectID != c.ID {
			return invalid("project_id")
		}
		e.ProjectID = c.ID
		entry, err = enqueue(tx, e, s.clock())
		return err
	})
	if err == nil {
		s.signal()
	}
	return
}

func (s *Store) Retry(id string) error {
	err := s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Status != "active" {
			return ErrPaused
		}
		e, err := get[Entry](tx, "event", id)
		if err != nil {
			return err
		}
		if e.State != "failed" {
			return ErrConflict
		}
		if err = checkOperations(tx, e.ID); err != nil {
			return err
		}
		if e.WorkID != "" {
			w, err := get[Work](tx, "work", e.WorkID)
			if err != nil {
				return err
			}
			// Older project snapshots may have a failed event with a
			// still-ready job. Never resurrect a cancelled or completed job.
			if w.State == "failed" && w.FailedEvent == e.ID {
				w.State, w.FailedEvent, w.Error = "ready", "", ""
				if err = put(tx, "work", w.ID, w); err != nil {
					return err
				}
			} else if w.State != "ready" {
				return ErrConflict
			}
		}
		if e.ScriptID != "" {
			d, err := activeScript(tx, e.ScriptID)
			if err != nil {
				return err
			}
			if e.LastRun != "" {
				prior, err := get[Run](tx, "run", e.LastRun)
				if err != nil {
					return err
				}
				if d.Version != prior.ScriptVersion {
					e.RepairRun = ""
					e.DraftRun = ""
					e.ScriptQuestion = ""
				}
			}
			if e.ScriptQuestion != "" {
				q, err := get[Question](tx, "question", e.ScriptQuestion)
				if err != nil {
					return err
				}
				if q.State != "answered" {
					e.ScriptQuestion = ""
				}
			}
		}
		e.State = "pending"
		e.Attempts = 0
		e.Error = ""
		e.Ready = 0
		return put(tx, "event", id, e)
	})
	if err == nil {
		s.signal()
	}
	return err
}

// An interrupted session can choose a different semantic key on replay.
// Guard the event itself before letting a replacement session plan tools.
func checkOperations(tx *sql.Tx, eventID string) error {
	var unresolved bool
	err := tx.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM records op JOIN records r
		ON r.kind='run' AND r.id=op.data->>'run_id'
		WHERE op.kind='operation' AND op.data->>'state' IN ('started','unknown')
		AND r.data->>'event_id'=? )`, eventID).Scan(&unresolved)
	if err != nil {
		return err
	}
	if unresolved {
		return fmt.Errorf("%w: reconcile external operation before retry", ErrConflict)
	}
	return nil
}

func quarantine(tx *sql.Tx, e Entry, reason string) error {
	e.State, e.Error = "failed", reason
	if e.WorkID != "" {
		w, err := get[Work](tx, "work", e.WorkID)
		if err != nil {
			return err
		}
		if w.State == "ready" {
			w.State, w.FailedEvent, w.Error = "failed", e.ID, reason
			if err = put(tx, "work", w.ID, w); err != nil {
				return err
			}
		}
	}
	return put(tx, "event", e.ID, e)
}

func payload(v any) map[string]any {
	b, _ := json.Marshal(v)
	var m map[string]any
	json.Unmarshal(b, &m)
	return m
}

func (s *Store) Events() ([]Entry, error) {
	return list[Entry](s.db, "event", "ORDER BY seq DESC LIMIT 100")
}
func (s *Store) Event(id string) (Entry, error) { return get[Entry](s.db, "event", id) }

type Status struct {
	ActiveProfile string `json:"active_profile,omitempty"`
	ProfileAgent  string `json:"profile_agent,omitempty"`
	Control
	Pending int        `json:"pending"`
	Waiting int        `json:"waiting"`
	Failed  int        `json:"failed"`
	Next    *time.Time `json:"next_timer,omitempty"`
}

func (s *Store) Status() (st Status, err error) {
	err = s.transaction(func(tx *sql.Tx) error {
		var e error
		st.Control, e = control(tx)
		if e == nil {
			e = tx.QueryRow(`SELECT data->>'active',coalesce(json_extract(data,'$.profiles."' || (data->>'active') || '".provider'),'')
 FROM records WHERE kind='runtime' AND id='config' AND data->>'active' IS NOT NULL`).Scan(&st.ActiveProfile, &st.ProfileAgent)
			if errors.Is(e, sql.ErrNoRows) {
				e = nil
			}
		}
		if e != nil {
			return e
		}
		for _, i := range []struct {
			k, state string
			n        *int
		}{{"event", "pending", &st.Pending}, {"question", "open", &st.Waiting}, {"event", "failed", &st.Failed}} {
			if e = tx.QueryRow("SELECT count(*) FROM records WHERE kind=? AND data->>'state'=?", i.k, i.state).Scan(i.n); e != nil {
				return e
			}
		}
		timers, e := list[Timer](tx, "timer", "AND data->>'state'='armed' ORDER BY data->>'due_ms' LIMIT 1")
		if e != nil {
			return e
		}
		if len(timers) > 0 {
			st.Next = &timers[0].Due
		}
		return nil
	})
	return
}

func timerKey(id string, version int64, due time.Time) string {
	return fmt.Sprintf("%s/v%d/%d", id, version, due.UnixMilli())
}
