package core

import "slices"

// EffortLevels returns a fresh list for a provider. Empty effort inherits the configured default.
func EffortLevels(name string) []string {
	switch name {
	case "codebuddy":
		return []string{"minimal", "low", "medium", "high", "xhigh", "max"}
	case "codex":
		return []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
	case "claude":
		return []string{"low", "medium", "high", "max"}
	case "agy":
		return []string{"none", "low", "medium", "high", "xhigh", "max"}
	case "qodercli":
		return []string{"low", "medium", "high"}
	}
	return nil
}
func ValidEffort(provider, effort string) bool {
	return effort == "" || slices.Contains(EffortLevels(provider), effort)
}
