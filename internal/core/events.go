package core

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"alwayson/internal/logbook"
)

type Event struct {
	Execution Execution      `json:"execution,omitzero"`
	Images    []Image        `json:"images,omitempty"`
	ScriptID  string         `json:"script_id,omitempty"`
	ChatAgent string         `json:"chat_agent,omitempty"`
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
	chatInputHash  string
	SteerRun       string `json:"steer_run_id,omitempty"`
	TaskID         string `json:"task_id,omitempty"`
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
	return enqueueEntry(tx, Entry{Event: e}, now)
}

func enqueueEntry(tx *sql.Tx, entry Entry, now time.Time) (Entry, error) {
	e := &entry.Event
	if !identifier.MatchString(e.Thread) || e.Key == "" || e.Source == "" || e.Type == "" || e.Payload == nil {
		return Entry{}, invalid("thread_id, source, source_event_id, type and payload required")
	}
	if len(e.Images) > 0 && (e.Source != "chat" || e.Type != "user.message") {
		return Entry{}, invalid("images are only allowed on chat messages")
	}
	if err := checkEventImages(tx, e.Images); err != nil {
		return Entry{}, err
	}
	prior, err := list[Entry](tx, "event", "AND data->>'source'=? AND data->>'source_event_id'=?", e.Source, e.Key)
	if err != nil {
		return Entry{}, err
	}
	if len(prior) > 0 {
		a := prior[0]
		if a.ScriptID != e.ScriptID || a.Type != e.Type || a.ChatAgent != e.ChatAgent || a.Execution != e.Execution ||
			e.Thread != a.Thread || a.inputHash() != entry.inputHash() || fingerprint(a.Images) != fingerprint(e.Images) ||
			(!e.At.IsZero() && !e.At.Equal(a.At)) {
			return Entry{}, ErrConflict
		}
		return a, logDuplicate(tx, "event", a.ID, a)
	}
	if e.Type == "script.run" && e.ScriptID == "" {
		return Entry{}, invalid("missing script_id")
	}
	if e.ScriptID != "" && e.Type != "timer.due" && e.Type != "wakeup.fired" {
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
	entry.State = "pending"
	if err = put(tx, "event", e.ID, entry); err != nil {
		return entry, err
	}
	// An event can satisfy a reminder even while the model is busy.
	if e.Type != "timer.due" && e.Type != "work.continue" && e.Type != "task.pick" {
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
	if strings.HasPrefix(e.Type, "question.") || strings.HasPrefix(e.Type, "timer.") || strings.HasPrefix(e.Type, "wakeup.") ||
		e.Source == "question-service" || e.Source == "scheduler" || e.Source == "runtime" || e.Source == "chat" ||
		e.Type == "work.continue" || e.Type == "task.pick" || e.ChatAgent != "" || e.Execution != (Execution{}) || len(e.Images) > 0 {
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

// Management is a bounded project overview for the manager. The complete
// ledger remains available via work list. Worker turns do not carry this view.
type TaskBrief struct {
	ID       string `json:"task_id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Priority int    `json:"priority"`
	Version  int    `json:"version"`
}
type Management struct {
	Tasks     []TaskBrief `json:"recent_tasks,omitempty"`
	Developer string      `json:"developer"`
	LongWork  bool        `json:"long_work"`
	Recent    []WorkBrief `json:"recent_work"`
}

type WorkBrief struct {
	ID       string `json:"work_id"`
	Thread   string `json:"thread_id"`
	State    string `json:"state"`
	Goal     string `json:"goal"`
	Output   string `json:"output"`
	Version  int    `json:"version"`
	MaxSteps int    `json:"max_steps"`
}

func (s *Store) management(developer string) (*Management, error) {
	recent, err := list[WorkBrief](s.db, "work", "ORDER BY seq DESC LIMIT 8")
	if err != nil {
		return nil, err
	}
	for i := range recent {
		if goal := []rune(recent[i].Goal); len(goal) > 160 {
			recent[i].Goal = string(goal[:160]) + "…"
		}
	}
	tasks, err := list[TaskBrief](s.db, "task", "ORDER BY seq DESC LIMIT 8")
	if err != nil {
		return nil, err
	}
	return &Management{Tasks: tasks, Developer: developer, LongWork: s.workEnabled.Load(), Recent: recent}, nil
}

type ChatInput struct {
	SteerRun  string    `json:"steer_run_id,omitempty"`
	Execution Execution `json:"execution,omitzero"`
	Images    []string  `json:"images,omitempty"`
	Thread    string    `json:"thread_id,omitempty"`
	Key       string    `json:"key,omitempty"`
	Text      string    `json:"text"`
	Agent     string    `json:"agent,omitempty"`
}

// Chat enqueues a project conversation message. The selected provider is
// validated against the host's installed list; "default" follows the project.
func (s *Store) Chat(in ChatInput, choices []AgentInfo) (Entry, error) {
	fallback := ""
	if len(choices) > 0 {
		fallback = choices[0].Name
	}
	return s.ChatWithDefault(in, choices, fallback)
}
func (s *Store) ChatWithDefault(in ChatInput, choices []AgentInfo, fallback string) (entry Entry, err error) {
	if in.Thread == "" {
		in.Thread = "chat"
	}
	if !identifier.MatchString(in.Thread) || strings.TrimSpace(in.Key) == "" || strings.TrimSpace(in.Text) == "" && len(in.Images) == 0 {
		return entry, invalid("thread_id, key and text or images required")
	}
	if len(in.Images) > MaxChatImages {
		return entry, invalid("at most %d images", MaxChatImages)
	}
	ids := make([]string, 0, len(in.Images))
	seen := map[string]bool{}
	for _, id := range in.Images {
		if !validImageID(id) {
			return entry, invalid("image id")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	agent := in.Agent
	if in.Execution.Provider != "" {
		if agent != "" && agent != in.Execution.Provider {
			return entry, invalid("conflicting agent and execution.provider")
		}
		agent = in.Execution.Provider
		// Canonicalize old and new wire formats for idempotency.
		in.Execution.Provider = ""
	}
	if agent == "" {
		agent = "default"
	}
	if agent != "default" {
		if _, e := chatProvider(choices, agent); e != nil {
			return entry, e
		}
	}
	err = s.transaction(func(tx *sql.Tx) error {
		c, e := control(tx)
		if e != nil {
			return e
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		now := s.clock()
		var target Run
		if in.SteerRun != "" && in.SteerRun == c.Owner && steerText(in.Text, len(ids)) {
			target, e = activeChat(tx, c, in.Thread, now)
			if e != nil {
				return e
			}
		}
		if in.Execution != (Execution{}) || target.ID != "" {
			cfg, err := loadRuntime(tx)
			if err != nil {
				return err
			}
			if c.Agent != "" {
				fallback = c.Agent
			}
			x := in.Execution
			if agent != "default" {
				x.Provider = agent
			}
			plan, err := cfg.executionPlan(fallback, choices, x)
			if err != nil && in.Execution != (Execution{}) {
				return err
			}
			if err != nil || !sameChatPlan(target, plan) {
				target = Run{}
			}
		}
		var images []Image
		for _, id := range ids {
			img, e := get[Image](tx, "image", id)
			if e != nil {
				return e
			}
			if _, e = s.imageBytes(img); e != nil {
				return e
			}
			images = append(images, img)
		}
		entry = Entry{SteerRun: target.ID, Event: Event{
			ProjectID: c.ID, Thread: in.Thread, Source: "chat", Key: in.Key, Type: "user.message",
			Payload: map[string]any{"text": in.Text}, ChatAgent: agent, Execution: in.Execution, Images: images,
		}}
		if in.SteerRun != "" {
			entry.chatInputHash = fingerprint([]any{entry.Payload, in.SteerRun})
		}
		entry, e = enqueueEntry(tx, entry, now)
		return e
	})
	if err == nil {
		s.signal()
	}
	return
}

// chatChoice carries the management selection across answers and scheduled
// follow-ups. Keep these source/type pairs in sync with chatEventFilter.
func chatChoice(e Entry) string {
	if e.ScriptID != "" || e.TaskID != "" || e.WorkID != "" || e.ChatAgent == "" {
		return ""
	}
	switch e.Type {
	case "user.message":
		if e.Source == "chat" {
			return e.ChatAgent
		}
	case "question.answered":
		if e.Source == "question-service" {
			return e.ChatAgent
		}
	case "wakeup.fired":
		if e.Source == "scheduler" {
			return e.ChatAgent
		}
	}
	return ""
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
		if e.TaskID != "" || e.State != "failed" {
			return ErrConflict
		}
		if e.Type == "wakeup.fired" {
			// A failed event outlives its rule revision. Do not let a manual
			// retry resurrect a replaced, consumed or withdrawn delivery.
			r, err := get[WakeupReceipt](tx, "wakeup_receipt", strings.TrimPrefix(e.Key, "wakeup/"))
			if err != nil {
				return err
			}
			w, err := get[Wakeup](tx, "wakeup", r.Key)
			if err != nil {
				return err
			}
			if e.Source != "scheduler" || r.EventID != e.ID || !validReceiptRevision(w, r) || r.State == "withdrawn" || r.State == "consumed" {
				return ErrConflict
			}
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
	PendingTasks  int    `json:"pending_tasks,omitempty"`
	BlockedTasks  int    `json:"blocked_tasks,omitempty"`
	ActiveProfile string `json:"active_profile,omitempty"`
	ProfileAgent  string `json:"profile_agent,omitempty"`
	Control
	Pending int        `json:"pending"`
	Waiting int        `json:"waiting"`
	Failed  int        `json:"failed"`
	Next    *time.Time `json:"next_timer,omitempty"`
}

// PendingTotal combines independent event and task queues for display.
// The API keeps pending as the legacy event count.
func (st Status) PendingTotal() int { return st.Pending + st.PendingTasks }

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
		// task.pick is created directly under the active Run. During startup
		// the reserved task is still todo, but it already counts as executing.
		if e = tx.QueryRow(`SELECT count(*) FILTER (WHERE data->>'status'='todo'),
 count(*) FILTER (WHERE data->>'status'='blocked')
 FROM records WHERE kind='task' AND id IS NOT
 (SELECT data->>'task_id' FROM records WHERE kind='run' AND id=?)`, st.Owner).Scan(&st.PendingTasks, &st.BlockedTasks); e != nil {
			return e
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

func logDuplicate(tx *sql.Tx, kind, id string, value any) error {
	e := logFact(kind, id, value)
	e.Action = "duplicate"
	return logbook.Append(tx, e)
}
