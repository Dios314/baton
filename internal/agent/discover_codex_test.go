package agent

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"alwayson/internal/core"
)

func codexUnixPtr(sec int64) *time.Time {
	t := time.Unix(sec, 0).UTC()
	return &t
}

func assertCodexQuotas(t *testing.T, got, want []core.QuotaWindow) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d quotas %+v, want %d %+v", len(got), got, len(want), want)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Group != w.Group || g.Window != w.Window || g.Remaining != w.Remaining {
			t.Errorf("quota[%d] = %+v, want %+v", i, g, w)
		}
		switch {
		case w.ResetsAt == nil:
			if g.ResetsAt != nil {
				t.Errorf("quota[%d].ResetsAt = %v, want nil", i, g.ResetsAt)
			}
		case g.ResetsAt == nil:
			t.Errorf("quota[%d].ResetsAt = nil, want %v", i, w.ResetsAt)
		case !g.ResetsAt.Equal(*w.ResetsAt):
			t.Errorf("quota[%d].ResetsAt = %v, want %v", i, g.ResetsAt, w.ResetsAt)
		}
	}
}

func TestParseCodexModelList(t *testing.T) {
	raw := json.RawMessage(`{
		"data": [
			{"id":"gpt-5.2-codex","model":"gpt-5.2-codex","displayName":"GPT-5.2 Codex","isDefault":true,"hidden":false,"supportedReasoningEfforts":[{"reasoningEffort":"low"},{"reasoningEffort":"high"}]},
			{"id":"internal-only","model":"internal-only","displayName":"Internal","isDefault":true,"hidden":true,"supportedReasoningEfforts":[{"reasoningEffort":"low"}]},
			{"id":"gpt-5.2-mini","model":"gpt-5.2-mini","displayName":"GPT-5.2 Mini","isDefault":false,"hidden":false},
			{"id":"","model":"legacy-model","displayName":"Legacy","supportedReasoningEfforts":[]}
		],
		"nextCursor": "page-2"
	}`)
	got, next, err := parseCodexModelList(raw)
	if err != nil {
		t.Fatalf("parseCodexModelList: %v", err)
	}
	if next != "page-2" {
		t.Fatalf("next cursor = %q, want page-2", next)
	}
	want := []core.ModelOption{
		{ID: "gpt-5.2-codex", Label: "GPT-5.2 Codex", Default: true, Efforts: []string{"low", "high"}},
		{ID: "gpt-5.2-mini", Label: "GPT-5.2 Mini", Efforts: []string{}},
		{ID: "legacy-model", Label: "Legacy", Efforts: []string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %#v, want %#v", got, want)
	}
	for i, m := range got {
		if m.Efforts == nil {
			t.Errorf("models[%d].Efforts is nil, want non-nil empty slice", i)
		}
	}
}

func TestParseCodexModelListEmptyAndMalformed(t *testing.T) {
	got, next, err := parseCodexModelList(json.RawMessage(`{"data":null,"nextCursor":null}`))
	if err != nil {
		t.Fatalf("null page: %v", err)
	}
	if len(got) != 0 || next != "" {
		t.Fatalf("null page = %#v, %q; want empty, empty", got, next)
	}
	if _, _, err := parseCodexModelList(json.RawMessage(`{"data":`)); err == nil {
		t.Fatal("malformed page returned nil error")
	}
}

func TestParseCodexDebugModels(t *testing.T) {
	raw := []byte(`{
		"models": [
			{"slug":"gpt-5.2-codex","display_name":"GPT-5.2 Codex","visibility":"list","supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"}]},
			{"slug":"gpt-5.2-mini","display_name":"GPT-5.2 Mini","visibility":"list"},
			{"slug":"internal","display_name":"Internal","visibility":"hide","supported_reasoning_levels":[{"effort":"low"}]},
			{"slug":"","display_name":"No Slug","visibility":"list","supported_reasoning_levels":[]}
		]
	}`)
	got, err := parseCodexDebugModels(raw)
	if err != nil {
		t.Fatalf("parseCodexDebugModels: %v", err)
	}
	want := []core.ModelOption{
		{ID: "gpt-5.2-codex", Label: "GPT-5.2 Codex", Efforts: []string{"low", "medium"}},
		{ID: "gpt-5.2-mini", Label: "GPT-5.2 Mini", Efforts: []string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %#v, want %#v", got, want)
	}
	for i, m := range got {
		if m.Efforts == nil {
			t.Errorf("models[%d].Efforts is nil, want non-nil empty slice", i)
		}
	}
	if _, err := parseCodexDebugModels([]byte(`{"models":`)); err == nil {
		t.Fatal("malformed debug output returned nil error")
	}
}

func TestParseCodexRateLimitsPrefersCodexPool(t *testing.T) {
	raw := json.RawMessage(`{
		"rateLimits": {
			"limitId": "codex",
			"primary": {"usedPercent": 50, "windowDurationMins": 300},
			"secondary": {"usedPercent": 60, "windowDurationMins": 10080}
		},
		"rateLimitsByLimitId": {
			"codex": {
				"limitId": "codex",
				"planType": "plus",
				"credits": {"hasCredits": true},
				"primary": {"usedPercent": 10, "windowDurationMins": 300, "resetsAt": 1800000000},
				"secondary": {"usedPercent": 25, "windowDurationMins": 10080, "resetsAt": 1800604800}
			},
			"other": {
				"limitId": "other",
				"primary": {"usedPercent": 99, "windowDurationMins": 300}
			}
		}
	}`)
	got, err := parseCodexRateLimits(raw)
	if err != nil {
		t.Fatalf("parseCodexRateLimits: %v", err)
	}
	want := []core.QuotaWindow{
		{Group: "codex", Window: "5h", Remaining: 90, ResetsAt: codexUnixPtr(1800000000)},
		{Group: "codex", Window: "weekly", Remaining: 75, ResetsAt: codexUnixPtr(1800604800)},
	}
	assertCodexQuotas(t, got, want)
}

func TestParseCodexRateLimitsFallback(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []core.QuotaWindow
	}{
		{
			name: "legacy codex limitId",
			raw:  `{"rateLimits":{"limitId":"codex","primary":{"usedPercent":40,"windowDurationMins":300}}}`,
			want: []core.QuotaWindow{{Group: "codex", Window: "5h", Remaining: 60}},
		},
		{
			name: "legacy empty limitId",
			raw:  `{"rateLimits":{"primary":{"usedPercent":40,"windowDurationMins":10080}}}`,
			want: []core.QuotaWindow{{Group: "codex", Window: "weekly", Remaining: 60}},
		},
		{
			name: "legacy other limitId ignored",
			raw:  `{"rateLimits":{"limitId":"spark","primary":{"usedPercent":40,"windowDurationMins":300}}}`,
			want: nil,
		},
		{
			name: "map without codex uses legacy",
			raw: `{
				"rateLimits":{"limitId":"codex","primary":{"usedPercent":20,"windowDurationMins":300}},
				"rateLimitsByLimitId":{"other":{"primary":{"usedPercent":99,"windowDurationMins":300}}}
			}`,
			want: []core.QuotaWindow{{Group: "codex", Window: "5h", Remaining: 80}},
		},
		{
			name: "null codex map entry falls back",
			raw: `{
				"rateLimits":{"limitId":"codex","primary":{"usedPercent":20,"windowDurationMins":300}},
				"rateLimitsByLimitId":{"codex":null}
			}`,
			want: []core.QuotaWindow{{Group: "codex", Window: "5h", Remaining: 80}},
		},
		{
			name: "empty codex map entry falls back",
			raw: `{
				"rateLimits":{"limitId":"codex","primary":{"usedPercent":20,"windowDurationMins":300}},
				"rateLimitsByLimitId":{"codex":{}}
			}`,
			want: []core.QuotaWindow{{Group: "codex", Window: "5h", Remaining: 80}},
		},
		{
			name: "missing both",
			raw:  `{}`,
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseCodexRateLimits(json.RawMessage(tt.raw))
			if err != nil {
				t.Fatalf("parseCodexRateLimits: %v", err)
			}
			assertCodexQuotas(t, got, tt.want)
		})
	}
}

func TestParseCodexRateLimitsWindowsAndClamping(t *testing.T) {
	raw := json.RawMessage(`{
		"rateLimitsByLimitId": {
			"codex": {
				"primary": {"usedPercent": -5, "windowDurationMins": 300, "resetsAt": null},
				"secondary": {"usedPercent": 130, "windowDurationMins": 10080, "resetsAt": 1700000001}
			}
		}
	}`)
	got, err := parseCodexRateLimits(raw)
	if err != nil {
		t.Fatalf("parseCodexRateLimits: %v", err)
	}
	want := []core.QuotaWindow{
		{Group: "codex", Window: "5h", Remaining: 100},
		{Group: "codex", Window: "weekly", Remaining: 0, ResetsAt: codexUnixPtr(1700000001)},
	}
	assertCodexQuotas(t, got, want)
}

func TestParseCodexRateLimitsMapsByDurationOnly(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []core.QuotaWindow
	}{
		{
			name: "unknown durations are not guessed",
			raw: `{"rateLimitsByLimitId":{"codex":{
				"primary":{"usedPercent":10,"windowDurationMins":60},
				"secondary":{"usedPercent":10,"windowDurationMins":10079}
			}}}`,
			want: nil,
		},
		{
			name: "missing duration and usedPercent are skipped",
			raw: `{"rateLimitsByLimitId":{"codex":{
				"primary":{"usedPercent":10},
				"secondary":{"windowDurationMins":300}
			}}}`,
			want: nil,
		},
		{
			name: "slots map by their own duration",
			raw: `{"rateLimitsByLimitId":{"codex":{
				"primary":{"usedPercent":30,"windowDurationMins":10080},
				"secondary":{"usedPercent":20,"windowDurationMins":300}
			}}}`,
			want: []core.QuotaWindow{
				{Group: "codex", Window: "weekly", Remaining: 70},
				{Group: "codex", Window: "5h", Remaining: 80},
			},
		},
		{
			name: "fractional percent with integer-valued duration",
			raw: `{"rateLimitsByLimitId":{"codex":{
				"primary":{"usedPercent":12.5,"windowDurationMins":300.0}
			}}}`,
			want: []core.QuotaWindow{{Group: "codex", Window: "5h", Remaining: 87.5}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseCodexRateLimits(json.RawMessage(tt.raw))
			if err != nil {
				t.Fatalf("parseCodexRateLimits: %v", err)
			}
			assertCodexQuotas(t, got, tt.want)
		})
	}
	if _, err := parseCodexRateLimits(json.RawMessage(`{"rateLimitsByLimitId":`)); err == nil {
		t.Fatal("malformed rate limits returned nil error")
	}
}
