package core

import "time"

// WakeupSpec describes one project-local subscription. Relative deadlines
// are resolved once, when the caller's idempotency key is accepted.
type WakeupSpec struct {
	MaxFires    int           `json:"max_fires,omitempty"`
	Cooldown    int64         `json:"cooldown_seconds,omitempty"`
	Key         string        `json:"key"`
	SourceRunID string        `json:"source_run_id,omitempty"`
	Thread      string        `json:"thread_id,omitempty"`
	Target      WakeupTarget  `json:"target"`
	Trigger     WakeupTrigger `json:"trigger"`
	Mode        string        `json:"mode,omitempty"`
	Instruction string        `json:"instruction"`
	ExpiresIn   int64         `json:"expires_in_seconds,omitempty"`
	ExpiresAt   *time.Time    `json:"expires_at,omitempty"`
	OnTimeout   string        `json:"on_timeout,omitempty"`
}
type WakeupTarget struct {
	Kind     string `json:"kind"`
	ScriptID string `json:"script_id,omitempty"`
	TaskID   string `json:"task_id,omitempty"`
}
type WakeupTrigger struct {
	Source     string           `json:"source,omitempty"`
	SignalType string           `json:"signal_type,omitempty"`
	Path       string           `json:"path,omitempty"`
	Kind       string           `json:"kind"`
	At         *time.Time       `json:"at,omitempty"`
	After      int64            `json:"after_seconds,omitempty"`
	Event      string           `json:"event,omitempty"`
	TaskID     string           `json:"task_id,omitempty"`
	ScriptID   string           `json:"script_id,omitempty"`
	Condition  *WakeupCondition `json:"condition,omitempty"`
	Match      string           `json:"match,omitempty"`
}
type WakeupCondition struct {
	Path          string   `json:"path,omitempty"`
	CheckID       string   `json:"check_id,omitempty"`
	Interval      int64    `json:"interval_seconds,omitempty"`
	Type          string   `json:"type"`
	IDs           []string `json:"ids,omitempty"`
	All           string   `json:"all,omitempty"`
	WakeOnBlocked bool     `json:"wake_on_blocked,omitempty"`
	EventID       string   `json:"event_id,omitempty"`
}
type Wakeup struct {
	LastStartedMS    int64      `json:"last_started_ms,omitempty"`
	NextDeliveryMS   int64      `json:"next_delivery_ms,omitempty"`
	Fires            int        `json:"fires,omitempty"`
	LastFired        *time.Time `json:"last_fired,omitempty"`
	LastMatched      bool       `json:"last_matched,omitempty"`
	LastMatchKey     string     `json:"last_match_key,omitempty"`
	CheckVersion     int64      `json:"check_version,omitempty"`
	CheckSHA         string     `json:"check_sha256,omitempty"`
	CheckDueMS       int64      `json:"check_due_ms,omitempty"`
	CheckState       string     `json:"check_state,omitempty"`
	CheckFingerprint string     `json:"check_fingerprint,omitempty"`
	CheckSummary     string     `json:"check_summary,omitempty"`
	CheckFailures    int        `json:"check_failures,omitempty"`
	CheckedAt        *time.Time `json:"checked_at,omitempty"`
	Lineage          []string   `json:"lineage,omitempty"`
	WakeupSpec
	Revision      int64      `json:"revision"`
	State         string     `json:"state"`
	CreatedAt     time.Time  `json:"created_at"`
	DueMS         int64      `json:"due_ms"`
	Deadline      *time.Time `json:"deadline,omitempty"`
	ReceiptID     string     `json:"receipt_id,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	ChatAgent     string     `json:"chat_agent,omitempty"`
	Execution     Execution  `json:"execution,omitzero"`
	SourceEventID string     `json:"source_event_id,omitempty"`
	ScriptVersion int64      `json:"script_version,omitempty"`
	ScriptSHA     string     `json:"script_sha256,omitempty"`
	Baseline      string     `json:"baseline,omitempty"`
}
type WakeupReceipt struct {
	Sequence      int            `json:"sequence,omitempty"`
	LeaderID      string         `json:"leader_id,omitempty"`
	Lineage       []string       `json:"lineage,omitempty"`
	ID            string         `json:"receipt_id"`
	Key           string         `json:"key"`
	Revision      int64          `json:"revision"`
	TriggerKey    string         `json:"trigger_key"`
	Reason        string         `json:"reason"`
	At            time.Time      `json:"observed_at"`
	Instruction   string         `json:"instruction"`
	Observed      map[string]any `json:"observed,omitempty"`
	SourceEventID string         `json:"source_event_id,omitempty"`
	EventID       string         `json:"event_id,omitempty"`
	TaskID        string         `json:"task_id,omitempty"`
	RunID         string         `json:"run_id,omitempty"`
	State         string         `json:"state"`
	ProcessedAt   *time.Time     `json:"processed_at,omitempty"`
}
type WakeupExplanation struct {
	Rule     Wakeup         `json:"rule"`
	Met      bool           `json:"met"`
	Detail   string         `json:"detail"`
	Observed map[string]any `json:"observed,omitempty"`
}
type TaskWait struct {
	RunID       string        `json:"run_id"`
	RunScript   string        `json:"run_script,omitempty"`
	Trigger     WakeupTrigger `json:"trigger,omitzero"`
	Instruction string        `json:"instruction"`
	ExpiresIn   int64         `json:"expires_in_seconds,omitempty"`
	ExpiresAt   *time.Time    `json:"expires_at,omitempty"`
	OnTimeout   string        `json:"on_timeout,omitempty"`
}

type SignalInput struct {
	Source  string         `json:"source"`
	Key     string         `json:"source_event_id"`
	Type    string         `json:"type"`
	Payload map[string]any `json:"payload"`
}
type Signal struct {
	OriginEventID string `json:"origin_event_id,omitempty"`
	SignalInput
	ID string    `json:"signal_id"`
	At time.Time `json:"received_at"`
}
