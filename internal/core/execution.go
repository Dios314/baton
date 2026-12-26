package core

// Execution names a runtime profile and optional overrides for one scope.
type Execution struct {
	Profile  string `json:"profile,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
}

type WorkExecutionChange struct {
	Execution     *Execution `json:"execution"`
	ConfigVersion *int       `json:"config_version"`
}
