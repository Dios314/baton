package core

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"alwayson/internal/logbook"
)

// RuntimeConfig contains declarations only. Resolved values never enter a
// record, turn.json, CLI response, or project archive.
type RuntimeConfig struct {
	Env      map[string]string       `json:"env"`
	Skills   map[string]SkillPackage `json:"skills"`
	MCP      map[string]MCPServer    `json:"mcp"`
	Profiles map[string]Profile      `json:"profiles"`
	Active   string                  `json:"active,omitempty"`
}

type SkillPackage struct {
	Version string            `json:"version,omitempty"`
	Files   map[string]string `json:"files"`
}

type MCPServer struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type Profile struct {
	Provider     string            `json:"provider,omitempty"`
	Model        string            `json:"model,omitempty"`
	Effort       string            `json:"effort,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	Skills       []string          `json:"skills,omitempty"`
	MCP          []string          `json:"mcp,omitempty"`
	Instructions []string          `json:"instructions,omitempty"`
}

type RuntimeChange struct {
	Op       string          `json:"op"`
	Name     string          `json:"name,omitempty"`
	Profile  string          `json:"profile,omitempty"`
	Value    json.RawMessage `json:"value,omitempty"`
	Revision *int64          `json:"revision,omitempty"`
}

var (
	envKey       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	secretRef    = regexp.MustCompile(`\$\{secret\.([A-Za-z_][A-Za-z0-9_]{0,95})\}`)
	confidential = regexp.MustCompile(`(?i)(token|secret|password|passwd|api[-_]?key|credential|private[-_]?key|authorization|cookie|access[-_]?key|database_url|dsn)`)
	serverID     = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	headerKey    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
)

func reservedEnv(k string) bool {
	k = strings.ToUpper(k)
	for _, p := range []string{"BATON_", "AO_", "ALWAYSON_", "MULTICA_", "BASH_FUNC_", "LD_", "DYLD_"} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	switch k {
	case "PATH", "HOME", "TMP", "TEMP", "TMPDIR", "PWD", "OLDPWD", "USER", "SHELL", "TERM", "BASH_ENV", "ENV", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "NODE_OPTIONS", "PYTHONPATH", "GIT_CONFIG_COUNT", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM":
		return true
	}
	return false
}

const maxVariables = 256

func validateVariables(m map[string]string, header bool) error {
	if len(m) > maxVariables {
		return invalid("too many variables or headers")
	}
	for k, v := range m {
		if (!header && (!envKey.MatchString(k) || reservedEnv(k))) || (header && !headerKey.MatchString(k)) {
			return invalid("invalid or reserved environment/header name")
		}
		if len(v) > 16384 || strings.ContainsRune(v, 0) || header && strings.ContainsAny(v, "\r\n") || strings.Contains(secretRef.ReplaceAllString(v, ""), "${") {
			return invalid("invalid value or reference for %s", k)
		}
		if confidential.MatchString(k) && !strings.EqualFold(k, "MAX_TOKENS") {
			token := strings.TrimPrefix(v, "Bearer ")
			if token == "" || secretRef.FindString(token) != token {
				return invalid("%s requires a host reference", k)
			}
		}
	}
	return nil
}

func validatePackage(name string, p SkillPackage) error {
	if !identifier.MatchString(name) || strings.EqualFold(name, "baton") || len(p.Files) > 256 ||
		strings.TrimSpace(p.Files["SKILL.md"]) == "" || (p.Version != "" && !identifier.MatchString(p.Version)) {
		return invalid("invalid skill, version or missing SKILL.md")
	}
	total := 0
	for path, body := range p.Files {
		if !fs.ValidPath(path) || path == "." || len(path) > 512 || strings.ContainsAny(path, "\\:\x00\r\n") || strings.ContainsRune(body, 0) {
			return invalid("invalid skill file")
		}
		parts := strings.Split(path, "/")
		for i, part := range parts {
			if len(part) > 255 {
				return invalid("invalid skill path")
			}
			if i > 0 {
				if _, exists := p.Files[strings.Join(parts[:i], "/")]; exists {
					return invalid("skill path collision")
				}
			}
		}
		total += len(body)
		if total > 1<<20 {
			return invalid("skill exceeds 1 MiB")
		}
	}
	return nil
}

func validateServer(name string, s MCPServer) error {
	if !serverID.MatchString(name) {
		return invalid("invalid MCP name")
	}
	switch s.Type {
	case "stdio":
		if strings.TrimSpace(s.Command) == "" || strings.ContainsAny(s.Command, "\x00\r\n") || strings.Contains(s.Command, "${") || s.URL != "" || len(s.Headers) > 0 {
			return invalid("invalid stdio MCP")
		}
		for _, arg := range s.Args {
			if strings.ContainsRune(arg, 0) || strings.Contains(arg, "${") {
				return invalid("put MCP credentials in env")
			}
		}
		return validateVariables(s.Env, false)
	case "http":
		u, e := url.Parse(s.URL)
		if e != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Contains(s.URL, "${") || s.Command != "" || len(s.Args) > 0 || len(s.Env) > 0 {
			return invalid("invalid HTTP MCP, use headers for credentials")
		}
		return validateVariables(s.Headers, true)
	default:
		return invalid("MCP type must be stdio or http")
	}
}

func validBinding(names []string, exists func(string) bool) bool {
	seen := map[string]bool{}
	for _, v := range names {
		if seen[v] || !exists(v) {
			return false
		}
		seen[v] = true
	}
	return true
}

func (c RuntimeConfig) validate() error {
	if c.Env == nil || c.Skills == nil || c.Profiles == nil || c.MCP == nil {
		return invalid("incomplete runtime config")
	}
	if raw, _ := json.Marshal(c); len(raw) > 4<<20 {
		return invalid("runtime config exceeds 4 MiB")
	}
	if err := validateVariables(c.Env, false); err != nil {
		return err
	}
	for k, v := range c.Skills {
		if err := validatePackage(k, v); err != nil {
			return err
		}
	}
	for k, v := range c.MCP {
		if err := validateServer(k, v); err != nil {
			return err
		}
	}
	if _, ok := c.Profiles[c.Active]; !ok && c.Active != "" {
		return invalid("unknown active profile")
	}
	for k, p := range c.Profiles {
		if len(p.Skills) > 64 || len(p.MCP) > 64 || len(p.Instructions) > 32 {
			return invalid("too many profile bindings")
		}
		if !identifier.MatchString(k) || !slices.Contains([]string{"", "claude", "codebuddy", "codex", "agy", "qodercli"}, p.Provider) || len(p.Model) > 200 || strings.ContainsAny(p.Model, "\x00\r\n") || strings.HasPrefix(p.Model, "-") || !EffortToken(p.Effort) || p.Provider == "" && p.Effort != "" {
			return invalid("invalid profile provider, model or effort")
		}
		if err := validateVariables(p.Env, false); err != nil {
			return err
		}
		if !validBinding(p.Skills, func(n string) bool { _, ok := c.Skills[n]; return ok || n == "baton" }) ||
			!validBinding(p.MCP, func(n string) bool { _, ok := c.MCP[n]; return ok }) ||
			!validBinding(p.Instructions, ValidPath) {
			return invalid("invalid or duplicate binding, unbind before removal")
		}
	}
	return nil
}

func loadRuntime(q reader) (RuntimeConfig, error) {
	c, err := get[RuntimeConfig](q, "runtime", "config")
	if errors.Is(err, ErrMissing) {
		return RuntimeConfig{Env: map[string]string{}, Skills: map[string]SkillPackage{}, MCP: map[string]MCPServer{}, Profiles: map[string]Profile{}}, nil
	}
	return c, err
}

func decodeRuntimeValue(raw json.RawMessage, dest any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if !utf8.Valid(raw) || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || d.Decode(dest) != nil {
		return invalid("invalid runtime value")
	}
	if _, err := d.Token(); err != io.EOF {
		return invalid("invalid runtime value")
	}
	return nil
}

func (c *RuntimeConfig) edit(a RuntimeChange) error {
	unnamed := a.Op == "profile.clear" || a.Op == "env.replace"
	if !unnamed && a.Name == "" {
		return invalid("name required")
	}
	bind := strings.HasSuffix(a.Op, ".bind") || strings.HasSuffix(a.Op, ".unbind")
	writes := slices.Contains([]string{"env.set", "env.replace", "skill.install", "mcp.add", "profile.put", "profile.tune"}, a.Op)
	if bind != (a.Profile != "") || writes != (a.Value != nil) || unnamed && a.Name != "" {
		return invalid("unexpected runtime fields")
	}
	switch a.Op {
	case "env.replace":
		env, err := DecodeEnvironment(a.Value)
		if err != nil {
			return err
		}
		c.Env = env
	case "env.set":
		var v string
		if err := decodeRuntimeValue(a.Value, &v); err != nil {
			return err
		}
		c.Env[a.Name] = v
	case "env.unset":
		delete(c.Env, a.Name)
	case "skill.install":
		var v SkillPackage
		if err := decodeRuntimeValue(a.Value, &v); err != nil {
			return err
		}
		c.Skills[a.Name] = v
	case "skill.remove":
		if a.Name == "baton" {
			return invalid("built-in skill")
		}
		delete(c.Skills, a.Name)
	case "mcp.add":
		var v MCPServer
		if err := decodeRuntimeValue(a.Value, &v); err != nil {
			return err
		}
		if v.Type == "" {
			v.Type = "stdio"
			if v.URL != "" {
				v.Type = "http"
			}
		}
		c.MCP[a.Name] = v
	case "mcp.remove":
		delete(c.MCP, a.Name)
	case "profile.tune":
		// A redacted profile from GET cannot be written back. Update only the
		// three execution fields, in the same transaction as activation.
		var x Execution
		if err := decodeRuntimeValue(a.Value, &x); err != nil {
			return err
		}
		if a.Revision == nil || x.Profile != "" || x.Provider == "" || !ValidModelID(x.Model) {
			return invalid("profile.tune requires revision, provider and a valid model")
		}
		p := c.Profiles[a.Name]
		p.Provider, p.Model, p.Effort = x.Provider, x.Model, x.Effort
		c.Profiles[a.Name] = p
		c.Active = a.Name
	case "profile.put":
		var v struct {
			Profile
			Reasoning string `json:"reasoning,omitempty"`
		}
		if err := decodeRuntimeValue(a.Value, &v); err != nil {
			return err
		}
		if v.Reasoning != "" {
			if v.Effort != "" && v.Reasoning != v.Effort {
				return invalid("conflicting reasoning and effort")
			}
			v.Effort = v.Reasoning
		}
		c.Profiles[a.Name] = v.Profile
	case "profile.use":
		if _, ok := c.Profiles[a.Name]; !ok {
			return ErrMissing
		}
		c.Active = a.Name
	case "profile.clear":
		c.Active = ""
	case "profile.remove":
		delete(c.Profiles, a.Name)
	case "mcp.bind", "mcp.unbind", "skill.bind", "skill.unbind":
		p, ok := c.Profiles[a.Profile]
		if !ok {
			return ErrMissing
		}
		dest := &p.MCP
		if strings.HasPrefix(a.Op, "skill.") {
			if a.Name == "baton" {
				return invalid("baton is always bound")
			}
			dest = &p.Skills
		}
		if strings.HasSuffix(a.Op, ".bind") {
			if !slices.Contains(*dest, a.Name) {
				*dest = append(*dest, a.Name)
			}
		} else {
			*dest = slices.DeleteFunc(*dest, func(k string) bool { return k == a.Name })
		}
		c.Profiles[a.Profile] = p
	default:
		return invalid("unknown runtime action")
	}
	return c.validate()
}

func (s *Store) ChangeRuntime(a RuntimeChange) (int64, error) {
	if a.Op == "env.replace" && (a.Revision == nil || *a.Revision < 1) {
		return 0, invalid("env.replace requires a positive revision")
	}
	var rev int64
	var projectID string
	var count int
	err := s.transaction(func(tx *sql.Tx) error {
		ctrl, err := control(tx)
		if err != nil {
			return err
		}
		if ctrl.Status == "frozen" {
			return ErrPaused
		}
		if ctrl.Owner != "" || a.Revision != nil && *a.Revision != ctrl.Revision {
			return ErrConflict
		}
		cfg, err := loadRuntime(tx)
		if err != nil {
			return err
		}
		before := fingerprint(cfg)
		if err = cfg.edit(a); err != nil {
			return err
		}
		projectID, count = ctrl.ID, len(cfg.Env)
		rev = ctrl.Revision
		if fingerprint(cfg) == before {
			return nil
		}
		if err = put(tx, "runtime", "config", cfg); err != nil {
			return err
		}
		ctrl.Revision++
		rev = ctrl.Revision
		// edit accepts only a fixed set of operations. Never include names or values.
		if err = logbook.Append(tx, logbook.Entry{Kind: "runtime", Action: a.Op, Level: "info", Revision: rev}); err != nil {
			return err
		}
		return save(tx, ctrl)
	})
	if err != nil {
		return rev, err
	}
	if a.Op == "env.replace" {
		slog.Info("env.replace", "project_id", projectID, "revision", rev, "count", count)
	}
	s.renderMu.Lock()
	err = s.renderProject()
	if err == nil {
		err = s.renderRuntime()
	}
	s.renderMu.Unlock()
	if err != nil {
		// As in Submit, a stale file view must not invite a retry of a
		// committed edit. The next render rebuilds it from SQLite.
		_ = s.RecordLog(logbook.Entry{Kind: "runtime", Action: "refresh", Level: "error", Reason: "render_failed", Revision: rev})
		slog.Error(a.Op+" metadata refresh failed", "project_id", projectID, "revision", rev)
	}
	return rev, nil
}
