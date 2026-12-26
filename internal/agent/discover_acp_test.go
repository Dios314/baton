package agent

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"alwayson/internal/core"
)

func TestParseHelpEffortsAndModels(t *testing.T) {
	help := `Usage: codebuddy --help

  --model <model>      Model for the current session. Currently supported: (claude-sonnet-4-5[1m], deepseek-v4.1-flash, gpt-6.3-astra)
  --effort <level>     Reasoning effort level (minimal, low, medium, high, xhigh, max)
`
	if got := parseHelpEfforts(help); !slices.Equal(got, []string{"minimal", "low", "medium", "high", "xhigh", "max"}) {
		t.Fatalf("efforts = %v", got)
	}
	if got := parseHelpModels(help); !slices.Equal(got, []string{"claude-sonnet-4-5[1m]", "deepseek-v4.1-flash", "gpt-6.3-astra"}) {
		t.Fatalf("models = %v", got)
	}
	if got := parseHelpEfforts("no flags here"); len(got) != 0 {
		t.Fatalf("unexpected efforts %v", got)
	}
	if got := parseHelpModels("--model <model> nothing"); len(got) != 0 {
		t.Fatalf("unexpected models %v", got)
	}
}

func TestParseListModels(t *testing.T) {
	out := "MODEL\nqwen3-coder-plus\r\n  qoder-pro  \n\nqwen3-coder-plus\n"
	if got := parseListModels(out); !slices.Equal(got, []string{"qwen3-coder-plus", "qoder-pro"}) {
		t.Fatalf("models = %v", got)
	}
	if got := parseListModels("MODEL\n"); len(got) != 0 {
		t.Fatalf("models = %v", got)
	}
}

func TestACPModelOptionsExactMeta(t *testing.T) {
	raw := `{
		"models": {
			"currentModelId": "deepseek-v4.1-flash",
			"availableModels": [
				{
					"modelId": "deepseek-v4.1-flash",
					"name": "DeepSeek V4.1 Flash",
					"_meta": {
						"supportsReasoning": true,
						"effortOptions": [
							{"value": "enabled", "name": "Enabled"},
							{"value": "medium", "name": "Medium"},
							{"value": "high"},
							{"value": "ultra"},
							{"value": "max"}
						]
					}
				},
				{
					"modelId": "vendor/model-no-reasoning",
					"name": "No Reasoning",
					"_meta": {"supportsReasoning": false, "effortOptions": [{"value": "high"}]}
				},
				{
					"modelId": "vendor/model-empty-efforts",
					"name": "Empty",
					"_meta": {"supportsReasoning": true, "effortOptions": []}
				},
				{
					"modelId": "vendor/model-no-meta",
					"name": "Plain"
				}
			]
		},
		"configOptions": [
			{
				"id": "thought_level",
				"category": "thought_level",
				"options": [{"value": "enabled", "name": "Enabled"}, {"value": "high", "name": "High"}]
			}
		]
	}`
	res, err := parseACPResult([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	cli := parseHelpEfforts("--effort <level> Reasoning effort level (minimal, low, medium, high, xhigh, max)")
	models := acpModelOptions(res, cli)
	if len(models) != 4 {
		t.Fatalf("models = %+v", models)
	}
	first := models[0]
	if first.ID != "deepseek-v4.1-flash" || first.Label != "DeepSeek V4.1 Flash" || !first.Default {
		t.Fatalf("first = %+v", first)
	}
	if !slices.Equal(first.Efforts, []string{"medium", "high", "max"}) {
		t.Fatalf("first efforts = %v", first.Efforts)
	}
	if models[1].Efforts == nil || len(models[1].Efforts) != 0 {
		t.Fatalf("no-reasoning efforts = %#v", models[1].Efforts)
	}
	if models[2].Efforts == nil || len(models[2].Efforts) != 0 {
		t.Fatalf("empty efforts = %#v", models[2].Efforts)
	}
	if models[3].Efforts != nil {
		t.Fatalf("missing meta efforts = %#v", models[3].Efforts)
	}
	if models[3].ID != "vendor/model-no-meta" || models[3].Default {
		t.Fatalf("plain model = %+v", models[3])
	}
	b, err := json.Marshal(models[3])
	if err != nil || !strings.Contains(string(b), `"efforts":null`) {
		t.Fatalf("nil efforts json = %s, %v", b, err)
	}
}

func TestACPModelOptionsFromConfigModelMeta(t *testing.T) {
	raw := `{
		"models": {"currentModelId": "model-a", "availableModels": [{"modelId": "model-a", "name": "Model A"}]},
		"configOptions": [
			{
				"id": "model",
				"category": "model",
				"options": [
					{"value": "model-a", "name": "Model A", "_meta": {"supportsReasoning": true, "effortOptions": [{"value": "low"}, {"value": "high"}, {"value": "disabled"}]}},
					{"value": "model-b", "name": "Model B", "_meta": {"supportsReasoning": false}}
				]
			}
		]
	}`
	res, err := parseACPResult([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	models := acpModelOptions(res, []string{"low", "medium", "high"})
	if len(models) != 1 {
		t.Fatalf("models = %+v", models)
	}
	if !slices.Equal(models[0].Efforts, []string{"low", "high"}) {
		t.Fatalf("efforts = %v", models[0].Efforts)
	}
}

func TestACPModelOptionsFallbackToConfigOptions(t *testing.T) {
	raw := `{
		"models": {"currentModelId": "model-b"},
		"configOptions": [
			{
				"id": "model",
				"category": "model",
				"options": [
					{"value": "model-a", "name": "Model A", "_meta": {"supportsReasoning": true, "effortOptions": [{"value": "medium"}, {"value": "high"}]}},
					{"value": "model-b", "name": "Model B", "_meta": {"supportsReasoning": false}}
				]
			}
		]
	}`
	res, err := parseACPResult([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	models := acpModelOptions(res, []string{"medium", "high"})
	if len(models) != 2 || models[1].ID != "model-b" || !models[1].Default {
		t.Fatalf("models = %+v", models)
	}
	if !slices.Equal(models[0].Efforts, []string{"medium", "high"}) {
		t.Fatalf("model-a efforts = %v", models[0].Efforts)
	}
	if models[1].Efforts == nil || len(models[1].Efforts) != 0 {
		t.Fatalf("model-b efforts = %#v", models[1].Efforts)
	}
}

func TestACPThoughtLevels(t *testing.T) {
	raw := `{
		"models": {"currentModelId": "qoder-pro", "availableModels": [{"modelId": "qoder-pro", "name": "Qoder Pro"}]},
		"configOptions": [
			{"id": "reasoning_effort", "category": "thought_level", "options": [{"value": "low", "name": "Low"}, {"value": "medium", "name": "Medium"}, {"value": "enabled", "name": "Enabled"}, {"value": "low"}]},
			{"id": "other", "category": "mode", "options": [{"value": "fast"}]}
		]
	}`
	res, err := parseACPResult([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got := acpThoughtLevels(res); !slices.Equal(got, []string{"low", "medium"}) {
		t.Fatalf("thought levels = %v", got)
	}
	models := acpModelOptions(res, nil)
	if len(models) != 1 || models[0].ID != "qoder-pro" || models[0].Efforts != nil {
		t.Fatalf("qoder models = %+v", models)
	}
}

func TestACPResultMergeAndEmpty(t *testing.T) {
	initRes, err := parseACPResult([]byte(`{"configOptions":[{"id":"thought_level","category":"thought_level","options":[{"value":"high"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	sessionRes, err := parseACPResult([]byte(`{"models":{"currentModelId":"m1","availableModels":[{"modelId":"m1"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	merged := mergeACPResults(sessionRes, initRes)
	if len(merged.Models.AvailableModels) != 1 || len(merged.ConfigOptions) != 1 {
		t.Fatalf("merged = %+v", merged)
	}
	if _, err := parseACPResult([]byte("  ")); err == nil {
		t.Fatal("expected error for empty result")
	}
	if _, err := parseACPResult([]byte("not json")); err == nil {
		t.Fatal("expected error for invalid result")
	}
	var cap core.Capability
	if cap.Models != nil || cap.Source != "" {
		t.Fatalf("zero capability = %+v", cap)
	}
}
