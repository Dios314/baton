package agent

import (
	"alwayson/internal/core"
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Resolve only the trusted host's configured name on its PATH. Don't retain a
// result across polls, upgrades, removals or launches.
func (h *Host) resolve(name string) (program, bool) {
	p, ok := h.programs[name]
	if !ok || p.path == "" {
		return p, false
	}
	path, err := exec.LookPath(p.path)
	if err != nil || !filepath.IsAbs(path) {
		p.path = ""
		return p, false
	}
	p.path = path
	return p, true
}

const probeTimeout = 20 * time.Second

// Discover never runs under a project lock. Requests run concurrently across
// providers, bounded across clients, and are never served from a stale cache.
func (h *Host) Discover(ctx context.Context, kind, provider string) ([]core.Capability, error) {
	if kind != "models" && kind != "quota" || provider != "" && !slices.Contains(providers, provider) {
		return nil, core.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	var out []core.Capability
	for _, a := range h.Agents() {
		if provider != "" && provider != a.Name {
			continue
		}
		if kind == "quota" && provider == "" && !hasQuota(a.Name) {
			continue
		}
		out = append(out, core.Capability{AgentInfo: a})
	}
	var wg sync.WaitGroup
	for i := range out {
		wg.Go(func() { out[i] = h.discoverOne(ctx, kind, out[i].AgentInfo) })
	}
	wg.Wait()
	return out, nil
}
func hasQuota(name string) bool { return name == "codex" || name == "agy" }
func (h *Host) discoverOne(ctx context.Context, kind string, a core.AgentInfo) (result core.Capability) {
	defer func() {
		result.AgentInfo = a
		result.CheckedAt = time.Now().UTC()
		if result.Status == "" {
			switch {
			case kind == "quota" && len(result.Quotas) > 0:
				result.Status = quotaStatus(result.Quotas)
			case kind == "models" && len(result.Models) > 0:
				result.Status = "ok"
			case ctx.Err() != nil:
				result.Status = "timeout"
			default:
				result.Status = "unavailable"
			}
		}
		if kind == "models" && result.Models == nil {
			result.Models = []core.ModelOption{}
		}
	}()
	if !a.Available {
		result.Status = "missing"
		return
	}
	if kind == "quota" && !hasQuota(a.Name) {
		result.Status = "unsupported"
		return
	}
	select {
	case h.probes <- struct{}{}:
		defer func() { <-h.probes }()
	case <-ctx.Done():
		return
	}
	path, ok := h.resolve(a.Name)
	if !ok {
		a.Available = false
		result.Status = "missing"
		return
	}
	switch a.Name {
	case "codex":
		result = probeCodex(ctx, path.path, kind)
	case "agy":
		result = probeAgy(ctx, path.path, kind)
	case "claude":
		result = probeClaude(ctx, path.path)
	case "codebuddy", "qodercli":
		result = probeACP(ctx, path.path, a.Name)
	}
	normalizeCatalog(&result)
	return
}

func quotaStatus(windows []core.QuotaWindow) string {
	groups := map[string]int{}
	for _, q := range windows {
		switch q.Window {
		case "5h":
			groups[q.Group] |= 1
		case "weekly":
			groups[q.Group] |= 2
		}
	}
	for _, v := range groups {
		if v != 3 {
			return "partial"
		}
	}
	return "ok"
}

func cleanLabel(s string) string {
	if len(s) > 280 || strings.ContainsAny(s, "@\x1b") || strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return ""
	}
	return strings.TrimSpace(s)
}
func levels(values []string) []string {
	if values == nil {
		return nil
	}
	out := []string{}
	for _, v := range values {
		if v != "" && core.EffortToken(v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
		if len(out) >= 32 {
			break
		}
	}
	return out
}
func normalizeCatalog(c *core.Capability) {
	c.Efforts = levels(c.Efforts)
	seen := make(map[string]bool)
	filtered := c.Models[:0]
	for _, m := range c.Models {
		if m.ID == "" || !core.ValidModelID(m.ID) || seen[m.ID] || strings.ContainsAny(m.ID, "{}\"\\") || strings.ContainsFunc(m.ID, func(r rune) bool { return !unicode.IsPrint(r) }) {
			continue
		}
		seen[m.ID] = true
		m.Label = cleanLabel(m.Label)
		m.Efforts = levels(m.Efforts)
		filtered = append(filtered, m)
		if len(filtered) >= 512 {
			break
		}
	}
	c.Models = filtered
	for i := range c.Quotas {
		c.Quotas[i].Group = cleanLabel(c.Quotas[i].Group)
	}
}
