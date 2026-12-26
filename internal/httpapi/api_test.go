package httpapi

import (
	"alwayson/internal/agent"
	"alwayson/internal/core"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func serve(t *testing.T, root string) (string, func()) {
	t.Helper()
	s, err := New(root, agent.Demo{}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s.Handler(""))
	return server.URL, func() { server.Close(); s.Close() }
}
func req(t *testing.T, method, url string, body any, want int) []byte {
	t.Helper()
	b, ok := body.([]byte)
	if !ok && body != nil {
		var err error
		b, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	r, e := http.NewRequest(method, url, bytes.NewReader(b))
	if e != nil {
		t.Fatal(e)
	}
	r.Header.Set("Content-Type", "application/json")
	res, e := http.DefaultClient.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	raw, e := io.ReadAll(res.Body)
	if e != nil {
		t.Fatal(e)
	}
	if res.StatusCode != want {
		t.Fatalf("%s %s got %d want %d: %s", method, url, res.StatusCode, want, raw)
	}
	return raw
}
func read[T any](t *testing.T, url string) T {
	t.Helper()
	var v T
	if e := json.Unmarshal(req(t, "GET", url, nil, 200), &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func idle(t *testing.T, base string, count int) {
	t.Helper()
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		st := read[core.Status](t, base+"/status")
		if st.Failed > 0 {
			t.Fatal(read[[]core.Run](t, base+"/runs"))
		}
		if st.Pending == 0 && st.Owner == "" {
			m := read[[]core.Message](t, base+"/outbox")
			if len(m) == count && (count == 0 || m[0].State == "delivered") {
				return
			}
		}
	}
	t.Fatal("worker failed to settle")
}
func TestQuoteHTTPTransfer(t *testing.T) {
	root := t.TempDir()
	url, closeFirst := serve(t, root)
	base := url + "/api/projects/prj-quote"
	var zip []byte
	var q core.Question
	func() {
		defer closeFirst()
		req(t, "POST", url+"/api/projects", Create{ID: "prj-quote", Title: "T42", Goal: "收到后按用户口径更新表格", Timezone: "Asia/Shanghai"}, 200)
		req(t, "POST", url+"/api/projects", Create{ID: "other", Title: "independent"}, 200)
		req(t, "POST", url+"/api/projects", Create{ID: "../evil", Title: "no"}, 400)
		req(t, "POST", base+"/events", map[string]any{"thread_id": "quote-42", "source_event_id": "start", "type": "demo.watch", "payload": map[string]any{}}, 200)
		idle(t, base, 0)
		raw, e := os.ReadFile("../../docs/design/tests/mail-event.json")
		if e != nil {
			t.Fatal(e)
		}
		req(t, "POST", base+"/events", raw, 200)
		idle(t, base, 1)
		qs := read[[]core.Question](t, base+"/questions")
		if len(qs) != 1 || qs[0].State != "open" {
			t.Fatal(qs)
		}
		q = qs[0]
		timers := read[[]core.Timer](t, base+"/timers")
		if len(timers) != 1 || timers[0].State != "cancelled" {
			t.Fatal(timers)
		}
		req(t, "POST", base+"/pause", nil, 200)
		zip = req(t, "POST", base+"/export", nil, 200)
		if len(read[[]core.Entry](t, url+"/api/projects/other/events")) != 0 {
			t.Fatal("project data leaked")
		}
	}()
	url, closeSecond := serve(t, t.TempDir())
	defer closeSecond()
	base = url + "/api/projects/prj-quote"
	req(t, "POST", url+"/api/imports", zip, 200)
	if read[core.Status](t, base+"/status").Status != "frozen" {
		t.Fatal("copy active")
	}
	req(t, "POST", base+"/activate", map[string]bool{"source_stopped": false}, 400)
	req(t, "POST", base+"/activate", map[string]bool{"source_stopped": true}, 200)
	answer := core.Answer{QuestionID: q.ID, Rev: 1, Choices: []core.Choice{{ID: "basis", Selected: []string{"goods"}}}}
	submit := base + "/questions/" + q.ID + "/answer"
	req(t, "POST", submit, core.Answer{QuestionID: q.ID, Rev: 1, Choices: []core.Choice{}}, 400)
	r := req(t, "POST", submit, answer, 200)
	if !bytes.Equal(r, req(t, "POST", submit, answer, 200)) {
		t.Fatal("receipt changed")
	}
	idle(t, base, 2)
	var receipt core.Receipt
	if e := json.Unmarshal(r, &receipt); e != nil {
		t.Fatal(e)
	}
	got := read[struct {
		Content string `json:"content"`
	}](t, base+"/file?path=artifacts/comparison.csv")
	want, e := os.ReadFile("../../docs/design/tests/expected.csv")
	if e != nil {
		t.Fatal(e)
	}
	if got.Content != strings.ReplaceAll(string(want), "ans-17", receipt.ID) {
		t.Fatalf("unexpected CSV %q", got.Content)
	}
	if runs := read[[]core.Run](t, base+"/runs"); len(runs) != 3 {
		t.Fatal(runs)
	}
}
func TestControlHTTP(t *testing.T) {
	root := t.TempDir()
	url, stop := serve(t, root)
	defer stop()
	base := url + "/api/projects/test"
	req(t, "POST", url+"/api/projects", Create{ID: "test", Title: "Control"}, 200)
	req(t, "POST", base+"/pause", nil, 200)
	if read[core.Status](t, base+"/status").Status != "paused" {
		t.Fatal("pause")
	}
	req(t, "PATCH", base+"/memories/note.md", map[string]any{"expected_revision": 1, "content": "ok"}, 200)
	req(t, "DELETE", base+"/memories/note.md?expected_revision=2", nil, 200)
	req(t, "POST", base+"/timers", map[string]any{"thread_id": "t", "key": "later", "due_at": time.Now().Add(time.Hour), "instruction": "test"}, 200)
	req(t, "DELETE", base+"/timers/later?version=1", nil, 200)
	req(t, "POST", base+"/events", map[string]any{"type": "question.answered", "thread_id": "t", "payload": map[string]any{}, "source_event_id": "rogue"}, 400)
	req(t, "POST", base+"/events", map[string]any{"thread_id": "t", "payload": map[string]string{"text": "queued"}, "source_event_id": "new"}, 200)
	if read[core.Status](t, base+"/status").Pending != 1 {
		t.Fatal("lost input")
	}
	req(t, "POST", base+"/resume", nil, 200)
	idle(t, base, 1)
}

func TestAPIOnly(t *testing.T) {
	s, err := New(t.TempDir(), agent.Demo{}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	for _, name := range []string{"index.html", "app.js"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("disabled"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, legacy := range []string{"", dir} {
		h := s.Handler(legacy)
		for path, want := range map[string]int{"/": 404, "/index.html": 404, "/app.js": 404, "/assets/app.js": 404, "/api/health": 200, "/api/projects": 200} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			if w.Code != want {
				t.Errorf("legacy=%q GET %s: got %d, want %d", legacy, path, w.Code, want)
			}
		}
	}
}

func TestLongWorkHTTP(t *testing.T) {
	s, err := New(t.TempDir(), agent.Demo{}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	server := httptest.NewServer(s.Handler(""))
	defer server.Close()
	url := server.URL + "/api/projects"
	req(t, "POST", url, Create{ID: "plans", Title: "跨轮"}, 200)
	base := url + "/plans"
	spec := core.WorkSpec{ID: "plan", Thread: "goal", Goal: "report", MaxSteps: 3, Contains: "DEMO_COMPLETE", Output: "artifacts/report.md"}
	req(t, "POST", base+"/work", spec, 200)
	idle(t, base, 1)
	req(t, "POST", base+"/work", spec, 200)
	items := read[[]core.Work](t, base+"/work")
	if len(items) != 1 || items[0].State != "completed" || items[0].Version != 2 {
		t.Fatal(items)
	}
}
