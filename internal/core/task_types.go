package core

import "time"

// TaskSpec is a project-local task definition. The runtime owns status and leases.
type TaskSpec struct {
	ID          string   `json:"task_id"`
	Thread      string   `json:"thread_id,omitempty"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Acceptance  string   `json:"acceptance,omitempty"`
	Priority    int      `json:"priority"`
	DependsOn   []string `json:"depends_on,omitempty"`
}
type Task struct {
	TaskSpec
	Status     string    `json:"status"`
	Version    int       `json:"version"`
	LastEvent  string    `json:"last_event_id,omitempty"`
	DraftRun   string    `json:"draft_run_id,omitempty"`
	RunID      string    `json:"run_id,omitempty"`
	Attempts   int       `json:"attempts"`
	Misses     int       `json:"misses,omitempty"`
	QuestionID string    `json:"question_id,omitempty"`
	Result     string    `json:"result,omitempty"`
	Error      string    `json:"error,omitempty"`
	ReadyMS    int64     `json:"ready_ms,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}
type TaskPatch struct {
	Version     int       `json:"version"`
	Title       *string   `json:"title,omitempty"`
	Description *string   `json:"description,omitempty"`
	Acceptance  *string   `json:"acceptance,omitempty"`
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
