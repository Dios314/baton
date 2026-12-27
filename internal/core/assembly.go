package core

import (
	"database/sql"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"

	"alwayson/skills"
)

// SessionPlan is a snapshot taken by claimFor, never serialized. No new
// configuration can race the lookup of the program or its arguments.
type SessionPlan struct {
	projectAgent string // configured developer before any per-chat override
	Profile      string
	Agent        AgentInfo
	Env          map[string]string
	Skills       map[string]SkillPackage
	MCP          map[string]MCPServer
	Instructions []string
}

type SkillInfo struct {
	Version string `json:"version,omitempty"`
	SHA     string `json:"sha256"`
	Files   int    `json:"files"`
}

type RuntimeReceipt struct {
	Profile      string               `json:"profile,omitempty"`
	Env          []string             `json:"env_keys"`
	Skills       map[string]SkillInfo `json:"skills"`
	MCP          map[string]string    `json:"mcp"`
	Instructions []string             `json:"instructions,omitempty"`
}

func skillIndex(bundles map[string]SkillPackage) map[string]SkillInfo {
	index := map[string]SkillInfo{"baton": {Version: "builtin", SHA: digest([]byte(skills.AlwaysOn)), Files: 1}}
	for k, v := range bundles {
		index[k] = SkillInfo{v.Version, fingerprint(v.Files), len(v.Files)}
	}
	return index
}

func serverIndex(servers map[string]MCPServer) map[string]string {
	index := map[string]string{}
	for k, v := range servers {
		index[k] = v.Type
	}
	return index
}

func envNames(m map[string]string) []string {
	if len(m) == 0 {
		return []string{}
	}
	return slices.Sorted(maps.Keys(m))
}

func (p SessionPlan) receipt() *RuntimeReceipt {
	return &RuntimeReceipt{Profile: p.Profile, Env: envNames(p.Env), Skills: skillIndex(p.Skills), MCP: serverIndex(p.MCP), Instructions: p.Instructions}
}

func (c RuntimeConfig) plan(profile, fallback string, choices []AgentInfo) SessionPlan {
	v := c.Profiles[profile]
	if v.Provider != "" {
		fallback = v.Provider
	}
	selected := AgentInfo{Name: fallback}
	for _, a := range choices {
		if a.Name == fallback {
			selected = a
			break
		}
	}
	if v.Model != "" {
		if (selected.DynamicEffort || selected.Name == "codebuddy") && selected.Model != v.Model {
			selected.Effort = ""
			if selected.Name == "codebuddy" && v.Model == "deepseek-v4.1-flash" {
				selected.Effort = "max"
			}
		}
		selected.Model = v.Model
	}
	if v.Effort != "" {
		selected.Effort = v.Effort
	}
	p := SessionPlan{Profile: profile, Agent: selected, Instructions: v.Instructions, Env: maps.Clone(c.Env), Skills: map[string]SkillPackage{}, MCP: map[string]MCPServer{}}
	maps.Copy(p.Env, v.Env)
	for _, k := range v.Skills {
		if k != "baton" {
			p.Skills[k] = c.Skills[k]
		}
	}
	for _, k := range v.MCP {
		p.MCP[k] = c.MCP[k]
	}
	return p
}

// Expand only host-owned references in values. Never look up arbitrary
// environment variables. The resolved maps belong only to this launch.
func (p SessionPlan) Resolve() (map[string]string, map[string]MCPServer, []string) {
	missing := map[string]bool{}
	expand := func(m map[string]string, header bool) map[string]string {
		if m == nil {
			return nil
		}
		values := map[string]string{}
		for k, v := range m {
			values[k] = secretRef.ReplaceAllStringFunc(v, func(ref string) string {
				name := secretRef.FindStringSubmatch(ref)[1]
				value := os.Getenv("BATON_SECRET_" + name)
				if value == "" || len(value) > 65536 || header && strings.ContainsAny(value, "\r\n") {
					missing["secret."+name] = true
					return ""
				}
				return value
			})
		}
		return values
	}
	env := expand(p.Env, false)
	servers := map[string]MCPServer{}
	for k, v := range p.MCP {
		if v.Type == "stdio" {
			if path, err := exec.LookPath(v.Command); err != nil || !strings.HasPrefix(path, "/") {
				missing["mcp."+k+".command"] = true
			}
		}
		v.Env = expand(v.Env, false)
		v.Headers = expand(v.Headers, true)
		servers[k] = v
	}
	if !p.Agent.Available {
		missing["provider."+p.Agent.Name] = true
	}
	if len(missing) > 0 {
		return nil, nil, slices.Sorted(maps.Keys(missing))
	}
	return env, servers, []string{}
}

type RuntimeView struct {
	Revision    int64    `json:"revision"`
	Active      string   `json:"active"`
	Items       any      `json:"items,omitempty"`
	ProfileKeys []string `json:"profile_keys,omitzero"`
	*RuntimeReceipt
	Agent   *AgentInfo `json:"agent,omitempty"`
	Missing []string   `json:"missing,omitempty"`
	Ready   *bool      `json:"ready,omitempty"`
}

func (s *Store) RuntimeView(kind, profile, fallback string, choices []AgentInfo) (view RuntimeView, err error) {
	err = s.transaction(func(tx *sql.Tx) error {
		ctrl, e := control(tx)
		if e != nil {
			return e
		}
		c, e := loadRuntime(tx)
		if e != nil {
			return e
		}
		view.Revision, view.Active = ctrl.Revision, c.Active
		switch kind {
		case "env":
			view.Items = envNames(c.Env)
			view.ProfileKeys = envNames(c.Profiles[c.Active].Env)
		case "skill":
			view.Items = skillIndex(c.Skills)
		case "mcp":
			view.Items = serverIndex(c.MCP)
		case "executions":
			// This view only contains fields needed to select an execution. A client
			// cannot accidentally resubmit masked environment values.
			if ctrl.Agent != "" {
				fallback = ctrl.Agent
			}
			selected := c.plan(c.Active, fallback, choices).Agent
			view.Agent = &selected
			items := map[string]Profile{}
			for name, p := range c.Profiles {
				items[name] = Profile{Provider: p.Provider, Model: p.Model, Effort: p.Effort}
			}
			view.Items = items
		case "profile":
			// Only advertise names of variables, never their contents.
			for k, v := range c.Profiles {
				for key := range v.Env {
					v.Env[key] = "[redacted]"
				}
				c.Profiles[k] = v
			}
			view.Items = c.Profiles
		case "inspect":
			if profile == "" {
				profile = c.Active
			}
			if _, ok := c.Profiles[profile]; !ok && profile != "" {
				return ErrMissing
			}
			if ctrl.Agent != "" {
				fallback = ctrl.Agent
			}
			plan := c.plan(profile, fallback, choices)
			view.RuntimeReceipt = plan.receipt()
			view.Agent = &plan.Agent
			_, _, view.Missing = plan.Resolve()
			for _, k := range plan.Instructions {
				d, e := get[Document](tx, "doc", k)
				if e != nil || d.Deleted {
					view.Missing = append(view.Missing, "file."+k)
				}
			}
			ready := len(view.Missing) == 0
			view.Ready = &ready
		default:
			return ErrMissing
		}
		return nil
	})
	return
}

func chatProvider(choices []AgentInfo, name string) (AgentInfo, error) {
	for _, provider := range choices {
		if provider.Name == name {
			if !provider.Available {
				return AgentInfo{}, fmt.Errorf("%w: %s is not installed", ErrUnavailable, name)
			}
			return provider, nil
		}
	}
	return AgentInfo{}, invalid("unknown chat agent")
}

// Resolve the new run atomically at claim. Later edits only affect future claims.
func (r *Run) selectRuntime(tx *sql.Tx, choices []AgentInfo, entry Entry) error {
	if r.Phase == ExecuteScript || choices == nil {
		return nil
	}
	cfg, err := loadRuntime(tx)
	if err != nil {
		return err
	}
	var x Execution
	if chat := chatChoice(entry); chat != "" {
		x = entry.Execution
		if chat != "default" {
			x.Provider = chat
		}
	} else if entry.WorkID != "" {
		w, err := get[Work](tx, "work", entry.WorkID)
		if err != nil {
			return err
		}
		x = w.Execution
	}
	plan, err := cfg.executionPlan(r.Agent, choices, x)
	if err != nil {
		return err
	}
	r.Agent, r.Model, r.Effort = plan.Agent.Name, plan.Agent.Model, plan.Agent.Effort
	if r.Model == "" {
		r.Model = r.Agent
	}
	r.Runtime = plan.receipt()
	r.plan = &plan
	return nil
}

func MissingDependencies(missing []string) error {
	return fmt.Errorf("%w: missing runtime dependencies %s", ErrUnavailable, strings.Join(missing, ", "))
}
