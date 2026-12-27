package httpapi

import (
	"encoding/json"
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
				health["wakeups"] != tc.rules || health["tasks"] != tc.wait {
				t.Fatalf("health = %s", w.Body)
			}
			// A registered route returns a JSON project error for an unknown
			// project. The mux returns a plain 404 when the feature is off.
			for _, route := range []string{
				"GET wakeups", "POST wakeups", "PUT wakeups/k", "GET wakeups/k",
				"GET wakeups/k/receipts", "GET wakeups/k/explain", "POST wakeups/k/cancel",
				"POST wakeups/k/check", "POST tasks/t/wait",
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
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"POST", "wakeups", script, 503},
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
