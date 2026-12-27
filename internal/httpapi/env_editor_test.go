package httpapi

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"alwayson/internal/agent"
	"alwayson/internal/core"
)

func editorService(t *testing.T) *Service {
	t.Helper()
	store, err := core.New(t.TempDir(), "demo", "Demo", "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return &Service{agent: &apiHost{infos: apiChatInfos()}, stores: map[string]*core.Store{"demo": store}}
}

func editorRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, "http://localhost:8787/api/"+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:4000"
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	return r
}

const editorRuntime = "projects/demo/runtime"

func TestEnvironmentEditorHTTP(t *testing.T) {
	h := editorService(t).Handler("")
	t.Setenv("BATON_SECRET_EDITOR", "host-canary")
	var audit bytes.Buffer
	old := log.Writer()
	log.SetOutput(&audit)
	defer log.SetOutput(old)

	request := func(method, path, body string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, editorRequest(method, editorRuntime+path, body))
		if w.Code != status || status == 200 && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: status %d, cache %q", method, path, w.Code, w.Header().Get("Cache-Control"))
		}
		data := w.Body.String()
		if path == "/env/reveal" && status == 200 {
			return data // Checked against the exact project layer below.
		}
		for _, marker := range []string{"host-canary", "profile-canary", "project-canary", "${secret.EDITOR}"} {
			if strings.Contains(data, marker) {
				t.Fatalf("%s %s disclosed private data", method, path)
			}
		}
		return data
	}
	equalJSON := func(got, want string) {
		t.Helper()
		var a, b any
		if json.Unmarshal([]byte(got), &a) != nil || json.Unmarshal([]byte(want), &b) != nil || !reflect.DeepEqual(a, b) {
			t.Fatal("unexpected response fields")
		}
	}

	equalJSON(request("GET", "/env", "", 200), `{"revision":1,"active":"","items":[],"profile_keys":[]}`)
	equalJSON(request("POST", "/env/reveal", "{}", 200), `{"project_id":"demo","revision":1,"active":"","items":{},"profile_keys":[]}`)
	request("POST", "", `{"op":"env.set","name":"OLD","value":"x"}`, 200)
	request("POST", "", `{"op":"env.unset","name":"OLD","revision":2}`, 200)
	request("POST", "", `{"op":"profile.put","name":"dev","value":{"env":{"ZONE":"profile-canary","EXTRA":"profile-canary"}}}`, 200)
	request("POST", "", `{"op":"profile.use","name":"dev"}`, 200)
	const replace = `{"op":"env.replace","revision":5,"value":{"ZONE":"project-canary","APP_TOKEN":"${secret.EDITOR}"}}`
	equalJSON(request("POST", "", replace, 200), `{"ok":true,"revision":6}`)
	request("POST", "", replace, 409)
	equalJSON(request("GET", "/env?reveal=true&profile=other", "", 200),
		`{"revision":6,"active":"dev","items":["APP_TOKEN","ZONE"],"profile_keys":["EXTRA","ZONE"]}`)
	for _, path := range []string{"/executions", "/inspect", "/profile", "/skill", "/mcp"} {
		if strings.Contains(request("GET", path, "", 200), "profile_keys") {
			t.Fatal("unrelated runtime view changed", path)
		}
	}
	request("GET", "/reveal", "", 404)
	request("GET", "/env/reveal", "", 405)
	request("HEAD", "/env/reveal", "", 405)
	equalJSON(request("POST", "/env/reveal", "{}", 200),
		`{"project_id":"demo","revision":6,"active":"dev","items":{"ZONE":"project-canary","APP_TOKEN":"${secret.EDITOR}"},"profile_keys":["EXTRA","ZONE"]}`)
	logs := audit.String()
	if !strings.Contains(logs, "env.reveal project_id=demo revision=6 count=2") ||
		!strings.Contains(logs, "env.replace project_id=demo revision=6 count=2") ||
		strings.Contains(logs, "${secret.") || strings.Contains(logs, "canary") || strings.Contains(logs, "APP_TOKEN") {
		t.Fatal("expected metadata-only environment audit")
	}
}

func TestEnvironmentEditorAccess(t *testing.T) {
	s := editorService(t)
	h := s.Handler("")
	demo := (&Service{agent: agent.Demo{}, stores: s.stores}).Handler("")
	for _, tc := range []struct {
		h                 http.Handler
		peer, host        string
		enabled, settings bool
	}{
		{h, "127.0.0.1:9", "localhost", true, true},
		{h, "[::1]:9", "[::1]:8787", true, true},
		{h, "192.0.2.9:9", "localhost", false, true},
		{h, "127.0.0.1:9", "untrusted.test", false, true},
		{demo, "127.0.0.1:9", "localhost", false, false},
	} {
		serve := func(method, path, body string) *httptest.ResponseRecorder {
			r := editorRequest(method, path, body)
			r.RemoteAddr, r.Host = tc.peer, tc.host
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			w := httptest.NewRecorder()
			tc.h.ServeHTTP(w, r)
			return w
		}
		var flags struct {
			Editor   bool `json:"environment_editor"`
			Settings bool `json:"execution_settings"`
		}
		res := serve("GET", "health", "")
		if json.Unmarshal(res.Body.Bytes(), &flags) != nil || flags.Editor != tc.enabled || flags.Settings != tc.settings {
			t.Fatal("incorrect capabilities", tc.peer, tc.host)
		}
		want := 404
		if tc.enabled {
			want = 200
		}
		if serve("POST", editorRuntime+"/env/reveal", "{}").Code != want {
			t.Fatal("incorrect reveal access", tc.peer, tc.host)
		}
		if serve("POST", editorRuntime, `{"op":"env.replace","revision":1,"value":{}}`).Code != want {
			t.Fatal("incorrect write access", tc.peer, tc.host)
		}
	}
	for key, value := range map[string]string{
		"Origin": "http://localhost:8787", "Referer": "http://localhost:8787/",
		"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "cors", "Content-Type": "text/plain",
	} {
		r := editorRequest("POST", editorRuntime+"/env/reveal", "{}")
		r.Header.Set(key, value)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code < 400 || w.Code >= 500 || w.Header().Get("Cache-Control") != "no-store" {
			t.Error("unexpected browser response", key, w.Code)
		}
	}
}

func TestEnvironmentEditorBadRequests(t *testing.T) {
	h := editorService(t).Handler("")
	bad := func(path, body string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, editorRequest("POST", editorRuntime+path, body))
		if w.Code != 400 || strings.Contains(w.Body.String(), "private-value") {
			t.Error("expected redacted HTTP 400", w.Code)
		}
	}
	for _, body := range []string{"", "null", "[]", "{}{}", `{"private-value":true}`} {
		bad("/env/reveal", body)
	}
	bad("", "null")
	for _, fields := range []string{
		`"value":{}`, `"revision":null,"value":{}`, `"revision":0,"value":{}`, `"revision":1`,
		`"revision":1.5,"value":{}`, `"revision":"1","value":{}`, `"revision":9223372036854775808,"value":{}`,
		`"revision":1,"value":null`, `"revision":1,"value":{"K":null}`, `"revision":1,"value":{"K":123}`,
		`"revision":1,"value":{"K":"x","K":"private-value"}`, `"revision":1,"value":{"API_KEY":"private-value"}`,
		`"revision":1,"value":{"PATH":"private-value"}`, `"revision":1,"value":{},"profile":null`,
		`"revision":1,"value":{},"name":""`, `"revision":1,"value":{},"private-value":1`,
		`"revision":2,"Revision":1,"value":{}`, `"revision":1,"value":null,"value":{}`,
		`"revision":1,"value":{},"op":"env.replace"`, `"revision":1,"value":{}}{`,
	} {
		bad("", `{"op":"env.replace",`+fields+`}`)
	}
	bad("", `{"op":"env.set","name":"K","value":"private-value","revision":null}`)
}
