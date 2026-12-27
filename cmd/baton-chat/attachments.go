package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	attachmentLimit = 8 << 20
	attachmentPart  = 2 << 20
	attachmentChunk = attachmentPart / 4 * 3 // raw bytes per unpadded Base64 part
)

var (
	attachmentSuffix = regexp.MustCompile(`^\.[A-Za-z0-9]{1,8}$`)
	attachmentToken  = regexp.MustCompile(`^([tb])([0-9]{1,7})-([A-Za-z0-9_-]{43})[A-Za-z0-9_-]{12}$`)
)

type attachment struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Bytes    int      `json:"bytes"`
	Paths    []string `json:"paths"`
	Encoding string   `json:"encoding"`
}

func validAttachmentName(name string) bool {
	trimmed := strings.TrimSpace(name)
	return trimmed != "" && trimmed != "." && trimmed != ".." && len(name) <= 255 &&
		utf8.ValidString(name) && !strings.ContainsAny(name, "/\\:\u2028\u2029") &&
		strings.IndexFunc(name, unicode.IsControl) < 0
}

func attachmentKind(name string, data []byte) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".pdf", ".bin", ".zip", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".docx", ".xlsx", ".pptx":
		return "b"
	}
	if len(data) > attachmentPart || !utf8.Valid(data) || bytes.HasPrefix(data, []byte("%PDF-")) {
		return "b"
	}
	for _, c := range string(data) {
		if unicode.IsControl(c) && c != '\n' && c != '\r' && c != '\t' {
			return "b"
		}
	}
	// The upstream PUT also limits the JSON envelope to 4 MiB.
	quoted, _ := json.Marshal(string(data))
	if len(quoted) > (4<<20)-128 {
		return "b"
	}
	return "t"
}

func attachmentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// The token carries the encoding, original size and SHA-256. Its last 12
// characters check the project and name before any read. Only the full scoped
// digest and a restricted suffix enter the managed filename.
func describeAttachment(project, name, kind string, size int, hash string) attachment {
	header := kind + strconv.Itoa(size) + "-" + hash
	key := attachmentHash([]byte(project + "\x00" + name + "\x00" + header))
	a := attachment{ID: header + key[:12], Name: name, Bytes: size, Encoding: "utf8"}
	ext := strings.ToLower(path.Ext(name))
	if !attachmentSuffix.MatchString(ext) {
		ext = ".txt"
		if kind == "b" {
			ext = ".bin"
		}
	}
	stem := "inputs/chat-" + key + ext
	if kind == "t" {
		a.Paths = []string{stem}
		return a
	}
	a.Encoding = "base64"
	// Each part starts on a Base64 quartet boundary, so either concatenating
	// before decoding or decoding the ordered parts independently works.
	for offset := 0; offset < max(1, size); offset += attachmentChunk {
		a.Paths = append(a.Paths, stem+"."+strconv.Itoa(len(a.Paths)+1)+".b64")
	}
	return a
}

type attachmentStore struct {
	ctx    context.Context
	base   string
	client *http.Client
}

// Return only an HTTP status on failure. Upstream errors may contain private text.
func (s attachmentStore) call(method, endpoint string, body io.Reader, out any) int {
	req, err := http.NewRequestWithContext(s.ctx, method, s.base+endpoint, body)
	if err != nil {
		return http.StatusBadGateway
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return http.StatusBadGateway
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 && resp.StatusCode <= 599 {
		return resp.StatusCode
	}
	if resp.StatusCode != http.StatusOK {
		return http.StatusBadGateway
	}
	if out != nil {
		// A JSON-escaped file can be larger than its stored UTF-8 bytes.
		data, err := io.ReadAll(io.LimitReader(resp.Body, 6*attachmentPart+4096))
		if err != nil || json.Unmarshal(data, out) != nil {
			return http.StatusBadGateway
		}
	}
	return 0
}

func (s attachmentStore) read(p string) (string, int) {
	var result struct {
		Content *string
		File    struct{ Path string }
	}
	if code := s.call("GET", "/file?path="+url.QueryEscape(p), nil, &result); code != 0 {
		return "", code
	}
	if result.Content == nil || len(*result.Content) > attachmentPart || (result.File.Path != "" && result.File.Path != p) {
		return "", http.StatusBadGateway
	}
	return *result.Content, 0
}

func (s attachmentStore) save(a attachment, data []byte) int {
	// A claim can leave the revision unchanged. New daemons also verify
	// if_idle inside the PUT transaction. Preflight older hosts before each part.
	var status struct{ Revision int64 }
	if code := s.call("GET", "/status", nil, &status); code != 0 {
		return code
	}
	var files []struct{ Path string }
	if code := s.call("GET", "/files", nil, &files); code != 0 {
		return code
	}
	if status.Revision < 1 || files == nil {
		return http.StatusBadGateway
	}
	exists := make(map[string]bool, len(files))
	for _, f := range files {
		if f.Path == "" {
			return http.StatusBadGateway
		}
		exists[f.Path] = true
	}
	part := func(i int) string {
		if a.Encoding == "utf8" {
			return string(data)
		}
		start := i * attachmentChunk
		return base64.StdEncoding.EncodeToString(data[start:min(start+attachmentChunk, len(data))])
	}
	// Check every existing part before creating any missing ones. A retry
	// after a partial upload can safely reuse the identical parts.
	for i, p := range a.Paths {
		if exists[p] {
			old, code := s.read(p)
			if code != 0 {
				return code
			}
			if old != part(i) {
				return http.StatusConflict
			}
		}
	}
	for i, p := range a.Paths {
		if exists[p] {
			continue
		}
		body, _ := json.Marshal(map[string]any{"content": part(i), "expected_revision": status.Revision})
		var fresh struct {
			Revision int64
			Owner    string
		}
		if code := s.call("GET", "/status", nil, &fresh); code != 0 {
			return code
		}
		if fresh.Owner != "" || fresh.Revision != status.Revision {
			return http.StatusConflict
		}
		if code := s.call("PUT", "/file?if_idle=1&path="+url.QueryEscape(p), bytes.NewReader(body), nil); code != 0 {
			return code
		}
		status.Revision++
	}
	return 0
}

func (s attachmentStore) download(project, name, id string) ([]byte, int) {
	match := attachmentToken.FindStringSubmatch(id)
	if match == nil {
		return nil, http.StatusBadRequest
	}
	size, _ := strconv.Atoi(match[2])
	if size > attachmentLimit || (match[1] == "t" && size > attachmentPart) {
		return nil, http.StatusBadRequest
	}
	a := describeAttachment(project, name, match[1], size, match[3])
	if id != a.ID {
		return nil, http.StatusNotFound
	}
	data := make([]byte, 0, size)
	for _, p := range a.Paths {
		part, code := s.read(p)
		if code != 0 {
			return nil, code
		}
		if a.Encoding == "utf8" {
			data = append(data, part...)
			continue
		}
		start := len(data)
		n := min(attachmentChunk, size-start)
		if len(part) != base64.StdEncoding.EncodedLen(n) {
			return nil, http.StatusConflict
		}
		var err error
		data, err = base64.StdEncoding.Strict().AppendDecode(data, []byte(part))
		if err != nil || len(data)-start != n {
			return nil, http.StatusConflict
		}
	}
	if len(data) != size || attachmentHash(data) != match[3] {
		return nil, http.StatusConflict
	}
	return data, 0
}

func serveAttachment(w http.ResponseWriter, r *http.Request, upstream string, client *http.Client) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	fail := func(code int) {
		msg := http.StatusText(code)
		if msg == "" {
			msg = "附件请求失败"
		}
		if code == http.StatusConflict {
			msg = "项目正在执行任务或附件版本有变化，请等项目空闲后重试"
		}
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}
	if r.Method != "POST" && r.Method != "GET" {
		w.Header().Set("Allow", "GET, POST")
		fail(http.StatusMethodNotAllowed)
		return
	}
	project := r.PathValue("id")
	q, err := url.ParseQuery(r.URL.RawQuery)
	name := q.Get("name")
	if err != nil || !chatID.MatchString(project) || len(q["name"]) != 1 || !validAttachmentName(name) {
		fail(http.StatusBadRequest)
		return
	}
	store := attachmentStore{r.Context(), upstream + "/projects/" + project, client}
	switch r.Method {
	case "POST":
		if len(q) != 1 {
			fail(http.StatusBadRequest)
			return
		}
		if r.ContentLength > attachmentLimit {
			fail(http.StatusRequestEntityTooLarge)
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, attachmentLimit+1))
		if len(data) > attachmentLimit {
			fail(http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil {
			fail(http.StatusBadRequest)
			return
		}
		a := describeAttachment(project, name, attachmentKind(name, data), len(data), attachmentHash(data))
		if code := store.save(a, data); code != 0 {
			fail(code)
			return
		}
		json.NewEncoder(w).Encode(a)
	case "GET":
		if len(q) != 2 || len(q["id"]) != 1 {
			fail(http.StatusBadRequest)
			return
		}
		data, code := store.download(project, name, q.Get("id"))
		if code != 0 {
			fail(code)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Write(data)
	}
}
