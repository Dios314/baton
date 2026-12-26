package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"alwayson/internal/core"
)

const (
	codexSourceAppServer = "app-server"
	codexSourceDebug     = "debug"
	codexQuotaGroup      = "codex"

	// codexMaxModelPages bounds model/list pagination so a misbehaving
	// server cannot keep the probe running indefinitely.
	codexMaxModelPages = 10
)

type codexClientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

type codexInitializeParams struct {
	ClientInfo codexClientInfo `json:"clientInfo"`
}

type codexModelListParams struct {
	Cursor string `json:"cursor,omitempty"`
}

type codexRPCEffort struct {
	ReasoningEffort string `json:"reasoningEffort"`
}

type codexRPCModel struct {
	ID                        string           `json:"id"`
	Model                     string           `json:"model"`
	DisplayName               string           `json:"displayName"`
	IsDefault                 bool             `json:"isDefault"`
	Hidden                    bool             `json:"hidden"`
	SupportedReasoningEfforts []codexRPCEffort `json:"supportedReasoningEfforts"`
}

type codexModelList struct {
	Data       []codexRPCModel `json:"data"`
	NextCursor string          `json:"nextCursor"`
}

type codexDebugEffort struct {
	Effort string `json:"effort"`
}

type codexDebugModel struct {
	Slug                     string             `json:"slug"`
	DisplayName              string             `json:"display_name"`
	Visibility               string             `json:"visibility"`
	SupportedReasoningLevels []codexDebugEffort `json:"supported_reasoning_levels"`
}

type codexDebugModels struct {
	Models []codexDebugModel `json:"models"`
}

type codexRateLimitWindow struct {
	UsedPercent        *float64 `json:"usedPercent"`
	WindowDurationMins *float64 `json:"windowDurationMins"`
	ResetsAt           *float64 `json:"resetsAt"`
}

type codexRateLimitSnapshot struct {
	LimitID   string                `json:"limitId"`
	Primary   *codexRateLimitWindow `json:"primary"`
	Secondary *codexRateLimitWindow `json:"secondary"`
}

type codexRateLimitsResponse struct {
	RateLimits          *codexRateLimitSnapshot            `json:"rateLimits"`
	RateLimitsByLimitID map[string]*codexRateLimitSnapshot `json:"rateLimitsByLimitId"`
}

// probeCodex discovers the Codex model catalog and main-pool quotas. Only
// allowlisted fields are returned; raw output, diagnostics and account data
// never leave this function. Models and quotas are collected independently so
// one failing call does not discard the other result.
func probeCodex(ctx context.Context, path, kind string) core.Capability {
	var cap core.Capability
	_ = probeRPC(ctx, path, []string{"app-server"}, func(rpc *probeRPCClient, _ string) error {
		init := codexInitializeParams{ClientInfo: codexClientInfo{Name: "baton", Title: "Baton", Version: "1.0"}}
		if _, err := rpc.call("initialize", init); err != nil {
			return err
		}
		if err := rpc.notify("initialized", map[string]any{}); err != nil {
			return err
		}
		if kind == "models" {
			models, err := codexRPCModelOptions(rpc)
			if err == nil && len(models) > 0 {
				cap.Models = models
				cap.Source = codexSourceAppServer
			}
			return err
		}
		raw, err := rpc.call("account/rateLimits/read", struct{}{})
		if err != nil {
			return err
		}
		cap.Quotas, err = parseCodexRateLimits(raw)
		if err != nil {
			return err
		}
		cap.Source = codexSourceAppServer
		return nil
	})
	if kind == "models" && len(cap.Models) == 0 {
		if raw, err := probeCommand(ctx, path, "", "debug", "models"); err == nil {
			if models, err := parseCodexDebugModels(raw); err == nil && len(models) > 0 {
				cap.Models = models
				cap.Source = codexSourceDebug
			}
		}
	}
	return cap
}

// codexRPCModelOptions walks model/list pages until completion or the page
// bound. A later-page failure keeps the models already collected.
func codexRPCModelOptions(rpc *probeRPCClient) ([]core.ModelOption, error) {
	var models []core.ModelOption
	cursor := ""
	seen := map[string]bool{}
	for page := 0; page < codexMaxModelPages; page++ {
		raw, err := rpc.call("model/list", codexModelListParams{Cursor: cursor})
		if err != nil {
			if page == 0 {
				return nil, err
			}
			break
		}
		batch, next, err := parseCodexModelList(raw)
		if err != nil {
			if page == 0 {
				return nil, err
			}
			break
		}
		models = append(models, batch...)
		if next == "" || next == cursor || seen[next] {
			break
		}
		seen[next] = true
		cursor = next
	}
	return models, nil
}

func parseCodexModelList(raw json.RawMessage) ([]core.ModelOption, string, error) {
	var page codexModelList
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, "", fmt.Errorf("codex model/list: %w", err)
	}
	models := make([]core.ModelOption, 0, len(page.Data))
	for _, m := range page.Data {
		if m.Hidden {
			continue
		}
		id := m.ID
		if id == "" {
			id = m.Model
		}
		if id == "" {
			continue
		}
		efforts := make([]string, 0, len(m.SupportedReasoningEfforts))
		for _, e := range m.SupportedReasoningEfforts {
			if e.ReasoningEffort != "" {
				efforts = append(efforts, e.ReasoningEffort)
			}
		}
		models = append(models, core.ModelOption{
			ID:      id,
			Label:   m.DisplayName,
			Default: m.IsDefault,
			Efforts: efforts,
		})
	}
	return models, page.NextCursor, nil
}

func parseCodexDebugModels(raw []byte) ([]core.ModelOption, error) {
	var doc codexDebugModels
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("codex debug models: %w", err)
	}
	models := make([]core.ModelOption, 0, len(doc.Models))
	for _, m := range doc.Models {
		if m.Visibility != "list" || m.Slug == "" {
			continue
		}
		efforts := make([]string, 0, len(m.SupportedReasoningLevels))
		for _, level := range m.SupportedReasoningLevels {
			if level.Effort != "" {
				efforts = append(efforts, level.Effort)
			}
		}
		models = append(models, core.ModelOption{
			ID:      m.Slug,
			Label:   m.DisplayName,
			Efforts: efforts,
		})
	}
	return models, nil
}

func parseCodexRateLimits(raw json.RawMessage) ([]core.QuotaWindow, error) {
	var resp codexRateLimitsResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("codex rate limits: %w", err)
	}
	if snap := resp.RateLimitsByLimitID["codex"]; snap != nil {
		if quotas := snap.quotaWindows(); len(quotas) > 0 {
			return quotas, nil
		}
	}
	if snap := resp.RateLimits; snap != nil && (snap.LimitID == "" || snap.LimitID == "codex") {
		if quotas := snap.quotaWindows(); len(quotas) > 0 {
			return quotas, nil
		}
	}
	return nil, nil
}

func (s *codexRateLimitSnapshot) quotaWindows() []core.QuotaWindow {
	var quotas []core.QuotaWindow
	add := func(w *codexRateLimitWindow) {
		if w == nil || w.UsedPercent == nil || w.WindowDurationMins == nil {
			return
		}
		window := codexQuotaWindowName(*w.WindowDurationMins)
		if window == "" {
			return
		}
		q := core.QuotaWindow{
			Group:     codexQuotaGroup,
			Window:    window,
			Remaining: codexRemainingPercent(*w.UsedPercent),
		}
		if w.ResetsAt != nil && *w.ResetsAt > 0 && *w.ResetsAt < 253402300800 {
			t := time.Unix(int64(*w.ResetsAt), 0).UTC()
			q.ResetsAt = &t
		}
		quotas = append(quotas, q)
	}
	add(s.Primary)
	add(s.Secondary)
	return quotas
}

func codexQuotaWindowName(durationMins float64) string {
	switch durationMins {
	case 300:
		return "5h"
	case 10080:
		return "weekly"
	default:
		return ""
	}
}

func codexRemainingPercent(usedPercent float64) float64 {
	remaining := 100 - usedPercent
	if remaining < 0 {
		return 0
	}
	if remaining > 100 {
		return 100
	}
	return remaining
}
