// Package logbook stores bounded, structured timelines of Baton activity.
// There is intentionally no free-text message, payload or user-supplied map.
package logbook

import "time"

type Entry struct {
	Seq        int64     `json:"seq,omitempty"`
	At         time.Time `json:"at"`
	Level      string    `json:"level"`
	Kind       string    `json:"kind"`
	Action     string    `json:"action"`
	ProjectID  string    `json:"project_id,omitempty"`
	ObjectID   string    `json:"object_id,omitempty"`
	ThreadID   string    `json:"thread_id,omitempty"`
	EventID    string    `json:"event_id,omitempty"`
	RunID      string    `json:"run_id,omitempty"`
	TaskID     string    `json:"task_id,omitempty"`
	WakeupID   string    `json:"wakeup_id,omitempty"`
	ReceiptID  string    `json:"receipt_id,omitempty"`
	QuestionID string    `json:"question_id,omitempty"`
	ScriptID   string    `json:"script_id,omitempty"`
	TimerID    string    `json:"timer_id,omitempty"`
	WorkID     string    `json:"work_id,omitempty"`
	RequestID  string    `json:"request_id,omitempty"`
	EventType  string    `json:"event_type,omitempty"`
	State      string    `json:"state,omitempty"`
	Previous   string    `json:"previous,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	Agent      string    `json:"agent,omitempty"`
	Model      string    `json:"model,omitempty"`
	Effort     string    `json:"effort,omitempty"`
	Phase      string    `json:"phase,omitempty"`
	Outcome    string    `json:"outcome,omitempty"`
	Attempt    int       `json:"attempt,omitempty"`
	Revision   int64     `json:"revision,omitempty"`
	DueMS      int64     `json:"due_ms,omitempty"`
	DurationMS int64     `json:"duration_ms,omitempty"`
	ExitCode   *int      `json:"exit_code,omitempty"`
	Tokens     int       `json:"tokens,omitempty"`
	Method     string    `json:"method,omitempty"`
	Route      string    `json:"route,omitempty"`
	Status     int       `json:"status,omitempty"`
}

type Query struct {
	After                                                                                                                                             *int64
	Before                                                                                                                                            int64
	Limit                                                                                                                                             int
	Since                                                                                                                                             time.Time
	State, Reason, EventType                                                                                                                          string
	Level, Kind, Action, ProjectID, ObjectID, ThreadID, EventID, RunID, TaskID, WakeupID, ReceiptID, QuestionID, ScriptID, TimerID, WorkID, RequestID string
}

type Page struct {
	Items  []Entry `json:"items"`
	Next   int64   `json:"next"`
	More   bool    `json:"more"`
	Oldest int64   `json:"oldest"`
	Latest int64   `json:"latest"`
	Gap    bool    `json:"gap"`
}
