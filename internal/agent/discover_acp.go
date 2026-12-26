package agent

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"

	"alwayson/internal/core"
)

// probeACP discovers models and reasoning efforts for CLIs that expose ACP.
func probeACP(ctx context.Context, path, name string) core.Capability {
	switch name {
	case "codebuddy":
		return probeCodeBuddyACP(ctx, path)
	case "qodercli":
		return probeQoderACP(ctx, path)
	}
	return core.Capability{}
}

type acpEffortOption struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

type acpMeta struct {
	SupportsReasoning *bool              `json:"supportsReasoning"`
	EffortOptions     *[]acpEffortOption `json:"effortOptions"`
}

type acpModel struct {
	ModelID string   `json:"modelId"`
	Name    string   `json:"name"`
	Meta    *acpMeta `json:"_meta"`
}

type acpConfigValue struct {
	Value string   `json:"value"`
	Name  string   `json:"name"`
	Meta  *acpMeta `json:"_meta"`
}

type acpConfigOption struct {
	ID       string           `json:"id"`
	Category string           `json:"category"`
	Options  []acpConfigValue `json:"options"`
}

type acpResult struct {
	Models struct {
		CurrentModelID  string     `json:"currentModelId"`
		AvailableModels []acpModel `json:"availableModels"`
	} `json:"models"`
	ConfigOptions []acpConfigOption `json:"configOptions"`
}

func parseACPResult(raw []byte) (acpResult, error) {
	var res acpResult
	if len(strings.TrimSpace(string(raw))) == 0 {
		return res, errors.New("empty ACP result")
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return res, err
	}
	return res, nil
}

// mergeACPResults prefers values from a (session/new) and fills gaps from b (initialize).
func mergeACPResults(a, b acpResult) acpResult {
	out := a
	if out.Models.CurrentModelID == "" {
		out.Models.CurrentModelID = b.Models.CurrentModelID
	}
	if len(out.Models.AvailableModels) == 0 {
		out.Models.AvailableModels = b.Models.AvailableModels
	}
	if len(out.ConfigOptions) == 0 {
		out.ConfigOptions = b.ConfigOptions
	}
	return out
}

func isThoughtLevelOption(opt acpConfigOption) bool {
	if opt.Category == "thought_level" {
		return true
	}
	if opt.Category != "" {
		return false
	}
	return opt.ID == "reasoning_effort" || opt.ID == "thought_level"
}

func acpThoughtLevels(res acpResult) []string {
	var out []string
	for _, opt := range res.ConfigOptions {
		if !isThoughtLevelOption(opt) {
			continue
		}
		for _, v := range opt.Options {
			value := strings.TrimSpace(v.Value)
			if value == "" || nonCLIEffort(value) {
				continue
			}
			out = appendUnique(out, value)
		}
	}
	return out
}

func nonCLIEffort(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "enabled", "disabled":
		return true
	}
	return false
}

func effortSet(levels []string) map[string]bool {
	if len(levels) == 0 {
		return nil
	}
	set := make(map[string]bool, len(levels))
	for _, l := range levels {
		set[l] = true
	}
	return set
}

func modelEffortsFromMeta(meta *acpMeta, cliSet map[string]bool) []string {
	if meta == nil {
		return nil
	}
	if meta.SupportsReasoning != nil && !*meta.SupportsReasoning {
		return []string{}
	}
	if meta.EffortOptions == nil {
		return nil
	}
	if len(*meta.EffortOptions) == 0 {
		return []string{}
	}
	out := []string{}
	for _, e := range *meta.EffortOptions {
		value := strings.TrimSpace(e.Value)
		if value == "" || nonCLIEffort(value) {
			continue
		}
		if cliSet != nil && !cliSet[value] {
			continue
		}
		out = appendUnique(out, value)
	}
	return out
}

func acpModelOptions(res acpResult, cliLevels []string) []core.ModelOption {
	cliSet := effortSet(cliLevels)
	configMetas := map[string]*acpMeta{}
	var configModels []acpConfigValue
	for _, opt := range res.ConfigOptions {
		if opt.Category != "model" && opt.ID != "model" {
			continue
		}
		for _, v := range opt.Options {
			id := strings.TrimSpace(v.Value)
			if id == "" {
				continue
			}
			configModels = append(configModels, v)
			if v.Meta != nil {
				if _, ok := configMetas[id]; !ok || configMetas[id] == nil {
					configMetas[id] = v.Meta
				}
			}
		}
	}

	var out []core.ModelOption
	seen := map[string]bool{}
	for _, m := range res.Models.AvailableModels {
		id := strings.TrimSpace(m.ModelID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		meta := m.Meta
		if meta == nil {
			meta = configMetas[id]
		}
		label := strings.TrimSpace(m.Name)
		if label == "" {
			for _, cv := range configModels {
				if strings.TrimSpace(cv.Value) == id {
					label = strings.TrimSpace(cv.Name)
					break
				}
			}
		}
		out = append(out, core.ModelOption{
			ID:      id,
			Label:   label,
			Default: res.Models.CurrentModelID != "" && id == res.Models.CurrentModelID,
			Efforts: modelEffortsFromMeta(meta, cliSet),
		})
	}
	if len(out) > 0 {
		return out
	}
	for _, v := range configModels {
		id := strings.TrimSpace(v.Value)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		label := strings.TrimSpace(v.Name)
		if label == "" {
			label = id
		}
		out = append(out, core.ModelOption{
			ID:      id,
			Label:   label,
			Default: res.Models.CurrentModelID != "" && id == res.Models.CurrentModelID,
			Efforts: modelEffortsFromMeta(v.Meta, cliSet),
		})
	}
	return out
}

var (
	helpEffortRe = regexp.MustCompile(`(?is)--effort\b.{0,160}?Reasoning effort level\s*\(([^)]*)\)`)
	helpModelRe  = regexp.MustCompile(`(?is)--model\s+<[^>]+>.{0,400}?Currently supported:\s*\(([^)]*)\)`)
)

func splitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		v := strings.TrimSpace(part)
		if v == "" || nonCLIEffort(v) {
			continue
		}
		out = appendUnique(out, v)
	}
	return out
}

func parseHelpEfforts(help string) []string {
	m := helpEffortRe.FindStringSubmatch(help)
	if len(m) != 2 {
		return nil
	}
	return splitList(m[1])
}

func parseHelpModels(help string) []string {
	m := helpModelRe.FindStringSubmatch(help)
	if len(m) != 2 {
		return nil
	}
	var out []string
	for _, part := range strings.Split(m[1], ",") {
		v := strings.TrimSpace(part)
		if v == "" {
			continue
		}
		out = appendUnique(out, v)
	}
	return out
}

func parseListModels(out string) []string {
	var models []string
	first := true
	for _, line := range strings.Split(out, "\n") {
		v := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if v == "" {
			continue
		}
		if first {
			first = false
			if strings.EqualFold(v, "MODEL") {
				continue
			}
		}
		models = appendUnique(models, v)
	}
	return models
}

type acpInitializeParams struct {
	ProtocolVersion    int            `json:"protocolVersion"`
	ClientCapabilities map[string]any `json:"clientCapabilities"`
	ClientInfo         struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"clientInfo"`
}

type acpSessionNewParams struct {
	Cwd        string `json:"cwd"`
	McpServers []any  `json:"mcpServers"`
}

func runACPSession(ctx context.Context, path string) (acpResult, error) {
	var initRaw, sessionRaw []byte
	err := probeRPC(ctx, path, []string{"--acp"}, func(rpc *probeRPCClient, dir string) error {
		var initParams acpInitializeParams
		initParams.ProtocolVersion = 1
		initParams.ClientCapabilities = map[string]any{}
		initParams.ClientInfo.Name = "baton"
		initParams.ClientInfo.Version = "1"
		res, err := rpc.call("initialize", initParams)
		if err != nil {
			return err
		}
		initRaw = append([]byte(nil), res...)
		res, err = rpc.call("session/new", acpSessionNewParams{Cwd: dir, McpServers: []any{}})
		if err != nil {
			return err
		}
		sessionRaw = append([]byte(nil), res...)
		return nil
	})
	if err != nil {
		return acpResult{}, err
	}
	sessionRes, sessionErr := parseACPResult(sessionRaw)
	initRes, initErr := parseACPResult(initRaw)
	switch {
	case sessionErr == nil && initErr == nil:
		return mergeACPResults(sessionRes, initRes), nil
	case sessionErr == nil:
		return sessionRes, nil
	case initErr == nil:
		return initRes, nil
	default:
		return acpResult{}, sessionErr
	}
}

func probeCodeBuddyACP(ctx context.Context, path string) core.Capability {
	var res acpResult
	var err error
	var wg sync.WaitGroup
	wg.Go(func() { res, err = runACPSession(ctx, path) })
	var helpText string
	helpOK := false
	if out, err := probeCommand(ctx, path, "", "--help"); err == nil {
		helpText = string(out)
		helpOK = true
	}
	cliEfforts := parseHelpEfforts(helpText)
	helpModels := parseHelpModels(helpText)

	var cap core.Capability
	wg.Wait()
	models := acpModelOptions(res, cliEfforts)
	if err == nil && len(models) > 0 {
		cap.Models = models
		cap.Efforts = cliEfforts
		cap.Source = "acp"
		return cap
	}
	if helpOK {
		cap.Source = "help"
	}
	cap.Efforts = cliEfforts
	for _, id := range helpModels {
		cap.Models = append(cap.Models, core.ModelOption{ID: id})
	}
	return cap
}

func probeQoderACP(ctx context.Context, path string) core.Capability {
	var cap core.Capability
	handshake, cancel := context.WithTimeout(ctx, probeTimeout*3/4)
	defer cancel()
	res, err := runACPSession(handshake, path)
	models := acpModelOptions(res, nil)
	if err == nil && len(models) > 0 {
		cap.Models = models
		cap.Efforts = acpThoughtLevels(res)
		cap.Source = "acp"
		return cap
	}
	out, listErr := probeCommand(ctx, path, "", "--list-models")
	if listErr != nil {
		return cap
	}
	cap.Source = "list-models"
	for _, id := range parseListModels(string(out)) {
		cap.Models = append(cap.Models, core.ModelOption{ID: id})
	}
	return cap
}
