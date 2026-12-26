package core

import (
	"maps"
	"slices"
	"strings"
	"unicode"
)

// executionPlan resolves a scope's execution selection on top of the project
// default. Empty override fields inherit; a non-empty profile must name an
// existing profile, and a non-empty provider selects a host CLI explicitly.
func (cfg RuntimeConfig) executionPlan(fallback string, choices []AgentInfo, x Execution) (SessionPlan, error) {
	if cfg.Active != "" {
		if _, ok := cfg.Profiles[cfg.Active]; !ok {
			return SessionPlan{}, invalid("unknown active profile %q", cfg.Active)
		}
	}
	project := cfg.plan(cfg.Active, fallback, choices)

	profile := cfg.Active
	if x.Profile != "" {
		if _, ok := cfg.Profiles[x.Profile]; !ok {
			return SessionPlan{}, invalid("unknown profile %q", x.Profile)
		}
		profile = x.Profile
	}
	plan := cfg.plan(profile, fallback, choices)
	plan.projectAgent = project.Agent.Name

	if x.Provider == "default" {
		return SessionPlan{}, invalid("provider must be empty to inherit, not default")
	}
	if x.Provider != "" {
		chosen, err := chatProvider(choices, x.Provider)
		if err != nil {
			return SessionPlan{}, err
		}
		if chosen.Name != plan.Agent.Name {
			plan.Agent = chosen
		}
	} else if x.Profile != "" {
		// A profile chosen explicitly must still have its effective provider
		// installed on this host. The untouched default path keeps the legacy
		// behavior where Resolve reports missing providers.
		if _, err := chatProvider(choices, plan.Agent.Name); err != nil {
			return SessionPlan{}, err
		}
	}

	if x.Model != "" {
		if (plan.Agent.DynamicEffort || plan.Agent.Name == "codebuddy") && plan.Agent.Model != x.Model {
			plan.Agent.Effort = ""
			if plan.Agent.Name == "codebuddy" && x.Model == "deepseek-v4.1-flash" {
				plan.Agent.Effort = "max"
			}
		}
		plan.Agent.Model = x.Model
	}
	if x.Effort != "" {
		plan.Agent.Effort = x.Effort
	}

	if !ValidModelID(plan.Agent.Model) {
		return SessionPlan{}, invalid("invalid model name")
	}
	if !EffortToken(plan.Agent.Effort) || (!plan.Agent.DynamicEffort && !ValidEffort(plan.Agent.Name, plan.Agent.Effort)) {
		return SessionPlan{}, invalid("invalid effort %q for provider %q", plan.Agent.Effort, plan.Agent.Name)
	}
	return cloneExecutionPlan(plan), nil
}

// ValidModelID validates the optional model token passed to an adapter.
func ValidModelID(model string) bool {
	if model == "" {
		return true
	}
	if len(model) > 200 || strings.HasPrefix(model, "-") {
		return false
	}
	for _, r := range model {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func cloneExecutionPlan(plan SessionPlan) SessionPlan {
	plan.Env = maps.Clone(plan.Env)
	plan.Instructions = slices.Clone(plan.Instructions)
	skills := make(map[string]SkillPackage, len(plan.Skills))
	for name, pkg := range plan.Skills {
		pkg.Files = maps.Clone(pkg.Files)
		skills[name] = pkg
	}
	plan.Skills = skills
	servers := make(map[string]MCPServer, len(plan.MCP))
	for name, server := range plan.MCP {
		server.Args = slices.Clone(server.Args)
		server.Env = maps.Clone(server.Env)
		server.Headers = maps.Clone(server.Headers)
		servers[name] = server
	}
	plan.MCP = servers
	return plan
}
