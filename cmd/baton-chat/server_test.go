package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testChatHost = "127.0.0.1:8790"

func chatRequest(method, target, body string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Host = testChatHost
	r.RemoteAddr = "127.0.0.1:5050"
	r.Header.Set("Origin", "http://"+r.Host)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Referer", "http://"+r.Host+"/")
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	return r
}

func chatResult(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestChatProxy(t *testing.T) {
	const image = "\x89PNG\x00\xff"
	const edit = `{"thread_id":"chat","event_id":"ev-2","action":"edit","text":"改后全文"}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, k := range []string{"Cookie", "Authorization", "Origin", "X-Forwarded-Host", "X-Forwarded-For"} {
			if r.Header.Get(k) != "" {
				t.Errorf("leaked %s", k)
			}
		}
		w.Header().Set("Set-Cookie", "token=private")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		switch r.URL.Path {
		case "/cli/api/agents/models":
			if r.URL.RawQuery != "provider=agent_1.dev-2" {
				t.Error(r.URL)
			}
		case "/cli/api/projects/p/runtime/executions":
			if r.URL.RawQuery != "" {
				t.Error(r.URL)
			}
		case "/cli/api/projects/p/images":
			body, _ := io.ReadAll(r.Body)
			if r.URL.Query().Get("name") != "原图 +1.png" || string(body) != image || r.Header.Get("Content-Type") != "image/png" {
				t.Error("changed image upload")
			}
		case "/cli/api/projects/p/images/img":
			w.Header().Set("Content-Type", "image/png")
			io.WriteString(w, image)
			return
		case "/cli/api/projects/p/chat":
			if r.Header.Get("Idempotency-Key") != "msg1" {
				t.Error("lost key")
			}
			w.WriteHeader(409)
			io.Copy(w, r.Body)
			return
		case "/cli/api/projects/p/chat/queue":
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != edit || r.Header.Get("Idempotency-Key") != "" {
				t.Error("changed queue request", string(body), err)
			}
		case "/cli/api/projects/p/file":
			if r.URL.Query().Get("path") != "artifacts/a.txt" {
				t.Error(r.URL)
			}
		case "/cli/api/health":
			if r.Header.Get("Accept") == "redirect" {
				http.Redirect(w, r, "/admin", 302)
				return
			}
		case "/admin":
			t.Error("followed redirect")
		}
		io.WriteString(w, r.Method+" "+r.URL.Path)
	}))
	defer up.Close()
	h := newChatHandler(testChatHost, nil, up.URL+"/cli/api")
	for _, route := range []string{
		"GET health", "GET agents", "GET projects", "GET chat/sessions", "GET projects/p/status",
		"GET agents/models?provider=agent_1.dev-2", "GET projects/p/runtime/executions",
		"GET projects/p/chat/sessions", "GET projects/p/chat/sessions/a-1", "GET projects/p/threads/a-1",
		"GET projects/p/files", "GET projects/p/file?path=artifacts%2Fa.txt", "POST projects",
		"POST projects/p/questions/q-1/answer", "POST projects/p/images?name=" + url.QueryEscape("原图 +1.png"),
		"GET projects/p/images/img", "POST projects/p/chat", "POST projects/p/chat/queue",
	} {
		method, target, _ := strings.Cut(route, " ")
		p, _, _ := strings.Cut(target, "?")
		body, kind := "", "application/json; charset=utf-8"
		if method == "POST" {
			body = `{"key":1}`
		}
		if p == "projects/p/images" {
			body, kind = image, "image/png"
		}
		if p == "projects/p/chat/queue" {
			body = edit
		}
		r := chatRequest(method, "/api/"+target, body)
		r.Header.Set("Content-Type", kind)
		r.Header.Set("Idempotency-Key", "msg1")
		for _, key := range []string{"Cookie", "Authorization", "X-Forwarded-Host", "X-Forwarded-For"} {
			r.Header.Set(key, "private")
		}
		w := chatResult(h, r)
		code, want := 200, method+" /cli/api/"+p
		if p == "projects/p/chat" {
			code, want = 409, body
		}
		if p == "projects/p/images/img" {
			want = image
			if w.Header().Get("Content-Type") != "image/png" {
				t.Error("lost image type")
			}
		}
		if w.Code != code || w.Body.String() != want || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: %d %s %v", route, w.Code, w.Body.String(), w.Header())
		}
	}
	r := chatRequest("GET", "/api/health", "")
	r.Header.Set("Accept", "redirect")
	if w := chatResult(h, r); w.Code != 502 || w.Header().Get("Location") != "" {
		t.Error(w.Code, w.Header())
	}
}

func TestChatDenied(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected upstream request %s", r.URL) }))
	defer up.Close()
	h := newChatHandler(testChatHost, nil, up.URL+"/api")
	for _, route := range []string{
		"HEAD /api/projects", "OPTIONS /api/agents", "GET /api/skill", "GET /api/logs", "POST /api/daemon/drain",
		"POST /api/agents/models?provider=codex", "HEAD /api/agents/models?provider=codex", "GET /api/agents/quota",
		"POST /api/projects/p/runtime/executions", "HEAD /api/projects/p/runtime/executions",
		"GET /api/projects/p/runtime/executions?provider=codex", "GET /api/projects/.p/runtime/executions",
		"POST /api/imports", "GET /api/projects/p/runtime/env", "POST /api/projects/p/pause", "GET /api/projects/p/tasks",
		"GET /api/projects/p/images", "GET /api/projects/p/chat", "POST /api/projects/p/files", "PUT /api/projects/p/file",
		"GET /api/projects/p/chat/queue", "POST /api/projects/p/chat/queue?run_id=r",
		"GET /api/projects/p/chat/pull", "POST /api/projects/p/chat/pull",
		"POST /api/projects/p/questions/q/dismiss", "GET /cli/api/projects", "GET /api/health?path=admin",
		"GET /api//projects", "GET /api/projects/../health", "GET /api/projects/%2e%2e/status",
		"GET /api/projects/p/threads/a%2Fb", "GET /api/projects/p%5Cx/status", "GET http://127.0.0.1:8790/api/health",
		"POST /api/projects/p/images?name=..%2Fx", "POST /api/projects/p/images?name=a&name=b",
		"GET /api/projects/p/file", "GET /api/projects/p/file?path=artifacts/a&path=goal.md",
		"GET /api/projects/p/file?path=artifacts/a&x=b", "GET /api/projects/p/file?path=artifacts%252Fa",
	} {
		method, target, _ := strings.Cut(route, " ")
		if w := chatResult(h, chatRequest(method, target, "{}")); w.Code < 400 || w.Code >= 500 {
			t.Error(route, w.Code)
		}
	}
	for _, query := range []string{
		"", "?provider", "?provider=", "?provider=a&provider=b", "?provider=a&x=b", "?name=codex",
		"?provider=.hidden", "?provider=a%2Fb", "?provider=a+b", "?provider=" + strings.Repeat("x", 65),
		"?provider=codex&x=%zz",
	} {
		r := chatRequest("GET", "/api/agents/models"+query, "")
		if w := chatResult(h, r); w.Code != 400 {
			t.Error(r.URL, w.Code)
		}
	}
	for _, file := range []string{"goal.md", "memory/a", "inputs/a", "work/a", "artifacts/.env", "artifacts/sub/a", "artifacts/../a", "artifacts/\\a", "artifacts/" + strings.Repeat("x", 65)} {
		r := chatRequest("GET", "/api/projects/p/file?path="+url.QueryEscape(file), "")
		if w := chatResult(h, r); w.Code != 400 {
			t.Error(file, w.Code)
		}
	}
	for _, tc := range []struct {
		path, kind, body string
		code             int
	}{
		{"projects", "text/plain", "{}", 415}, {"projects", "application/json", "{}{}", 400},
		{"projects/p/chat", "application/json", strings.Repeat("a", jsonLimit+1), 413},
		{"projects/p/chat/queue", "text/plain", "{}", 415},
		{"projects/p/images?name=a", "image/png", strings.Repeat("a", binaryLimit+1), 413},
	} {
		r := chatRequest("POST", "/api/"+tc.path, tc.body)
		r.Header.Set("Content-Type", tc.kind)
		r.ContentLength = -1
		if w := chatResult(h, r); w.Code != tc.code {
			t.Error(tc.path, w.Code)
		}
	}
}

func TestChatOrigin(t *testing.T) {
	h := newChatHandler(testChatHost, nil, defaultAPI)
	for _, method := range []string{"GET", "POST"} {
		for _, key := range []string{"Host", "RemoteAddr", "Origin", "Referer", "Sec-Fetch-Site", "DuplicateOrigin"} {
			r := chatRequest(method, "/api/projects", "{}")
			switch key {
			case "Host":
				r.Host = "attacker.test:8790"
			case "RemoteAddr":
				r.RemoteAddr = "192.0.2.1:123"
			case "Sec-Fetch-Site":
				r.Header.Set(key, "same-site")
			case "DuplicateOrigin":
				r.Header.Add("Origin", "http://example.org")
			default:
				r.Header.Set(key, "http://127.0.0.1:9999")
			}
			if w := chatResult(h, r); w.Code != 403 {
				t.Error(method, key, w.Code)
			}
		}
	}
	for _, path := range []string{"/api/projects/p/attachments", "/api/projects/p/chat/queue"} {
		r := chatRequest("POST", path, "{}")
		r.Header.Del("Origin")
		if w := chatResult(h, r); w.Code != 403 {
			t.Error(path, w.Code)
		}
		r.Header.Set("Origin", "http://127.0.0.1:9999")
		if w := chatResult(h, r); w.Code != 403 {
			t.Error(path, w.Code)
		}
	}
}

func TestChatStatic(t *testing.T) {
	dir := t.TempDir()
	assets := filepath.Join(dir, "assets")
	if err := os.Mkdir(assets, 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"index.html", "assets/app.js", "assets/app.css", "assets/app.js.map", "assets/main.tsx", "secret.js"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(file), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../secret.js", filepath.Join(assets, "link.js")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := newChatHandler(testChatHost, root, defaultAPI)
	for target, want := range map[string]string{"/": "index.html", "/assets/app.js": "assets/app.js", "/assets/app.css": "assets/app.css"} {
		r := chatRequest("GET", target, "")
		r.Header.Del("Origin")
		w := chatResult(h, r)
		if w.Code != 200 || w.Body.String() != want || w.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" {
			t.Error(target, w.Code)
		}
		for _, s := range []string{"default-src 'none'", "frame-ancestors 'none'", "style-src 'self' 'unsafe-inline'", "img-src 'self' data: blob:"} {
			if !strings.Contains(w.Header().Get("Content-Security-Policy"), s) {
				t.Error("missing CSP", s)
			}
		}
	}
	for _, target := range []string{"/index.html", "/assets", "/assets/", "/assets/link.js", "/assets/app.js.map", "/assets/main.tsx", "/assets/../secret.js", "/secret.js", "/chat", "/src/main.tsx", "//example.org/"} {
		if w := chatResult(h, chatRequest("GET", target, "")); w.Code != 404 {
			t.Error(target, w.Code)
		}
	}
}

// Only a browser opening the HTML entry point can arrive from another site.
func TestChatExternalLink(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("chat"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := newChatHandler(testChatHost, root, defaultAPI)
	for _, tc := range []struct {
		name, method, path, mode, dest string
		want                           int
	}{
		{"project", "GET", "/?project=p&session=review", "navigate", "document", 200},
		{"home", "GET", "/", "navigate", "document", 200},
		{"iframe", "GET", "/", "navigate", "iframe", 403},
		{"fetch", "GET", "/", "cors", "empty", 403},
		{"missing-metadata", "GET", "/", "", "", 403},
		{"api", "GET", "/api/projects", "navigate", "document", 403},
		{"file", "GET", "/api/projects/p/attachments", "navigate", "document", 403},
		{"script", "GET", "/assets/app.js", "navigate", "document", 403},
		{"post", "POST", "/", "navigate", "document", 403},
		{"foreign-origin", "GET", "/", "navigate", "document", 403},
		{"foreign-host", "GET", "/", "navigate", "document", 403},
		{"foreign-peer", "GET", "/", "navigate", "document", 403},
		{"duplicate", "GET", "/", "navigate", "document", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := chatRequest(tc.method, tc.path, "")
			r.Header.Del("Origin")
			r.Header.Set("Referer", "https://external.example/")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			if tc.mode != "" {
				r.Header.Set("Sec-Fetch-Mode", tc.mode)
			}
			if tc.dest != "" {
				r.Header.Set("Sec-Fetch-Dest", tc.dest)
			}
			switch tc.name {
			case "foreign-origin":
				r.Header.Set("Origin", "https://external.example")
			case "foreign-host":
				r.Host = "external.example"
			case "foreign-peer":
				r.RemoteAddr = "192.0.2.1:5050"
			case "duplicate":
				r.Header.Add("Sec-Fetch-Dest", "iframe")
			}
			w := chatResult(h, r)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d", w.Code, tc.want)
			}
			if tc.want == 200 && (w.Body.String() != "chat" || w.Header().Get("X-Frame-Options") != "DENY") {
				t.Error("expected standalone chat page")
			}
		})
	}
}
