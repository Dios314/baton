package core

import (
	"database/sql"
	"strings"
	"time"
)

// Only chat user messages can be queued by the user. Answers and wakeups
// can own a management run but are never editable queue items.
const chatMessageFilter = `data->>'source'='chat' AND data->>'type'='user.message'
	AND coalesce(data->>'chat_agent','')<>''
	AND coalesce(data->>'task_id','')='' AND coalesce(data->>'work_id','')='' AND coalesce(data->>'script_id','')=''`

const pendingChatFilter = chatMessageFilter + ` AND data->>'state'='pending'`

const threadHistoryFilter = `AND NOT (` + chatMessageFilter + ` AND (
	data->>'state'='pending' OR (data->>'state'='suppressed' AND data->>'last_run_id' IS NULL)))`

// Retain the original payload identity across edits and steering fallback.
// A replay must not change the text or retarget a queued message to a new run.
func (e Entry) inputHash() string {
	if e.Source == "chat" && e.chatInputHash != "" {
		return e.chatInputHash
	}
	return fingerprint(e.Payload)
}

// The web client encodes non-image attachments in a trailer in the text.
func steerText(text string, images int) bool {
	return images == 0 && strings.TrimSpace(text) != "" && !strings.Contains(text, "\n\n[Baton 附件 · v1]\n")
}

func sameChatPlan(r Run, p SessionPlan) bool {
	model := p.Agent.Model
	if model == "" {
		model = p.Agent.Name
	}
	return r.Runtime != nil && r.Runtime.Profile == p.Profile &&
		r.Agent == p.Agent.Name && r.Model == model && r.Effort == p.Agent.Effort
}

// Read the management lease independently of the most recent event. This
// also covers the interval between claim and the provider binding.
func activeChat(tx *sql.Tx, c Control, thread string, now time.Time) (Run, error) {
	if c.Status != "active" || c.Owner == "" || c.Until <= now.UnixMilli() {
		return Run{}, nil
	}
	r, err := get[Run](tx, "run", c.Owner)
	if err != nil {
		return Run{}, err
	}
	if r.ID != c.Owner || r.State != "running" || r.ProjectID != c.ID || r.Thread != thread ||
		r.Epoch != c.Epoch || r.Revision != c.Revision || r.TaskID != "" || r.ScriptID != "" || r.Runtime == nil {
		return Run{}, nil
	}
	e, err := get[Entry](tx, "event", r.EventID)
	if err != nil {
		return Run{}, err
	}
	if e.ID != r.EventID || e.ProjectID != c.ID || e.Thread != thread || e.State != "claimed" ||
		e.LastRun != r.ID || chatChoice(e) == "" {
		return Run{}, nil
	}
	if ok, err := eligible(tx, e); err != nil || !ok {
		return Run{}, err
	}
	return r, nil
}

// PullChat reserves inputs for one live management session. As with Submit,
// lock the session before opening the transaction. Repeated polls return []
// until another matching message arrives.
func (s *Store) PullChat(runID string) ([]Entry, error) {
	if !identifier.MatchString(runID) {
		return nil, invalid("run_id")
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	pulled := []Entry{}
	err := s.transaction(func(tx *sql.Tx) error {
		v, err := s.live(runID)
		if err != nil {
			return err
		}
		t := v.turn
		if t.Management == nil || t.Task != nil || t.Work != nil || t.Script != nil || t.RunID != runID {
			return ErrConflict
		}
		c, err := s.guard(tx, v.tools.token)
		if err != nil {
			return err
		}
		r, err := activeChat(tx, c, t.Event.Thread, s.clock())
		if err != nil {
			return err
		}
		if r.ID != runID || r.EventID != t.Event.ID || r.EventID != v.tools.token.EventID {
			return ErrFenced
		}
		entries, err := list[Entry](tx, "event", `AND data->>'thread_id'=? AND data->>'steer_run_id'=? AND `+pendingChatFilter+` ORDER BY seq`, r.Thread, runID)
		if err != nil {
			return err
		}
		for _, e := range entries {
			text, _ := e.Payload["text"].(string)
			if e.ProjectID != c.ID || e.LastRun != "" || e.Attempts != 0 || !steerText(text, len(e.Images)) {
				continue
			}
			e.State, e.LastRun, e.Attempts = "claimed", runID, 1
			if err = put(tx, "event", e.ID, e); err != nil {
				return err
			}
			pulled = append(pulled, e)
		}
		if v.active.Err() != nil {
			return ErrConflict
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return pulled, nil
}

// Complete the reservations in the owner's transaction, including on a
// terminal tool submission. On failure or interruption, restore the original
// queue slots. Unpulled requests always revert to ordinary pending messages.
func settleChat(tx *sql.Tx, r Run, owner Entry, success bool) error {
	if chatChoice(owner) == "" {
		return nil
	}
	entries, err := list[Entry](tx, "event", `AND data->>'thread_id'=? AND data->>'steer_run_id'=?
		AND data->>'state' IN ('pending','claimed') AND `+chatMessageFilter, r.Thread, r.ID)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.State == "claimed" && e.LastRun != r.ID {
			return ErrConflict
		}
		if success && e.State == "claimed" {
			e.State = "consumed"
		} else {
			e.State, e.LastRun, e.Attempts, e.SteerRun = "pending", "", 0, ""
		}
		if err = put(tx, "event", e.ID, e); err != nil {
			return err
		}
	}
	return nil
}

type ChatQueueInput struct {
	Thread  string  `json:"thread_id"`
	EventID string  `json:"event_id"`
	Action  string  `json:"action"`
	Text    *string `json:"text,omitempty"`
	RunID   string  `json:"run_id,omitempty"`
}

func (s *Store) UpdateChatQueue(in ChatQueueInput) (Entry, error) {
	if !identifier.MatchString(in.Thread) || !identifier.MatchString(in.EventID) ||
		(in.Action == "edit") != (in.Text != nil) || (in.Action == "now") != (in.RunID != "") {
		return Entry{}, ErrInvalid
	}
	var e Entry
	err := s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		e, err = get[Entry](tx, "event", in.EventID)
		if err != nil {
			return err
		}
		if e.ID != in.EventID || e.Thread != in.Thread || e.ProjectID != c.ID || e.Type != "user.message" ||
			chatChoice(e) == "" || e.Payload == nil || e.LastRun != "" || e.Attempts != 0 {
			return ErrConflict
		}
		if e.State == "suppressed" && in.Action == "cancel" {
			return nil
		}
		if e.State != "pending" {
			return ErrConflict
		}
		switch in.Action {
		case "cancel":
			e.State, e.SteerRun = "suppressed", ""
		case "edit":
			if strings.TrimSpace(*in.Text) == "" && len(e.Images) == 0 {
				return invalid("text or images required")
			}
			e.chatInputHash = e.inputHash()
			e.Payload["text"] = *in.Text
			if !steerText(*in.Text, len(e.Images)) {
				e.SteerRun = ""
			}
		case "now":
			now := s.clock()
			run, err := activeChat(tx, c, in.Thread, now)
			if err != nil {
				return err
			}
			if run.ID != in.RunID {
				return ErrConflict
			}
			if err = interruptRun(tx, &c, run, now, true); err != nil {
				return err
			}
			e.SteerRun = ""
			if err = promoteChat(tx, e); err != nil {
				return err
			}
		default:
			return invalid("chat queue action")
		}
		return put(tx, "event", e.ID, e)
	})
	if err != nil {
		return Entry{}, err
	}
	// Never wait on sessionMu here. A connector holding it may be waiting
	// for the very context that this cancellation stops.
	if in.Action == "now" {
		s.cancelRun(in.RunID)
	}
	s.signal()
	return e, nil
}

// Rotate only the pending chat slots of this thread through the selected
// event. Other threads, ordinary events and scripts keep their exact slots.
// The same order drives claimFor, queue reads and snapshot export.
func promoteChat(tx *sql.Tx, e Entry) error {
	rows, err := tx.Query(`SELECT seq FROM records WHERE kind='event' AND data->>'thread_id'=?
		AND `+pendingChatFilter+` AND seq <= (SELECT seq FROM records WHERE kind='event' AND id=?)
		ORDER BY seq DESC`, e.Thread, e.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var slots []int64
	for rows.Next() {
		var seq int64
		if err = rows.Scan(&seq); err != nil {
			return err
		}
		slots = append(slots, seq)
	}
	if err = rows.Err(); err != nil || len(slots) < 2 {
		return err
	}
	// Auto-assigned sequences start at one. Park the selected row at zero
	// within this transaction to free its slot before shifting the others.
	slots = append(slots, 0)
	free := int64(0)
	for _, seq := range slots {
		if _, err = tx.Exec("UPDATE records SET seq=? WHERE seq=?", free, seq); err != nil {
			return err
		}
		free = seq
	}
	return nil
}
