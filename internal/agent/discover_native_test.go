package agent

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseClaudeModels(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"system","subtype":"init"}`,
		`not json`,
		`{"type":"control_response","response":{"subtype":"error","request_id":"probe","error":"failed"}}`,
		`{"type":"control_response","response":{"subtype":"success","request_id":"other","response":{"models":[{"value":"wrong"}]}}}`,
		`{"type":"control_response","response":{"subtype":"success","request_id":"probe","response":{"models":[{"value":"claude-sonnet","resolvedModel":"claude-sonnet-4-5","displayName":"Sonnet 4.5","disabled":false,"supportsEffort":true,"supportedEffortLevels":["high","max"]},{"value":"claude-haiku","displayName":"Haiku","supportsEffort":false,"supportedEffortLevels":["high"]},{"value":"claude-hidden","displayName":"Hidden","disabled":true,"supportsEffort":true,"supportedEffortLevels":["high"]},{"value":"claude-no-list","displayName":"No List","supportsEffort":true}]}}}`,
	}, "\n")
	got := parseClaudeModels([]byte(stream))
	if len(got) != 3 {
		t.Fatalf("models = %+v", got)
	}
	if got[0].ID != "claude-sonnet-4-5" || got[0].Label != "Sonnet 4.5" || !reflect.DeepEqual(got[0].Efforts, []string{"high", "max"}) {
		t.Fatalf("first model = %+v", got[0])
	}
	if got[1].ID != "claude-haiku" || got[1].Label != "Haiku" || got[1].Efforts == nil || len(got[1].Efforts) != 0 {
		t.Fatalf("second model = %+v", got[1])
	}
	if got[2].ID != "claude-no-list" || got[2].Efforts == nil || len(got[2].Efforts) != 0 {
		t.Fatalf("third model = %+v", got[2])
	}
}

func TestParseClaudeModelsEmpty(t *testing.T) {
	if got := parseClaudeModels([]byte("noise\n")); len(got) != 0 {
		t.Fatalf("models = %+v", got)
	}
}

func TestParseAgyModels(t *testing.T) {
	out := "Loading models...\n" +
		"id\tlabel\n" +
		"gemini-neon\tGemini Neon\n" +
		"models:\n" +
		"gemini-carbon\n" +
		"warning: something noisy\n" +
		"\x1b[32mgemini-old\x1b[0m\tGemini Old\n" +
		"done\n"
	got := parseAgyModels([]byte(out))
	want := []string{"gemini-neon", "gemini-carbon", "gemini-old"}
	if len(got) != len(want) {
		t.Fatalf("models = %+v", got)
	}
	for i := range want {
		if got[i].ID != want[i] {
			t.Fatalf("model %d = %+v, want id %q", i, got[i], want[i])
		}
	}
	if got[0].Label != "Gemini Neon" || got[1].Label != "" || got[2].Label != "Gemini Old" {
		t.Fatalf("labels = %q, %q, %q", got[0].Label, got[1].Label, got[2].Label)
	}
}

func TestParseAgyEfforts(t *testing.T) {
	help := "Usage: agy [flags]\n\n" +
		"  --model string      model to use\n" +
		"  --effort string     reasoning effort (none|low|medium|high|xhigh|max) (default \"high\")\n" +
		"  --json              print json\n"
	got := parseAgyEfforts(help)
	want := []string{"none", "low", "medium", "high", "xhigh", "max"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("efforts = %v, want %v", got, want)
	}
	subset := "  --effort string\n     level (low|medium|high)\n  --other string  (a|b)\n"
	if got := parseAgyEfforts(subset); !reflect.DeepEqual(got, []string{"low", "medium", "high"}) {
		t.Fatalf("subset efforts = %v", got)
	}
	if got := parseAgyEfforts("  --model string  model\n"); got != nil {
		t.Fatalf("missing effort help = %v", got)
	}
}

func TestParseAgyUsage(t *testing.T) {
	body := `{"status":"SUCCESS","command":{"data":{"groups":[` +
		`{"description":"Models within this group: Gemini Neon, Gemini Carbon,","buckets":[` +
		`{"window":"weekly","remaining_fraction":0.912,"reset_time":"2027-01-01T06:09:11Z"},` +
		`{"window":"5h","remaining_fraction":1}]},` +
		`{"description":"raw account secret@example.com","buckets":[` +
		`{"window":"weekly","remaining_fraction":0.5},{"window":"monthly","remaining_fraction":0.6},{"window":"5h"}]}` +
		`]}}}`
	got := parseAgyUsage([]byte(body))
	if len(got) != 3 {
		t.Fatalf("quotas = %+v", got)
	}
	if got[0].Group != "Gemini Neon, Gemini Carbon" || got[0].Window != "weekly" {
		t.Fatalf("first quota = %+v", got[0])
	}
	if diff := got[0].Remaining - 91.2; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("remaining = %v", got[0].Remaining)
	}
	wantReset := time.Date(2027, 1, 1, 6, 9, 11, 0, time.UTC)
	if got[0].ResetsAt == nil || !got[0].ResetsAt.Equal(wantReset) {
		t.Fatalf("resets = %v", got[0].ResetsAt)
	}
	if got[1].Window != "5h" || got[1].Remaining != 100 || got[1].ResetsAt != nil {
		t.Fatalf("second quota = %+v", got[1])
	}
	if got[2].Group != "group 2" || strings.Contains(got[2].Group, "secret") || got[2].Remaining != 50 || got[2].ResetsAt != nil {
		t.Fatalf("third quota = %+v", got[2])
	}
}

func TestParseAgyUsageStatusAndClamp(t *testing.T) {
	if got := parseAgyUsage([]byte(`{"status":"FAILURE"}`)); got != nil {
		t.Fatalf("failure quotas = %+v", got)
	}
	if got := parseAgyUsage([]byte(`not json`)); got != nil {
		t.Fatalf("invalid quotas = %+v", got)
	}
	body := `{"status":"SUCCESS","command":{"data":{"groups":[{"buckets":[` +
		`{"window":"5h","remaining_fraction":1.5,"reset_time":"bad"},` +
		`{"window":"weekly","remaining_fraction":-0.2,"reset_time":""}]}]}}}`
	got := parseAgyUsage([]byte(body))
	if len(got) != 2 {
		t.Fatalf("quotas = %+v", got)
	}
	if got[0].Group != "group 1" || got[0].Remaining != 100 || got[0].ResetsAt != nil {
		t.Fatalf("clamped high = %+v", got[0])
	}
	if got[1].Remaining != 0 {
		t.Fatalf("clamped low = %+v", got[1])
	}
}
