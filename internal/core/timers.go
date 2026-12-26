package core

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Schedule struct {
	ScriptID    string    `json:"script_id,omitempty"`
	Key         string    `json:"key"`
	Due         time.Time `json:"due_at"`
	Instruction string    `json:"instruction"`
	Every       int64     `json:"every_seconds,omitempty"`
	Daily       string    `json:"daily,omitempty"`
	CancelOn    string    `json:"cancel_on,omitempty"`
	Version     int64     `json:"version,omitempty"`
}
type Timer struct {
	Schedule
	ID     string `json:"timer_id"`
	Thread string `json:"thread_id"`
	State  string `json:"state"`
	DueMS  int64  `json:"due_ms"`
}
type Trigger struct {
	ID          string `json:"timer_id"`
	Version     int64  `json:"version"`
	Instruction string `json:"instruction"`
}

func setTimer(tx *sql.Tx, thread string, sch Schedule, now time.Time) (Timer, error) {
	if sch.ScriptID != "" {
		if _, err := activeScript(tx, sch.ScriptID); err != nil {
			return Timer{}, err
		}
		if sch.Instruction == "" {
			sch.Instruction = sch.ScriptID
		}
	}
	if !identifier.MatchString(thread) || !identifier.MatchString(sch.Key) || strings.TrimSpace(sch.Instruction) == "" ||
		sch.Every < 0 || sch.Every > 31536000 || (sch.Every > 0 && sch.Every < 60) {
		return Timer{}, invalid("invalid timer, minimum interval is 60 seconds")
	}
	if sch.Daily != "" {
		if _, err := time.Parse("15:04", sch.Daily); err != nil || sch.Every > 0 || len(sch.Daily) != 5 {
			return Timer{}, invalid("use daily HH:MM or every_seconds")
		}
		c, err := control(tx)
		if err != nil {
			return Timer{}, err
		}
		sch.Due = nextDay(now, sch.Daily, c.Timezone)
	}
	if sch.Due.IsZero() {
		return Timer{}, invalid("due_at")
	}
	sch.Due = sch.Due.UTC()
	t, err := get[Timer](tx, "timer", sch.Key)
	if err == nil {
		if t.Thread != thread {
			return t, ErrConflict
		}
		if t.State == "armed" && t.ScriptID == sch.ScriptID && t.Instruction == sch.Instruction && t.Every == sch.Every && t.Daily == sch.Daily && t.CancelOn == sch.CancelOn && t.Due.Equal(sch.Due) {
			return t, nil
		}
		if sch.Version != t.Version {
			return t, ErrConflict
		}
	} else if !errors.Is(err, ErrMissing) {
		return t, err
	} else if sch.Version != 0 {
		return t, ErrConflict
	}
	sch.Version++
	t = Timer{Schedule: sch, ID: sch.Key, Thread: thread, State: "armed", DueMS: sch.Due.UnixMilli()}
	return t, put(tx, "timer", t.ID, t)
}

// Walk real minutes so a spring gap advances to the first valid wall time,
// and an autumn fold produces only the first occurrence on that calendar day.
func nextDay(now time.Time, hhmm, zone string) time.Time {
	loc, _ := time.LoadLocation(zone)
	local := now.In(loc)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	last := ""
	for t := start; ; t = t.Add(time.Minute) {
		day := t.Format("2006-01-02")
		if day != last && t.Format("15:04") >= hhmm {
			if t.After(now) {
				return t.UTC()
			}
			last = day
		}
	}
}
func cancelTimer(tx *sql.Tx, id string, v int64) error {
	t, err := get[Timer](tx, "timer", id)
	if err != nil {
		return err
	}
	if t.State == "cancelled" && t.Version == v+1 {
		return nil
	}
	if v != t.Version || t.State == "cancelled" {
		return ErrConflict
	}
	t.Version++
	t.State = "cancelled"
	return put(tx, "timer", id, t)
}
func (s *Store) SetTimer(thread string, sch Schedule) (t Timer, err error) {
	err = s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		t, err = setTimer(tx, thread, sch, s.clock())
		return err
	})
	if err == nil {
		s.signal()
	}
	return
}
func (s *Store) Cancel(id string, version int64) error {
	return s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		return cancelTimer(tx, id, version)
	})
}
func (s *Store) Timers() ([]Timer, error) {
	return list[Timer](s.db, "timer", "ORDER BY data->>'due_ms'")
}

func fire(tx *sql.Tx, c Control, now time.Time) error {
	timers, err := list[Timer](tx, "timer", "AND data->>'state'='armed' AND data->>'due_ms'<=? ORDER BY data->>'due_ms' LIMIT 50", now.UnixMilli())
	if err != nil {
		return err
	}
	for _, t := range timers {
		trig := Trigger{t.ID, t.Version, t.Instruction}
		_, err = enqueue(tx, Event{ScriptID: t.ScriptID, Thread: t.Thread, ProjectID: c.ID, Type: "timer.due", Source: "scheduler", Key: timerKey(t.ID, t.Version, t.Due), Payload: payload(trig), At: t.Due}, now)
		if err != nil {
			return err
		}
		switch {
		case t.Daily != "":
			t.Due = nextDay(now, t.Daily, c.Timezone)
		case t.Every > 0:
			step := t.Every * 1000
			t.Due = time.UnixMilli(t.DueMS + ((now.UnixMilli()-t.DueMS)/step+1)*step).UTC()
		default:
			t.State = "fired"
		}
		t.DueMS = t.Due.UnixMilli()
		if err = put(tx, "timer", t.ID, t); err != nil {
			return err
		}
	}
	return nil
}

func current(tx *sql.Tx, e Event) (bool, error) {
	switch e.Type {
	case "timer.due":
		t, err := get[Timer](tx, "timer", fmt.Sprint(e.Payload["timer_id"]))
		if errors.Is(err, ErrMissing) {
			return false, nil
		}
		return t.State != "cancelled" && fmt.Sprint(t.Version) == fmt.Sprint(e.Payload["version"]), err
	case "question.answered":
		q, err := get[Question](tx, "question", fmt.Sprint(e.Payload["question_id"]))
		if err != nil {
			return false, err
		}
		if q.State != "answered" {
			return false, nil
		}
		return q.validRefs(tx)
	}
	return true, nil
}
