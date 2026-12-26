package core

import (
	"regexp"
	"slices"
)

var effortFlag = regexp.MustCompile("^[a-z][a-z0-9_-]{0,39}$")

// EffortToken validates storage and argv syntax independently of any CLI
// version. New levels advertised by a native host must survive a restart.
func EffortToken(v string) bool { return v == "" || effortFlag.MatchString(v) }

// EffortLevels is the legacy validation policy for fixed hosts and bootstrap
// defaults only. Never use it to populate the runtime catalog or a picker.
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
