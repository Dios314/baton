package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Exercise the HTTP contract entirely in memory. Any unexpected operation,
// including overwriting an existing input, fails the test.
type attachmentBackend struct {
	t          *testing.T
	files      map[string]string
	revision   int
	calls      int
	conflictAt int
	owner      string
}

func newAttachmentBackend(t *testing.T) *attachmentBackend {
	return &attachmentBackend{t: t, files: map[string]string{"goal.md": "secret"}, revision: 7}
}

func (b *attachmentBackend) RoundTrip(r *http.Request) (*http.Response, error) {
	b.calls++
	w := httptest.NewRecorder()
	enc := json.NewEncoder(w)
	const prefix = "/cli/api/projects/demo/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		b.t.Fatalf("unexpected project %q", r.URL.Path)
	}
	p := r.URL.Query().Get("path")
	if strings.HasSuffix(r.URL.Path, "/file") && !regexp.MustCompile(`^inputs/[A-Za-z0-9_-][A-Za-z0-9_.-]{0,63}$`).MatchString(p) {
		b.t.Fatalf("unsafe path %q", p)
	}
	switch r.Method + " " + strings.TrimPrefix(r.URL.Path, prefix) {
	case "GET status":
		enc.Encode(map[string]any{"revision": b.revision, "owner": b.owner})
	case "GET files":
		var docs []map[string]string
		for k := range b.files {
			docs = append(docs, map[string]string{"path": k})
		}
		enc.Encode(docs)
	case "GET file":
		if content, ok := b.files[p]; ok {
			enc.Encode(map[string]any{"file": map[string]string{"path": p}, "content": content})
		} else {
			http.Error(w, "secret", 404)
		}
	case "PUT file":
		if r.URL.Query().Get("if_idle") != "1" || b.owner != "" {
			b.t.Fatal("missing idle guard")
		}
		defer r.Body.Close()
		var put struct {
			Content  string `json:"content"`
			Revision int    `json:"expected_revision"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&put); err != nil || len(put.Content) > 2<<20 || put.Revision != b.revision {
			b.t.Fatalf("invalid PUT at revision %d, got %d, %v", b.revision, put.Revision, err)
		}
		if _, exists := b.files[p]; exists {
			b.t.Fatalf("overwriting %s", p)
		}
		if b.revision == b.conflictAt {
			b.revision++
			http.Error(w, "secret", 409)
			break
		}
		b.files[p] = put.Content
		b.revision++
		enc.Encode(map[string]bool{"ok": true})
	default:
		b.t.Fatalf("unexpected request %v", r.URL)
	}
	return w.Result(), nil
}

func (b *attachmentBackend) request(method, project, query string, data []byte, want int) *httptest.ResponseRecorder {
	b.t.Helper()
	r := httptest.NewRequest(method, "/api/projects/"+project+"/attachments?"+query, bytes.NewReader(data))
	r.SetPathValue("id", project)
	w := httptest.NewRecorder()
	serveAttachment(w, r, "http://localhost/cli/api", &http.Client{Transport: b})
	if w.Code != want {
		b.t.Fatalf("%s returned %d, want %d", method, w.Code, want)
	}
	if want >= 400 {
		var result map[string]string
		if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result) != 1 || result["error"] == "" || strings.Contains(w.Body.String(), "secret") {
			b.t.Fatal("invalid or leaking error")
		}
	}
	return w
}

func (b *attachmentBackend) upload(name string, data []byte) attachment {
	b.t.Helper()
	w := b.request("POST", "demo", "name="+url.QueryEscape(name), data, 200)
	var a attachment
	if json.Unmarshal(w.Body.Bytes(), &a) != nil || a.Name != name || a.Bytes != len(data) || len(a.Paths) == 0 || !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(a.ID) {
		b.t.Fatal("invalid metadata")
	}
	return a
}

func TestAttachmentRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, encoding string
		data           []byte
		parts          int
	}{
		{"项目 notes + 1.md", "utf8", []byte("你好\n<&>\t\r\n"), 1},
		{"empty.txt", "utf8", nil, 1},
		{"plain.md", "utf8", bytes.Repeat([]byte("a"), 2<<20), 1},
		{"中文.PDF", "base64", []byte("%PDF-1.7"), 1},
		{"exact.bin", "base64", bytes.Repeat([]byte{1, 2, 3}, 1<<19), 1},
		{"data.txt", "base64", []byte{'a', 0, 'b'}, 1},
		{"large.txt", "base64", bytes.Repeat([]byte("x"), (2<<20)+1), 2},
		{"边界.abcdefgh", "base64", bytes.Repeat([]byte{0xff, 0, 1, 2}, 2<<20), 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newAttachmentBackend(t)
			a := b.upload(tc.name, tc.data)
			if a.Encoding != tc.encoding || len(a.Paths) != tc.parts {
				t.Fatalf("metadata %+v", a)
			}
			var raw []byte
			for _, p := range a.Paths {
				part, ok := b.files[p]
				if !ok {
					t.Fatalf("missing %s", p)
				}
				if tc.encoding == "base64" {
					chunk, err := base64.StdEncoding.DecodeString(part)
					if err != nil {
						t.Fatal(err)
					}
					raw = append(raw, chunk...)
				} else {
					raw = append(raw, part...)
				}
			}
			if !bytes.Equal(raw, tc.data) {
				t.Fatal("managed files differ from input")
			}
			w := b.request("GET", "demo", "name="+url.QueryEscape(tc.name)+"&id="+a.ID, nil, 200)
			h := w.Header()
			mode, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
			if err != nil || mode != "attachment" || params["filename"] != tc.name || h.Get("Content-Type") != "application/octet-stream" || h.Get("Cache-Control") != "no-store" || h.Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(tc.data, w.Body.Bytes()) {
				t.Fatal("invalid download or headers")
			}
		})
	}
}

func TestAttachmentRetryAndDamage(t *testing.T) {
	b := newAttachmentBackend(t)
	data := bytes.Repeat([]byte{0, 255}, 1<<20)
	b.conflictAt = b.revision + 1
	b.request("POST", "demo", "name=test.bin", data, 409)
	if len(b.files) != 2 {
		t.Fatal("expected just the first part")
	}
	a := b.upload("test.bin", data)
	rev := b.revision
	if again := b.upload("test.bin", data); !reflect.DeepEqual(a, again) || b.revision != rev {
		t.Fatal("retry was not idempotent")
	}
	q := "name=test.bin&id=" + a.ID
	last := a.Paths[1]
	old := b.files[last]
	for _, corrupt := range []string{"B" + old[1:], "!" + old[1:], old[4:]} {
		b.files[last] = corrupt
		b.request("GET", "demo", q, nil, 409)
	}
	delete(b.files, a.Paths[0])
	b.request("GET", "demo", q, nil, 404)
	b.request("POST", "demo", "name=test.bin", data, 409)
	if b.revision != rev {
		t.Fatal("wrote before checking other parts")
	}
}

func TestAttachmentBusyProject(t *testing.T) {
	b := newAttachmentBackend(t)
	b.owner = "running"
	b.request("POST", "demo", "name=notes.txt", []byte("data"), 409)
	if b.revision != 7 {
		t.Fatal("changed project during a run")
	}
	b.owner = ""
	b.upload("notes.txt", []byte("data"))
}

func TestAttachmentIsolation(t *testing.T) {
	b := newAttachmentBackend(t)
	a := b.upload("a.md", []byte("secret"))
	for _, other := range []attachment{b.upload("a.txt", []byte("secret")), b.upload("a.md", []byte("change"))} {
		if other.ID == a.ID || other.Paths[0] == a.Paths[0] {
			t.Fatal("name or content collision")
		}
	}
	b.files[a.Paths[0]] = "SECRET"
	b.request("GET", "demo", "name=a.md&id="+a.ID, nil, 409)
	b.request("POST", "demo", "name=a.md", []byte("secret"), 409)
	before := b.calls
	b.request("GET", "another", "name=a.md&id="+a.ID, nil, 404)
	b.request("GET", "demo", "name=b.md&id="+a.ID, nil, 404)
	b.request("GET", "demo", "name=a.md&id=../../goal.md", nil, 400)
	b.request("GET", "demo", "name=a.md&id="+a.ID+"&path=goal.md", nil, 400)
	b.request("GET", "demo", "name=a.md&id="+a.ID+"&id="+a.ID, nil, 400)
	b.request("DELETE", "demo", "", nil, 405)
	b.request("POST", "../another", "name=a.md", nil, 400)
	for _, name := range []string{"", ".", "..", "  ", "../a", "a\\b", "a\x00b", "a\r\nX", "a\u0085", "\xff"} {
		b.request("POST", "demo", "name="+url.QueryEscape(name), nil, 400)
	}
	oversized := make([]byte, (8<<20)+1)
	b.request("POST", "demo", "name=file.bin", oversized, 413)
	r := httptest.NewRequest("POST", "/api/projects/demo/attachments?name=file.bin", bytes.NewReader(oversized))
	r.SetPathValue("id", "demo")
	r.ContentLength = -1
	w := httptest.NewRecorder()
	serveAttachment(w, r, "http://localhost/api", &http.Client{Transport: b})
	if w.Code != 413 {
		t.Fatalf("unbounded stream returned %d", w.Code)
	}
	if b.calls != before {
		t.Fatal("unauthorized or oversized request reached project")
	}
}
