package core

import (
	"encoding/json"
	"time"
)

// TaskSpec is a project-local task definition. The runtime owns status and leases.
type TaskSpec struct {
	ID          string   `json:"task_id"`
	Thread      string   `json:"thread_id,omitempty"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Acceptance  string   `json:"acceptance,omitempty"`
	Verify      string   `json:"verify,omitempty"`
	Priority    int      `json:"priority"`
	DependsOn   []string `json:"depends_on,omitempty"`
}
type Task struct {
	TaskSpec
	Status          string    `json:"status"`
	Version         int       `json:"version"`
	LastEvent       string    `json:"last_event_id,omitempty"`
	DraftRun        string    `json:"draft_run_id,omitempty"`
	RunID           string    `json:"run_id,omitempty"`
	Attempts        int       `json:"attempts"`
	VerifyVersion   int64     `json:"verify_version,omitempty"`
	VerifySHA       string    `json:"verify_sha256,omitempty"`
	VerifyAttempts  int       `json:"verify_attempts,omitempty"`
	VerifyEventID   string    `json:"verify_event_id,omitempty"`
	VerifyReceiptID string    `json:"verify_receipt_id,omitempty"`
	Misses          int       `json:"misses,omitempty"`
	QuestionID      string    `json:"question_id,omitempty"`
	WaitKind        string    `json:"wait_kind,omitempty"`
	WakeupID        string    `json:"wakeup_id,omitempty"`
	ResumeReceiptID string    `json:"resume_receipt_id,omitempty"`
	Result          string    `json:"result,omitempty"`
	Error           string    `json:"error,omitempty"`
	ReadyMS         int64     `json:"ready_ms,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`

	FailureKind       string `json:"failure_kind,omitempty"`
	TransientFailures int    `json:"transient_failures,omitempty"`
}

// Before wakeups, a waiting task always referred to a question. An answered
// question can also be present during a retry, when the task is no longer waiting.
func (t *Task) UnmarshalJSON(data []byte) error {
	type record Task
	if err := json.Unmarshal(data, (*record)(t)); err != nil {
		return err
	}
	if t.Status == "waiting" && t.WaitKind == "" && t.QuestionID != "" && t.WakeupID == "" {
		t.WaitKind = "question"
	}
	return nil
}

func (t *Task) clearWait() {
	t.WaitKind, t.QuestionID, t.WakeupID, t.ResumeReceiptID = "", "", "", ""
}

type TaskPatch struct {
	Version     int       `json:"version"`
	Title       *string   `json:"title,omitempty"`
	Description *string   `json:"description,omitempty"`
	Acceptance  *string   `json:"acceptance,omitempty"`
	Verify      *string   `json:"verify,omitempty"`
	Priority    *int      `json:"priority,omitempty"`
	DependsOn   *[]string `json:"depends_on,omitempty"`
}
type TaskAction struct {
	RunID   string `json:"run_id,omitempty"`
	Version int    `json:"version,omitempty"`
	Result  string `json:"result,omitempty"`
}
type TaskClaim struct {
	RunID string `json:"run_id"`
	ID    string `json:"task_id,omitempty"`
}
