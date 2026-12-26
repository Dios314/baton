package core

import "time"

// ChatSession is a project conversation, independent of any native CLI process.
// Agent selects the next provider ("default" follows the project). The last
// observed execution may differ from that selection.
type ChatSession struct {
	Execution Execution `json:"execution,omitzero"`
	ProjectID string    `json:"project_id"`
	Thread    string    `json:"thread_id"`
	Title     string    `json:"title"`
	Updated   time.Time `json:"updated_at"`
	Turns     int       `json:"turns"`
	State     string    `json:"state"`
	Agent     string    `json:"chat_agent"`
	LastAgent string    `json:"agent,omitempty"`
	Model     string    `json:"model,omitempty"`
	Effort    string    `json:"effort,omitempty"`
	Session   string    `json:"session_id,omitempty"`
	RunID     string    `json:"run_id,omitempty"`
}
