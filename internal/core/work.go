package core

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Work is opt-in. An ordinary event never creates a work item. The accept
// condition comes from the caller, independently of generated progress text.
type WorkSpec struct {
	ID        string    `json:"work_id"`
	Thread    string    `json:"thread_id"`
	Goal      string    `json:"goal"`
	Output    string    `json:"output"`
	Contains  string    `json:"must_contain"`
	MaxSteps  int       `json:"max_steps"`
	Execution Execution `json:"execution,omitzero"`
}
type Work struct {
	WorkSpec
	Version           int        `json:"version"`
	ConfigVersion     int        `json:"config_version"`
	OriginalExecution *Execution `json:"original_execution,omitempty"`
	State             string     `json:"state"`
	Progress          string     `json:"progress,omitempty"`
	Evidence          string     `json:"evidence_sha256,omitempty"`
	Question          string     `json:"question_id,omitempty"`
	InitialRevision   int64      `json:"initial_revision"`
	Repeated          int        `json:"unchanged_steps"`
	FailedEvent       string     `json:"failed_event_id,omitempty"`
	Error             string     `json:"error,omitempty"`
}
type Checkpoint struct {
	Summary string `json:"summary"`
	Done    bool   `json:"done"`
}

func (s *Store) EnableWork(enabled bool) { s.workEnabled.Store(enabled); s.signal() }
func (s *Store) Works() ([]Work, error)  { return list[Work](s.db, "work", "ORDER BY seq DESC") }
func (s *Store) StartWork(spec WorkSpec) (Work, error) {
	if spec.Execution != (Execution{}) {
		return Work{}, invalid("execution override requires a host runtime")
	}
	return s.StartWorkWithExecution(spec, "", nil)
}
func (s *Store) StartWorkWithExecution(spec WorkSpec, fallback string, choices []AgentInfo) (w Work, err error) {
	if !s.workEnabled.Load() {
		return w, fmt.Errorf("%w: start with -long-work", ErrPaused)
	}
	if !identifier.MatchString(spec.ID) || !identifier.MatchString(spec.Thread) || spec.MaxSteps < 1 || spec.MaxSteps > 100 || strings.TrimSpace(spec.Goal) == "" || !ValidPath(spec.Output) || !strings.HasPrefix(spec.Output, "artifacts/") || strings.TrimSpace(spec.Contains) == "" {
		return w, invalid("work_id, thread_id, goal, output, must_contain and max_steps (1-100) required")
	}
	err = s.transaction(func(tx *sql.Tx) error {
		c, e := control(tx)
		if e != nil {
			return e
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		old, e := get[Work](tx, "work", spec.ID)
		if e == nil {
			if creationSpec(old) != spec {
				return ErrConflict
			}
			w = old
			return nil
		}
		if !errors.Is(e, ErrMissing) {
			return e
		}
		if spec.Execution != (Execution{}) {
			cfg, e := loadRuntime(tx)
			if e != nil {
				return e
			}
			provider := fallback
			if c.Agent != "" {
				provider = c.Agent
			}
			if _, e = cfg.executionPlan(provider, choices, spec.Execution); e != nil {
				return e
			}
		}
		w = Work{WorkSpec: spec, State: "ready", InitialRevision: c.Revision}
		if spec.Execution != (Execution{}) {
			original := spec.Execution
			w.OriginalExecution = &original
		}
		if e = put(tx, "work", w.ID, w); e != nil {
			return e
		}
		return queueWork(tx, c.ID, w, s.clock())
	})
	if err == nil {
		s.signal()
	}
	return
}

func creationSpec(w Work) WorkSpec {
	spec := w.WorkSpec
	if w.OriginalExecution != nil {
		spec.Execution = *w.OriginalExecution
	} else {
		spec.Execution = Execution{}
	}
	return spec
}

func (s *Store) SetWorkExecution(id string, change WorkExecutionChange, fallback string, choices []AgentInfo) (w Work, err error) {
	err = s.transaction(func(tx *sql.Tx) error {
		if change.Execution == nil || change.ConfigVersion == nil {
			return invalid("execution and config_version required")
		}
		c, e := control(tx)
		if e != nil {
			return e
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		current, e := get[Work](tx, "work", id)
		if e != nil {
			return e
		}
		switch current.State {
		case "ready", "waiting_human", "failed":
		default:
			return ErrConflict
		}
		if *change.ConfigVersion != current.ConfigVersion {
			return ErrConflict
		}
		cfg, e := loadRuntime(tx)
		if e != nil {
			return e
		}
		provider := fallback
		if c.Agent != "" {
			provider = c.Agent
		}
		if _, e = cfg.executionPlan(provider, choices, *change.Execution); e != nil {
			return e
		}
		current.Execution = *change.Execution
		current.ConfigVersion++
		if e = put(tx, "work", current.ID, current); e != nil {
			return e
		}
		w = current
		return nil
	})
	if err == nil {
		s.signal()
	}
	return
}

func queueWork(tx *sql.Tx, project string, w Work, now time.Time) error {
	key := fmt.Sprintf("%s/v%d", w.ID, w.Version)
	entry, err := enqueue(tx, Event{ProjectID: project, Thread: w.Thread, Type: "work.continue", Key: key, Source: "runtime", Payload: map[string]any{"work_id": w.ID, "version": w.Version}}, now)
	if err != nil {
		return err
	}
	entry.WorkID = w.ID
	return put(tx, "event", entry.ID, entry)
}

func eligible(tx *sql.Tx, e Entry) (bool, error) {
	// An answer can sit in the queue while a paused project is edited.
	// Check its references again before resuming the original script event.
	if e.ScriptQuestion != "" {
		q, err := get[Question](tx, "question", e.ScriptQuestion)
		if err != nil {
			return false, err
		}
		d, err := get[Script](tx, "script", e.ScriptID)
		if err != nil {
			return false, err
		}
		if q.ScriptEvent != e.ID || q.State != "answered" || q.ScriptVersion != d.Version {
			return false, nil
		}
		if ok, err := q.validRefs(tx); !ok || err != nil {
			return false, err
		}
	}
	if e.WorkID != "" {
		w, err := get[Work](tx, "work", e.WorkID)
		if err != nil {
			return false, err
		}
		if w.State != "ready" || w.Thread != e.Thread {
			return false, nil
		}
		if e.Type == "work.continue" && fmt.Sprint(e.Payload["version"]) != fmt.Sprint(w.Version) {
			return false, nil
		}
		if e.Type == "question.answered" && w.Question != e.Payload["question_id"] {
			return false, nil
		}
	}
	if ok, err := wakeupDeliveryValid(tx, e); !ok || err != nil {
		return ok, err
	}
	return current(tx, e.Event)
}
func (s *Store) CancelWork(id string) error {
	var stopped string
	err := s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		w, err := get[Work](tx, "work", id)
		if err != nil {
			return err
		}
		if w.State != "ready" && w.State != "waiting_human" {
			return ErrConflict
		}
		if c.Owner != "" {
			run, e := get[Run](tx, "run", c.Owner)
			if e != nil {
				return e
			}
			event, e := get[Entry](tx, "event", run.EventID)
			if e != nil {
				return e
			}
			if event.WorkID == w.ID {
				stopped = c.Owner
			}
		}
		w.State = "cancelled"
		if w.Question != "" {
			q, err := get[Question](tx, "question", w.Question)
			if err != nil {
				return err
			}
			if q.State == "open" {
				q.State = "dismissed"
				q.Reason = "work cancelled"
				if err = put(tx, "question", q.ID, q); err != nil {
					return err
				}
			}
		}
		return put(tx, "work", id, w)
	})
	if err == nil {
		s.cancelRun(stopped)
	}
	return err
}
func saveQuestion(tx *sql.Tx, q Question) error {
	if q.TaskID != "" && q.State != "open" {
		if err := resolveTaskQuestion(tx, q, time.Now().UTC()); err != nil {
			return err
		}
	}

	if q.ScriptEvent != "" && q.State != "open" {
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
	if q.WorkID != "" && q.State != "open" {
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

func (out Output) plainWorkExit() bool {
	return out.Point == nil && (out.Outcome == "send" || out.Outcome == "silent")
}

func (s *Store) advance(tx *sql.Tx, e Entry, out Output, q Question, owner string, now time.Time) error {
	w, err := get[Work](tx, "work", e.WorkID)
	if err != nil {
		return err
	}
	w.Question = ""
	if out.Outcome == "ask" {
		if q.State != "open" || q.WorkID != "" && q.WorkID != w.ID {
			return ErrConflict
		}
		// A question can commit the work output without spending a step.
		// Keep its provenance so the answer may accept it unchanged.
		doc, err := get[Document](tx, "doc", w.Output)
		if err != nil && !errors.Is(err, ErrMissing) {
			return err
		}
		if doc.Source == owner && !doc.Deleted && doc.SHA != w.Evidence {
			w.Evidence, w.Repeated = doc.SHA, 0
		}
		w.State = "waiting_human"
		w.Question = q.ID
		q.WorkID = w.ID
		if err = saveQuestion(tx, q); err != nil {
			return err
		}
		return put(tx, "work", w.ID, w)
	}
	// Legacy work can also exit normally. Only a verified output produced
	// by this run can finish implicitly. Explicit progress still means continue.
	implicit := out.plainWorkExit()
	if implicit {
		out.Point = &Checkpoint{Summary: "本轮已退出，按交付物验收"}
	} else if out.Point == nil || strings.TrimSpace(out.Point.Summary) == "" {
		return invalid("empty progress")
	}
	w.Version++
	prev := w.Evidence
	w.Progress = out.Point.Summary
	d, err := get[Document](tx, "doc", w.Output)
	if err != nil && !errors.Is(err, ErrMissing) {
		return err
	}
	verified := false
	if err == nil && !d.Deleted && d.Revision > w.InitialRevision && (d.SHA == w.Evidence || d.Source == owner) {
		text, err := s.read(d)
		if err != nil {
			return err
		}
		w.Evidence = d.SHA
		verified = strings.Contains(text, w.Contains)
	}
	if w.Evidence == prev {
		w.Repeated++
	} else {
		w.Repeated = 0
	}
	switch {
	case verified && (out.Point.Done || implicit && d.Source == owner):
		w.State = "completed"
	case w.Version >= w.MaxSteps:
		w.State = "budget_exhausted"
	case w.Repeated >= 2:
		w.State = "stalled"
	default:
		if out.Point.Done {
			w.Progress += "（交付文件未通过验收，请继续修正。）"
		}
		if err = queueWork(tx, e.ProjectID, w, now); err != nil {
			return err
		}
	}
	if w.State != "ready" {
		status := map[string]string{"completed": "验收通过", "budget_exhausted": "已达到分段上限", "stalled": "连续两轮交付文件无变化"}[w.State]
		if err = queueMessage(tx, Message{ID: "work-" + w.ID, Thread: w.Thread, Kind: "message", Text: fmt.Sprintf("%s · %s · %s", w.ID, status, w.Output), EventID: e.ID, At: now}); err != nil {
			return err
		}
	}
	return put(tx, "work", w.ID, w)
}
