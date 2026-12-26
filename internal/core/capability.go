package core

import "time"

// Capability is the allowlisted, transient view of a single host CLI.
// AgentInfo describes host defaults, not the result of catalog discovery.
type Capability struct {
	AgentInfo
	Models    []ModelOption `json:"models"`
	Efforts   []string      `json:"efforts,omitempty"`
	Quotas    []QuotaWindow `json:"quotas,omitempty"`
	Source    string        `json:"source,omitempty"`
	Status    string        `json:"status"`
	CheckedAt time.Time     `json:"checked_at"`
}
type ModelOption struct {
	ID      string `json:"id"`
	Label   string `json:"label,omitempty"`
	Default bool   `json:"default,omitempty"`
	// nil means no model-level information. An explicit empty list means no levels.
	Efforts []string `json:"efforts"`
}
type QuotaWindow struct {
	Group     string     `json:"group,omitempty"`
	Window    string     `json:"window"`
	Remaining float64    `json:"remaining_percent"`
	ResetsAt  *time.Time `json:"resets_at,omitempty"`
}
