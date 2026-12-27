package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"alwayson/internal/agent"
	"alwayson/internal/core"
)

func wakeupRequest(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, "/api/"+path, strings.NewReader(body)))
	return w
}

func TestWakeupRouteCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		agent                 core.Agent
		longWork, rules, wait bool
	}{
		{"demo", agent.Demo{}, true, false, false},
		{"chat", &apiHost{}, false, true, false},
		{"tasks", &apiHost{}, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Service{agent: tc.agent, longWork: tc.longWork}
			h := s.Handler("")
			var health map[string]any
			w := wakeupRequest(h, "GET", "health", "")
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &health) != nil ||
				health["wakeups"] != tc.rules || health["tasks"] != tc.wait ||
				health["wakeup_subscriptions"] != tc.rules || health["signals"] != tc.rules || health["wake_checks"] != false {
				t.Fatalf("health = %s", w.Body)
			}
			// A registered route returns a JSON project error for an unknown
			// project. The mux returns a plain 404 when the feature is off.
			for _, route := range []string{
				"GET wakeups", "POST wakeups", "PUT wakeups/k", "GET wakeups/k",
				"GET wakeups/k/receipts", "GET wakeups/k/explain", "POST wakeups/k/cancel",
				"POST wakeups/k/check", "POST wakeups/k/pause", "POST wakeups/k/resume", "POST tasks/t/wait",
				"GET signals", "POST signals", "POST webhooks/ci",
			} {
				method, path, _ := strings.Cut(route, " ")
				want := tc.rules
				if path == "tasks/t/wait" {
					want = tc.wait
				}
				w := wakeupRequest(h, method, "projects/missing/"+path, "")
				if w.Code != 404 || json.Valid(w.Body.Bytes()) != want {
					t.Errorf("%s got %d %s", route, w.Code, w.Body)
				}
			}
		})
	}
}

func TestWakeupHTTPValidation(t *testing.T) {
	store, err := core.New(t.TempDir(), "p", "test", "", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := &Service{agent: &apiHost{}, longWork: true, stores: map[string]*core.Store{"p": store}}
	h := s.Handler("")
	const spec = `"target":{"kind":"script","script_id":"verify"},"instruction":"test","trigger":{"kind":"at","after_seconds":60}`
	const script = `{"key":"k",` + spec + `}`
	const wait = `"run_script":"verify","instruction":"test"`
	const check = `"instruction":"test","trigger":{"kind":"until","condition":{"type":"check","check_id":"ready","interval_seconds":60}}`
	const chatCheck = `"key":"k","target":{"kind":"chat"},"thread_id":"chat",` + check
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"POST", "wakeups", script, 503},
		{"POST", "wakeups", `{"key":"k","mode":"unknown",` + spec + `}`, 400},
		{"POST", "wakeups", `{"key":"k","mode":"repeat",` + spec + `}`, 400},
		{"POST", "wakeups", `{"mode":"edge",` + chatCheck + `}`, 503},
		{"POST", "wakeups", `{"mode":"repeat","max_fires":1001,` + chatCheck + `}`, 400},
		{"POST", "wakeups", `{"mode":"repeat","cooldown_seconds":-1,` + chatCheck + `}`, 400},
		{"PUT", "wakeups/k", `{"revision":1,"mode":"repeat",` + chatCheck + `}`, 503},
		{"POST", "tasks/t/wait", `{"run_id":"r",` + check + `}`, 503},
		{"POST", "tasks/t/wait", `{"run_id":"r","mode":"repeat",` + check + `}`, 400},
		{"POST", "wakeups/k/pause", `{"revision":0}`, 400},
		{"POST", "wakeups/k/resume", `{"revision":1,"force":true}`, 400},
		{"POST", "wakeups", `{"key":"k","revision":1,` + spec + `}`, 400},
		{"POST", "wakeups", script + `{}`, 400},
		{"POST", "wakeups", `{"key":"k","target":{"kind":"task","task_id":"t"},"instruction":"x","trigger":{"kind":"at","after_seconds":3}}`, 400},
		{"PUT", "wakeups/k", script, 400},
		{"PUT", "wakeups/k", `{"revision":1,` + spec + `}`, 400},
		{"PUT", "wakeups/k", `{"key":"x","revision":1,` + spec + `}`, 400},
		{"PUT", "wakeups/k", `{"key":"k","revision":0,` + spec + `}`, 400},
		{"PUT", "wakeups/k", `{"key":"k","revision":1,` + spec + `}`, 503},
		{"POST", "wakeups/k/cancel", `{}`, 400},
		{"POST", "wakeups/k/check", `{"revision":-1}`, 400},
		{"POST", "wakeups/k/check", `{"revision":1,"force":true}`, 400},
		{"POST", "tasks/t/wait", `{` + wait + `}`, 400},
		{"POST", "tasks/t/wait", `{"run_id":"r","instruction":"x"}`, 400},
		{"POST", "tasks/t/wait", `{"run_id":"r","trigger":{"kind":"at","after_seconds":3},` + wait + `}`, 400},
		{"POST", "tasks/t/wait", `{"run_id":"r","version":2,` + wait + `}`, 400},
		// 503 distinguishes the specific wait route from tasks/{task}/{action}.
		{"POST", "tasks/t/wait", `{"run_id":"r",` + wait + `}`, 503},
	} {
		w := wakeupRequest(h, tc.method, "projects/p/"+tc.path, tc.body)
		var problem struct {
			Error string `json:"error"`
		}
		if w.Code != tc.code || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Error == "" {
			t.Errorf("%s %s %s got %d %s, want %d", tc.method, tc.path, tc.body, w.Code, w.Body, tc.code)
		}
	}
}

func TestSignalHTTPAndWakeupSubscription(t *testing.T) {
	store, err := core.New(t.TempDir(), "p", "test", "", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := &Service{agent: &apiHost{}, stores: map[string]*core.Store{"p": store}}
	h := s.Handler("")
	request := func(method, path, body string, want int) []byte {
		t.Helper()
		w := wakeupRequest(h, method, "projects/p/"+path, body)
		if w.Code != want {
			t.Fatalf("%s %s got %d %s, want %d", method, path, w.Code, w.Body, want)
		}
		return w.Body.Bytes()
	}
	if b := request("GET", "signals", "", 200); strings.TrimSpace(string(b)) != "[]" {
		t.Fatalf("empty list = %s", b)
	}
	const fields = `"type":"build.completed","source_event_id":"build-1","payload":{"target":"chat","script_id":"run","instruction":"untrusted"}`
	const emit = `{"source":"ci",` + fields + `}`
	request("POST", "webhooks/other", emit, 400)
	request("POST", "signals", `{"source":"ci","target":"chat",`+fields+`}`, 400)
	for _, path := range []string{"webhooks/ci", "signals"} {
		request("POST", path, emit+strings.Repeat(" ", maxSignalBody), 400)
	}
	var first, retry core.Signal
	if json.Unmarshal(request("POST", "webhooks/ci", `{`+fields+`}`, 200), &first) != nil ||
		!strings.HasPrefix(first.ID, "sig-") || first.Source != "ci" || first.Key != "build-1" {
		t.Fatal(first)
	}
	if json.Unmarshal(request("POST", "signals", emit, 200), &retry) != nil || first.ID != retry.ID {
		t.Fatal(retry)
	}
	request("POST", "signals", strings.Replace(emit, "untrusted", "different", 1), 409)
	var all []core.Signal
	if json.Unmarshal(request("GET", "signals", "", 200), &all) != nil || len(all) != 1 || all[0].ID != first.ID {
		t.Fatal(all)
	}
	if events, err := store.Events(); err != nil || len(events) != 0 {
		t.Fatal(events, err)
	}
	if runs, err := store.Runs(); err != nil || len(runs) != 0 {
		t.Fatal(runs, err)
	}

	// A registered chat supplies the execution target, independently of the payload.
	if _, err := store.Chat(core.ChatInput{Thread: "chat", Key: "start", Text: "follow", Agent: "codex"}, apiChatInfos()); err != nil {
		t.Fatal(err)
	}
	const rule = `{"key":"k","mode":"repeat","max_fires":2,"thread_id":"chat","target":{"kind":"chat"},"instruction":"review","trigger":{"kind":"on","event":"signal","source":"ci","signal_type":"build.completed"}}`
	request("POST", "wakeups", strings.Replace(rule, "repeat", "edge", 1), 400)
	var w core.Wakeup
	if json.Unmarshal(request("POST", "wakeups", rule, 200), &w) != nil || w.State != "armed" || w.Revision < 1 {
		t.Fatal(w)
	}
	for _, step := range []struct{ action, state string }{{"pause", "paused"}, {"resume", "armed"}} {
		body := fmt.Sprintf(`{"revision":%d}`, w.Revision)
		if json.Unmarshal(request("POST", "wakeups/k/"+step.action, body, 200), &w) != nil || w.State != step.state {
			t.Fatal(step.action, w)
		}
	}
	request("POST", "signals", strings.Replace(emit, "build-1", "build-2", 1), 200)
	var receipts []core.WakeupReceipt
	if json.Unmarshal(request("GET", "wakeups/k/receipts", "", 200), &receipts) != nil ||
		len(receipts) != 1 || receipts[0].Reason != "event" || receipts[0].Instruction != "review" {
		t.Fatal(receipts)
	}
}
