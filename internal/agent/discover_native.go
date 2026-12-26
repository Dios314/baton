package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"alwayson/internal/core"
)

// claudeListModelsInput is the single stream-json control request sent to
// Claude Code to enumerate its model catalog.
const claudeListModelsInput = "{\"type\":\"control_request\",\"request_id\":\"probe\",\"request\":{\"subtype\":\"list_models\"}}\n"

// probeClaude discovers the Claude Code model catalog. Only the stable,
// allowlisted capability fields are populated.
func probeClaude(ctx context.Context, path string) core.Capability {
	capability := core.Capability{
		Source: "list_models",
	}
	out, err := probeCommand(ctx, path, claudeListModelsInput,
		"-p",
		"--verbose",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--strict-mcp-config",
		"--no-session-persistence",
	)
	if err != nil {
		return capability
	}
	capability.Models = parseClaudeModels(out)
	return capability
}

type claudeControlModel struct {
	Value                 string   `json:"value"`
	ResolvedModel         string   `json:"resolvedModel"`
	DisplayName           string   `json:"displayName"`
	Disabled              bool     `json:"disabled"`
	SupportsEffort        bool     `json:"supportsEffort"`
	SupportedEffortLevels []string `json:"supportedEffortLevels"`
}

type claudeControlResponse struct {
	Type     string `json:"type"`
	Response struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
		Response  struct {
			Models []claudeControlModel `json:"models"`
		} `json:"response"`
	} `json:"response"`
}

// parseClaudeModels extracts models from newline-delimited stream-json output,
// accepting only the successful response to the probe list_models request.
func parseClaudeModels(data []byte) []core.ModelOption {
	var models []core.ModelOption
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var msg claudeControlResponse
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		if msg.Type != "control_response" || msg.Response.Subtype != "success" || msg.Response.RequestID != "probe" {
			continue
		}
		for _, entry := range msg.Response.Response.Models {
			if entry.Disabled {
				continue
			}
			id := strings.TrimSpace(entry.ResolvedModel)
			if id == "" {
				id = strings.TrimSpace(entry.Value)
			}
			if id == "" {
				continue
			}
			efforts := []string{}
			if entry.SupportsEffort {
				for _, level := range entry.SupportedEffortLevels {
					if level = strings.TrimSpace(level); level != "" {
						efforts = append(efforts, level)
					}
				}
			}
			models = append(models, core.ModelOption{
				ID:    id,
				Label: strings.TrimSpace(entry.DisplayName), Default: entry.Value == "default",
				Efforts: efforts,
			})
		}
	}
	return models
}

// probeAgy discovers the agy model catalog, effort levels and quota windows.
// The three probes run concurrently and fail independently.
func probeAgy(ctx context.Context, path, kind string) core.Capability {
	if kind == "quota" {
		data, err := probeCommand(ctx, path, "", "usage", "--json")
		if err != nil {
			return core.Capability{}
		}
		return core.Capability{Source: "usage", Quotas: parseAgyUsage(data)}
	}
	c := core.Capability{Source: "models"}
	var wg sync.WaitGroup
	wg.Go(func() {
		if data, err := probeCommand(ctx, path, "", "models"); err == nil {
			c.Models = parseAgyModels(data)
		}
	})
	wg.Go(func() {
		if data, err := probeCommand(ctx, path, "", "--help"); err == nil {
			c.Efforts = parseAgyEfforts(string(data))
		}
	})
	wg.Wait()
	return c
}

var (
	ansiEscapePattern = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	agyModelIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/@-]*$`)
)

var agyModelNoiseWords = map[string]bool{
	"available": true, "debug": true, "done": true, "error": true, "failed": true,
	"fetching": true, "help": true, "id": true, "info": true, "label": true,
	"loading": true, "model": true, "models": true, "name": true, "note": true,
	"ok": true, "ready": true, "refreshing": true, "success": true, "usage": true,
	"version": true, "warn": true, "warning": true,
}

func validAgyModelID(id string) bool {
	if id == "" || !agyModelIDPattern.MatchString(id) {
		return false
	}
	if strings.HasSuffix(id, ".") || strings.HasSuffix(id, "/") {
		return false
	}
	return !agyModelNoiseWords[strings.ToLower(id)]
}

// parseAgyModels parses `agy models` output: one model per line as
// "id<TAB>label" in current versions or just "id" in older versions. Log noise
// and headers are ignored.
func parseAgyModels(data []byte) []core.ModelOption {
	var models []core.ModelOption
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(ansiEscapePattern.ReplaceAllString(raw, ""))
		if line == "" {
			continue
		}
		id, label := line, ""
		if before, after, ok := strings.Cut(line, "\t"); ok {
			id = strings.TrimSpace(before)
			label = strings.TrimSpace(after)
		}
		if !validAgyModelID(id) {
			continue
		}
		models = append(models, core.ModelOption{ID: id, Label: label})
	}
	return models
}

// parseAgyEfforts extracts the effort levels documented for --effort in
// `agy --help`, for example "(none|low|medium|high|xhigh|max)".
func parseAgyEfforts(help string) []string {
	const flag = "--effort"
	idx := strings.Index(help, flag)
	if idx < 0 {
		return nil
	}
	var section strings.Builder
	for i, line := range strings.Split(help[idx:], "\n") {
		if i > 0 && strings.HasPrefix(strings.TrimSpace(line), "-") {
			break
		}
		if i > 8 {
			break
		}
		section.WriteString(line)
		section.WriteByte('\n')
	}
	text := section.String()
	for i := 0; i < len(text); i++ {
		if text[i] != '(' {
			continue
		}
		end := strings.IndexByte(text[i+1:], ')')
		if end < 0 {
			break
		}
		inner := text[i+1 : i+1+end]
		if !strings.Contains(inner, "|") {
			continue
		}
		var levels []string
		seen := map[string]bool{}
		for _, part := range strings.Split(inner, "|") {
			part = strings.Trim(strings.TrimSpace(part), "`\"'")
			if part != "" && core.EffortToken(part) && !seen[part] {
				seen[part] = true
				levels = append(levels, part)
			}
		}
		if len(levels) > 0 {
			return levels
		}
	}
	return nil
}

type agyUsageResponse struct {
	Status  string `json:"status"`
	Command struct {
		Data struct {
			Groups []agyUsageGroup `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

type agyUsageGroup struct {
	Description string `json:"description"`
	Buckets     []struct {
		Window            string   `json:"window"`
		RemainingFraction *float64 `json:"remaining_fraction"`
		ResetTime         string   `json:"reset_time"`
	} `json:"buckets"`
}

const agyGroupPrefix = "Models within this group:"

// agyGroupName keeps the model-group description only when it carries the
// known prefix; unknown or missing descriptions fall back to the group index.
func agyGroupName(description string, index int) string {
	description = strings.TrimSpace(description)
	if len(description) >= len(agyGroupPrefix) && strings.EqualFold(description[:len(agyGroupPrefix)], agyGroupPrefix) {
		if name := cleanLabel(strings.TrimRight(description[len(agyGroupPrefix):], " ,")); name != "" {
			return name
		}
	}
	return fmt.Sprintf("group %d", index+1)
}

// parseAgyUsage extracts allowlisted quota windows from `agy usage --json`.
// Raw account data is never returned; only the known group descriptions are kept.
func parseAgyUsage(data []byte) []core.QuotaWindow {
	var resp agyUsageResponse
	if err := json.Unmarshal(data, &resp); err != nil || resp.Status != "SUCCESS" {
		return nil
	}
	var quotas []core.QuotaWindow
	for i, group := range resp.Command.Data.Groups {
		name := agyGroupName(group.Description, i)
		for _, bucket := range group.Buckets {
			window := strings.TrimSpace(bucket.Window)
			if (window != "5h" && window != "weekly") || bucket.RemainingFraction == nil {
				continue
			}
			percent := max(0, min(100, *bucket.RemainingFraction*100))
			var resetsAt *time.Time
			if reset := strings.TrimSpace(bucket.ResetTime); reset != "" {
				if parsed, err := time.Parse(time.RFC3339Nano, reset); err == nil {
					resetsAt = &parsed
				}
			}
			quotas = append(quotas, core.QuotaWindow{
				Group:     name,
				Window:    window,
				Remaining: percent,
				ResetsAt:  resetsAt,
			})
		}
	}
	return quotas
}
