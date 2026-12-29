package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	pageCSP     = "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'"
	binaryLimit = attachmentLimit
	jsonLimit   = 4 << 20
)

// Match core identifiers, including single-level managed file names.
var chatID = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,63}$`)

func newChatHandler(host string, root *os.Root, base string) http.Handler {
	client := &http.Client{
		Transport:     &http.Transport{DisableCompression: true, IdleConnTimeout: 60 * time.Second}, // no environment proxy
		Timeout:       45 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		serveBuild(w, r, root, "index.html", "text/html; charset=utf-8")
	})
	mux.HandleFunc("GET /assets/{asset}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("asset")
		kind := assetTypes[path.Ext(name)]
		dir, err := root.Lstat("assets")
		if err != nil || !dir.IsDir() || strings.HasPrefix(name, ".") || kind == "" {
			http.NotFound(w, r)
			return
		}
		serveBuild(w, r, root, "assets/"+name, kind)
	})
	for _, pattern := range []string{
		"GET /api/health", "GET /api/agents", "GET /api/projects", "GET /api/chat/sessions",
		"GET /api/agents/models", "GET /api/projects/{id}/runtime/executions",
		"GET /api/projects/{id}/status", "GET /api/projects/{id}/chat/sessions",
		"GET /api/projects/{id}/chat/sessions/{thread}", "GET /api/projects/{id}/threads/{thread}",
		"GET /api/projects/{id}/files", "GET /api/projects/{id}/file", "GET /api/projects/{id}/images/{image}",
		"POST /api/projects", "POST /api/projects/{id}/chat", "POST /api/projects/{id}/chat/queue",
		"POST /api/projects/{id}/questions/{qid}/answer", "POST /api/projects/{id}/images",
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			proxyChat(w, r, base, client)
		})
	}
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" /api/projects/{id}/attachments", func(w http.ResponseWriter, r *http.Request) {
			serveAttachment(w, r, base, client)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if !chatOrigin(r, host) {
			http.Error(w, "forbidden", 403)
			return
		}
		// Reject before ServeMux can clean paths, redirect or treat HEAD as GET.
		p := r.URL.Path
		if r.URL.IsAbs() || r.URL.Host != "" || p != path.Clean(p) || p != r.URL.EscapedPath() ||
			strings.Contains(p, "\\") || (r.Method != "GET" && r.Method != "POST") {
			http.NotFound(w, r)
			return
		}
		if route, ok := strings.CutPrefix(p, "/api/"); ok {
			for part := range strings.SplitSeq(route, "/") {
				if !chatID.MatchString(part) {
					http.NotFound(w, r)
					return
				}
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func chatOrigin(r *http.Request, host string) bool {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(peer).IsLoopback() || r.Host != host {
		return false
	}
	expected := "http://" + host
	origins := r.Header.Values("Origin")
	if (len(origins) > 0 || r.Method == "POST") && (len(origins) != 1 || origins[0] != expected) {
		return false
	}
	// Allow external links to open the Chat page in a top-level document.
	if r.Method == "GET" && r.URL.Path == "/" {
		modes := r.Header.Values("Sec-Fetch-Mode")
		dests := r.Header.Values("Sec-Fetch-Dest")
		if len(modes) == 1 && modes[0] == "navigate" && len(dests) == 1 && dests[0] == "document" {
			return true
		}
	}
	for _, site := range r.Header.Values("Sec-Fetch-Site") {
		if site != "same-origin" && !(site == "none" && r.Method == "GET") {
			return false
		}
	}
	for _, ref := range r.Header.Values("Referer") {
		if !strings.HasPrefix(ref, expected+"/") {
			return false
		}
	}
	return true
}

var assetTypes = map[string]string{
	".js": "text/javascript", ".mjs": "text/javascript", ".css": "text/css", ".woff": "font/woff", ".woff2": "font/woff2",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp",
	".gif": "image/gif", ".svg": "image/svg+xml", ".ico": "image/x-icon",
}

func serveBuild(w http.ResponseWriter, r *http.Request, root *os.Root, name, kind string) {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	f, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Security-Policy", pageCSP)
	w.Header().Set("Content-Type", kind)
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func chatQuery(r *http.Request) bool {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return false
	}
	switch r.Pattern {
	case "GET /api/agents/models":
		return len(q) == 1 && len(q["provider"]) == 1 && chatID.MatchString(q.Get("provider"))
	case "GET /api/projects/{id}/file":
		name, ok := strings.CutPrefix(q.Get("path"), "artifacts/")
		return len(q) == 1 && len(q["path"]) == 1 && ok && chatID.MatchString(name)
	case "POST /api/projects/{id}/images":
		name := q.Get("name")
		return len(q) == 1 && len(q["name"]) == 1 && len(name) > 0 && len(name) <= 255 && name != "." && name != ".." &&
			utf8.ValidString(name) && !strings.ContainsAny(name, "/\\") && strings.IndexFunc(name, unicode.IsControl) < 0
	default:
		return r.URL.RawQuery == ""
	}
}

func proxyChat(w http.ResponseWriter, r *http.Request, base string, client *http.Client) {
	if !chatQuery(r) {
		http.Error(w, "invalid query", 400)
		return
	}
	var body io.Reader
	if r.Method == "POST" {
		limit := int64(jsonLimit)
		if r.Pattern == "POST /api/projects/{id}/images" {
			limit = binaryLimit
		} else if kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || kind != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
			http.Error(w, "expected JSON", 415)
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil {
			http.Error(w, "invalid body", 400)
			return
		}
		if int64(len(data)) > limit {
			http.Error(w, "body too large", 413)
			return
		}
		if r.Pattern == "POST /api/projects" && (!json.Valid(data) || bytes.TrimSpace(data)[0] != '{') {
			http.Error(w, "expected a JSON object", 400)
			return
		}
		body = bytes.NewReader(data)
	}
	// Construct a fresh request. Never inherit cookies, credentials or forwarding headers.
	req, err := http.NewRequestWithContext(r.Context(), r.Method, base+strings.TrimPrefix(r.URL.Path, "/api"), body)
	if err != nil {
		http.Error(w, "invalid target", 400)
		return
	}
	req.URL.RawQuery = r.URL.Query().Encode()
	if key := r.Header.Get("Idempotency-Key"); key != "" && r.Pattern == "POST /api/projects/{id}/chat" {
		req.Header.Set("Idempotency-Key", key)
	}
	for _, key := range []string{"Content-Type", "Accept"} {
		if v := r.Header.Get(key); v != "" {
			req.Header.Set(key, v)
		}
	}
	res, err := client.Do(req)
	if err != nil {
		http.Error(w, "Baton unavailable", 502)
		return
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		http.Error(w, "unexpected redirect", 502)
		return
	}
	for _, key := range []string{"Content-Type", "Content-Length", "ETag", "Retry-After"} {
		if v := res.Header.Get(key); v != "" {
			w.Header().Set(key, v)
		}
	}
	w.WriteHeader(res.StatusCode)
	io.Copy(w, res.Body)
}
