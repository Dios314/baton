// Package agent delegates each session to an installed CLI. It does not run
// a model/tool loop or manage vendor credentials.
package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"alwayson/internal/core"
)

var providers = []string{"codex", "claude", "qodercli", "codebuddy", "agy"}

// Host is immutable after construction. Only trusted process configuration
// determines which binaries to execute, never a project archive or HTTP input.
type Host struct {
	api             string
	client          string
	bash            string
	primary         string
	timeout         time.Duration
	programs        map[string]program
	codexEffort     string
	codebuddyEffort string
}
type program struct{ path, model string }

func NewHost(primary string, timeout time.Duration) (*Host, error) {
	if timeout < time.Second || timeout > 24*time.Hour {
		return nil, errors.New("session timeout must be between 1s and 24h")
	}
	h := &Host{primary: primary, timeout: timeout, programs: map[string]program{}}
	if bash, err := exec.LookPath("bash"); err == nil && filepath.IsAbs(bash) {
		h.bash = bash
	}
	h.codexEffort = os.Getenv("ALWAYSON_CODEX_EFFORT")
	if !core.ValidEffort("codex", h.codexEffort) {
		return nil, errors.New("invalid ALWAYSON_CODEX_EFFORT")
	}
	h.codebuddyEffort = os.Getenv("ALWAYSON_CODEBUDDY_EFFORT")
	if !core.ValidEffort("codebuddy", h.codebuddyEffort) {
		return nil, errors.New("invalid ALWAYSON_CODEBUDDY_EFFORT")
	}
	for _, name := range providers {
		prefix := "ALWAYSON_" + strings.ToUpper(name)
		path := os.Getenv(prefix + "_BIN")
		if path == "" {
			path = name
		}
		resolved, err := exec.LookPath(path)
		if err != nil || !filepath.IsAbs(resolved) {
			resolved = ""
		}
		h.programs[name] = program{resolved, os.Getenv(prefix + "_MODEL")}
	}
	if h.codebuddyEffort == "" && h.programs["codebuddy"].model == "deepseek-v4.1-flash" {
		h.codebuddyEffort = "max"
	}
	if _, ok := h.programs[primary]; !ok {
		return nil, fmt.Errorf("unknown CLI %q; choose %s", primary, strings.Join(providers, ", "))
	}
	return h, nil
}

func (h *Host) Name() string           { return h.primary }
func (h *Host) Timeout() time.Duration { return h.timeout }
func (h *Host) Agents() []core.AgentInfo {
	var out []core.AgentInfo
	for _, name := range providers {
		p := h.programs[name]
		info := core.AgentInfo{Name: name, Available: p.path != "", Model: p.model}
		switch name {
		case "codex":
			info.Effort = h.codexEffort
		case "codebuddy":
			info.Effort = h.codebuddyEffort
		}
		out = append(out, info)
	}
	return out
}

func arguments(name, model, prompt string, timeout time.Duration) ([]string, io.Reader) {
	var args []string
	var input io.Reader = strings.NewReader(prompt + "\n")
	switch name {
	case "codex":
		args = []string{"exec", "--ephemeral", "--skip-git-repo-check", "--json", "--dangerously-bypass-approvals-and-sandbox"}
	case "claude", "qodercli", "codebuddy":
		args = []string{"-p", "--output-format", "json", "--no-session-persistence"}
		if name == "claude" {
			args = append(args, "--permission-mode", "bypassPermissions", "--disallowedTools", "AskUserQuestion")
		} else {
			args = append(args, "--dangerously-skip-permissions")
		}
		if name == "codebuddy" {
			args = append(args, "--disallowedTools", "AskUserQuestion", "EnterPlanMode", "ExitPlanMode")
		}
	case "agy":
		// agy requires an argument to -p. Only the fixed boot instruction is
		// visible in ps. The actual event and files live in the private directory.
		args = []string{"--no-server", "--output-format", "json", "--dangerously-skip-permissions", "--print-timeout", timeout.String(), "-p", prompt}
		input = nil
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if name == "codex" {
		args = append(args, "-")
	}
	return args, input
}

// appendCLIArgs preserves provider arguments. Codex additionally receives
// repeated native -i image flags, with the stdin prompt marker "-" last.
func appendCLIArgs(name string, args, flags, images []string) []string {
	if name != "codex" {
		return append(args, flags...)
	}
	base := append([]string{}, args...)
	if len(base) > 0 && base[len(base)-1] == "-" {
		base = base[:len(base)-1]
	}
	base = append(base, flags...)
	for _, rel := range images {
		if trustedImagePath(rel) {
			base = append(base, "-i", rel)
		}
	}
	return append(base, "-")
}

func childEnv(dir string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "BATON_") || strings.HasPrefix(k, "AO_") || strings.HasPrefix(k, "ALWAYSON_") ||
			strings.HasPrefix(k, "MULTICA_") || strings.HasPrefix(k, "CODEX_") && (k != "CODEX_HOME" || os.Getenv("MULTICA_WORKSPACE_ID") != "") {
			continue
		}
		switch k {
		case "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "PWD", "OLDPWD", "GH_TOKEN", "GITHUB_TOKEN", "GH_CONFIG_DIR", "TERM", "NO_COLOR":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "PWD="+dir, "TERM=dumb", "NO_COLOR=1")
}

// Drain even when over capacity so a verbose child cannot block on its pipe.
type boundedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	n := min(len(p), b.max-b.buf.Len())
	b.truncated = b.truncated || n < len(p)
	b.buf.Write(p[:n])
	return len(p), nil
}

func (h *Host) Run(ctx context.Context, in core.Turn, t *core.Tools) (core.Output, error) {
	if in.Script != nil && in.Script.Phase == core.ExecuteScript {
		return h.executeBash(ctx, in, t)
	}
	name := in.Agent
	if name == "" {
		name = h.primary
		in.Agent = name
	}
	p, ok := h.programs[name]
	if !ok || p.path == "" {
		return core.Output{}, fmt.Errorf("%w: %s CLI unavailable on this host", core.ErrUnavailable, name)
	}
	dir, err := os.MkdirTemp("", "baton-session-")
	if err != nil {
		return core.Output{}, err
	}
	defer os.RemoveAll(dir)
	prepared, err := prepareWithImages(dir, in, t)
	if err != nil {
		return core.Output{}, err
	}
	prompt := bootstrap
	if h.api != "" && h.client != "" {
		prompt = toolPrompt
	}
	if in.Script != nil {
		prompt += scriptPrompt
	}
	if in.Management != nil && h.api != "" && h.client != "" {
		prompt += chatAgentPrompt
	}
	prompt += imagePrompt(name, prepared.event, prepared.skipped)
	snapshot := in
	launch, err := h.assemble(dir, &snapshot, prompt)
	if err != nil {
		return core.Output{}, err
	}
	args, input := arguments(name, launch.model, prompt, h.timeout)
	if launch.effort != "" {
		flag := "--effort"
		if name == "qodercli" {
			flag = "--reasoning-effort"
		}
		launch.flags = append(launch.flags, flag, launch.effort)
	}
	args = appendCLIArgs(name, args, launch.flags, prepared.event)
	cmd := exec.CommandContext(ctx, p.path, args...)
	cmd.Dir = dir
	cmd.Env = launch.env
	cmd.Stdin = input
	stdout, stderr := &boundedBuffer{max: 16 << 20}, &boundedBuffer{max: 64 << 10}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	supervise(cmd)
	if err = t.BeginExternal(); err != nil {
		return core.Output{}, err
	}
	closeSession := t.BindSession(ctx, in, func(tmp *core.Tools) error {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer root.Close()
		return stageMaterials(root, snapshot, tmp)
	})
	execErr := cmd.Run()
	submitted := closeSession()
	res, parseErr := parseResponse(name, stdout.buf.Bytes())
	// Keep the CLI's receipt even if the command failed, the result was
	// malformed, or a later transaction rejects the proposed changes.
	meta := core.Output{Tokens: res.tokens, UsageReported: res.reported, Session: res.session, Model: res.model}
	if submitted {
		return meta, nil
	}
	if execErr != nil {
		if ctx.Err() != nil {
			return meta, fmt.Errorf("%s: %w", name, ctx.Err())
		}
		return meta, fmt.Errorf("%s: %s (%v)", name, diagnostic(stderr.buf.String()+"\n"+stdout.buf.String()), execErr)
	}
	if stdout.truncated {
		return meta, fmt.Errorf("%s: CLI output exceeds 16 MiB", name)
	}
	if parseErr != nil {
		return meta, fmt.Errorf("%s: %w", name, parseErr)
	}
	out, err := collect(ctx, dir, snapshot, t, res.text)
	if err != nil {
		return meta, fmt.Errorf("%s: %w", name, err)
	}
	if in.Script != nil && out.Outcome != "ask" {
		if err = h.verifyCandidate(ctx, in.Script, t); err != nil {
			return meta, fmt.Errorf("%w: %v", core.ErrInvalidResult, err)
		}
		out = core.Output{Outcome: "silent"}
	}
	out.Tokens, out.Session, out.Model, out.UsageReported = meta.Tokens, meta.Session, meta.Model, meta.UsageReported
	return out, nil
}

// Never put raw subprocess output, reasoning, prompt text or credentials into a run error.
func diagnostic(s string) string {
	s = strings.ToLower(s)
	for _, group := range []struct {
		hint  string
		words []string
	}{
		{"authentication required", []string{"not logged in", "unauthorized", "authentication failed", "not authenticated", "login required", "please log in", "401 unauthorized", "invalid api key"}},
		{"quota or rate limit", []string{"rate limit", "quota exceeded", "usage limit", "insufficient credits", "too many requests"}},
		{"unsupported CLI options", []string{"unknown option", "unexpected argument", "unknown flag", "flag provided but not defined"}},
		{"provider connection failed", []string{"connection refused", "network error", "connection reset", "failed to connect"}},
	} {
		for _, word := range group.words {
			if strings.Contains(s, word) {
				return group.hint
			}
		}
	}
	return "CLI execution failed"
}

func supervise(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
