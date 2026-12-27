package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"alwayson/internal/core"
	"alwayson/internal/logbook"
)

func TestLogPruningIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := workspaceAPI(t, t.TempDir())
		s.gate.SetDraining(true)
		s.EnableSystemLogs()
		system := s.systemLogs()
		if system == nil {
			t.Fatal("missing system log")
		}

		// Inspect the stored rows directly so read-time expiry cannot mask a missed tick.
		check := func(want int, dbs ...*sql.DB) {
			t.Helper()
			for _, db := range dbs {
				var n int
				if err := db.QueryRow("SELECT count(*) FROM baton_logs WHERE data->>'kind'='idle'").Scan(&n); err != nil || n != want {
					t.Fatalf("idle logs = %d, want %d: %v", n, want, err)
				}
			}
		}
		tick := func(dbs ...*sql.DB) {
			t.Helper()
			for _, db := range dbs {
				e := logbook.Entry{Kind: "idle", Action: "test", At: time.Now().Add(-30*24*time.Hour + 30*time.Second)}
				write := logbook.Write
				if db == system {
					write = logbook.WriteSystem
				}
				if err := write(db, e); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(59 * time.Second)
			check(1, dbs...)
			time.Sleep(time.Second)
			synctest.Wait()
			check(0, dbs...)
		}
		tick(system) // No project workers exist yet.

		source, err := core.New(t.TempDir(), "imported", "Imported", "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer source.Close()
		data, err := source.Export()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.create(Create{}, data); err != nil {
			t.Fatal(err)
		}
		if _, err := s.create(Create{ID: "new", Title: "New"}, nil); err != nil {
			t.Fatal(err)
		}
		dbs := []*sql.DB{system}
		for _, id := range []string{"imported", "new"} {
			db, err := sql.Open("sqlite3", filepath.Join(s.root, id, ".runtime", "state.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			dbs = append(dbs, db)
		}
		tick(dbs...)
	})
}

func TestLogPruningClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := workspaceAPI(t, t.TempDir())
		s.EnableSystemLogs()
		db := s.systemLogs()
		if db == nil {
			t.Fatal("missing system log")
		}
		db.SetMaxOpenConns(1)
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		// Block pruning on the only connection. Close must be able to take
		// the service lock and cancel the worker before writing the stop log.
		time.Sleep(time.Minute)
		synctest.Wait()
		if db.Stats().WaitCount == 0 {
			t.Fatal("pruner did not request a connection")
		}
		go s.Close()
		synctest.Wait()
		if s.ctx.Err() == nil || s.systemLogs() != nil {
			t.Fatal("shutdown did not cancel and join the pruner")
		}
		conn.Close()
		s.Close()
	})
}

func logCall(t *testing.T, h http.Handler, method, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:4000"
	r.Header.Set("X-Request-ID", "private-header")
	r.Header.Set("Authorization", "private-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if id := w.Header().Get("X-Request-ID"); id == "" || id == "private-header" || w.Code != status {
		t.Fatalf("%s %s: status %d, request ID %q", method, path, w.Code, id)
	}
	return w
}

func logPage(t *testing.T, h http.Handler, path string) logbook.Page {
	t.Helper()
	w := logCall(t, h, "GET", path, "", 200)
	var page logbook.Page
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.Items == nil {
		t.Fatalf("invalid page: %v", err)
	}
	if strings.Contains(w.Body.String(), "private-") {
		t.Fatal("private data in timeline")
	}
	return page
}

func TestLogRoutesLocalOnly(t *testing.T) {
	root := t.TempDir()
	s, err := New(root, &apiHost{infos: apiChatInfos()}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := s.Handler("")
	health := func(enabled bool) {
		t.Helper()
		var flags map[string]any
		w := logCall(t, h, "GET", "/api/health", "", 200)
		if err := json.Unmarshal(w.Body.Bytes(), &flags); err != nil || flags["logs"] != true || flags["system_logs"] != enabled {
			t.Fatal("incorrect log capabilities", flags)
		}
	}
	health(false)
	logCall(t, h, "GET", "/api/logs", "", 503)
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatal("implicit system storage", entries, err)
	}
	s.EnableSystemLogs()
	if info, err := os.Stat(filepath.Join(root, ".runtime")); err != nil || !info.IsDir() {
		t.Fatal("missing independent system directory", err)
	}
	health(true)
	logCall(t, h, "POST", "/api/projects", `{"project_id":"p","title":"private-title"}`, 200)
	for _, path := range []string{"/api/logs", "/api/projects/p/logs"} {
		for _, addr := range []struct{ peer, host string }{
			{"10.0.0.1:123", "localhost"}, {"127.0.0.1:123", "outside.test"},
		} {
			r := httptest.NewRequest("GET", path+"?limit=0", nil)
			r.RemoteAddr, r.Host = addr.peer, addr.host
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 404 || w.Header().Get("X-Request-ID") == "" {
				t.Fatalf("nonlocal request: %s %d", path, w.Code)
			}
		}
		for _, query := range []string{"?after=0&before=3", "?limit=0", "?limit=1&limit=1", "?unknown=private-query", "?limit=%ff%ZZ"} {
			logCall(t, h, "GET", path+query, "", 400)
		}
	}
	before := logPage(t, h, "/api/logs?after=0")
	project := logPage(t, h, "/api/projects/p/logs?project_id=p")
	store, err := s.get("p")
	if err != nil {
		t.Fatal(err)
	}
	want, err := store.Logs(t.Context(), logbook.Query{Limit: 100, ProjectID: "p"})
	if err != nil || project.Next != want.Next || project.Latest != want.Latest || len(project.Items) != len(want.Items) {
		t.Fatal("project endpoint disagrees with store", err)
	}
	for _, e := range project.Items {
		if e.ProjectID != "p" || e.Kind == "http" || e.Kind == "daemon" {
			t.Fatal("unexpected project entry", e)
		}
	}
	after := logPage(t, h, "/api/logs")
	if before.Latest != after.Latest {
		t.Fatal("successful log reads logged themselves")
	}
	var bad, denied int
	for _, e := range before.Items {
		switch e.Status {
		case 400:
			bad++
		case 404:
			denied++
		}
	}
	if bad != 10 || denied != 4 {
		t.Fatal("missing rejected reads", bad, denied)
	}
}

func TestLogRequestMetadata(t *testing.T) {
	s, err := New(t.TempDir(), &apiHost{infos: apiChatInfos()}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.gate.SetDraining(true)
	s.EnableSystemLogs()
	h := s.Handler("")
	logCall(t, h, "POST", "/api/projects", `{"project_id":"p","title":"private-project"}`, 200)
	const project = "/api/projects/p"
	const event = `{"thread_id":"main","source_event_id":"private-key","type":"private-type","payload":{"text":"private-message"}}`
	first := logCall(t, h, "POST", project+"/events?token=private-query", event, 200)
	second := logCall(t, h, "POST", project+"/events", event, 200)
	var stored core.Entry
	if err := json.Unmarshal(first.Body.Bytes(), &stored); err != nil || stored.ID == "" {
		t.Fatal("missing event", err)
	}
	a, b := first.Header().Get("X-Request-ID"), second.Header().Get("X-Request-ID")
	matches := logPage(t, h, "/api/logs?event_id="+stored.ID).Items
	if a == b || len(matches) != 2 || matches[0].RequestID != a || matches[1].RequestID != b {
		t.Fatal("missing replay", matches)
	}
	for _, e := range matches {
		if e.Route != "/api/projects/{id}/events" || e.Method != "POST" || e.ProjectID != "p" || e.ThreadID != "main" ||
			e.Status != 200 || e.Kind != "http" || e.Level != "info" || e.DurationMS < 0 {
			t.Fatal("incorrect request metadata", e)
		}
	}
	task := logCall(t, h, "POST", project+"/tasks", `{"task_id":"job","title":"private-title"}`, 200)
	rows := logPage(t, h, "/api/logs?request_id="+task.Header().Get("X-Request-ID")).Items
	if len(rows) != 1 || rows[0].TaskID != "job" || rows[0].ProjectID != "p" {
		t.Fatal("task not linked", rows)
	}
	logCall(t, h, "GET", project+"/events/"+stored.ID, "", 200)
	logCall(t, h, "GET", project+"/events/private-id", "", 404)
	logCall(t, h, "GET", project+"/threads/private-empty", "", 200)
	logCall(t, h, "POST", project+"/images?name=private-file", "private-image", 400)
	logCall(t, h, "DELETE", "/api/health", "", 405)
	logCall(t, h, "GET", project+"/memories/private-name", "", 404)
	logCall(t, h, "GET", "/api/projects/private-project/status", "", 404)
	logCall(t, h, "POST", project+"/events", `{"private-field":"private-value"}`, 400)
	logCall(t, h, "POST", project+"/events", strings.Replace(event, "private-message", "private-conflict", 1), 409)
	logCall(t, h, "private-method", "/api/private-path", "", 404)
	logCall(t, h, "GET", "/api/health", "", 200)
	page := logPage(t, h, "/api/logs")
	for _, e := range page.Items {
		if e.Status >= 400 && (e.Level != "warn" || e.Reason == "") {
			t.Fatal("unclassified failure", e)
		}
	}
	if n := len(page.Items); n < 2 || page.Items[n-2].Method != "OTHER" || page.Items[n-1].Route != "/api/health" {
		t.Fatal("missing unknown route or health check")
	}
}

func TestLogWriteFailureDoesNotChangeResponse(t *testing.T) {
	s, err := New(t.TempDir(), &apiHost{}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.EnableSystemLogs()
	db := s.systemLogs()
	if db == nil || db.Close() != nil {
		t.Fatal("expected open system log")
	}
	var audit bytes.Buffer
	old := log.Writer()
	log.SetOutput(&audit)
	defer log.SetOutput(old)
	s.pruneLogs()
	if !strings.HasSuffix(audit.String(), "Baton: log pruning failed\n") {
		t.Fatal("expected sanitized pruning warning")
	}
	h := s.Handler("")
	for range 3 {
		logCall(t, h, "GET", "/api/health", "", 200)
	}
	logCall(t, h, "GET", "/api/logs", "", 503)
	if strings.Count(audit.String(), "system log write failed") != 1 || strings.Contains(audit.String(), "sql:") || strings.Contains(audit.String(), s.root) {
		t.Fatal("expected one sanitized write warning")
	}
}

func TestLogTypedRun(t *testing.T) {
	w := &logResponse{ResponseWriter: httptest.NewRecorder()}
	write(w, core.Run{ID: "run-1", EventID: "ev-2", TaskID: "job", Session: "private-session", Error: "private-error",
		ShellResult: core.ShellResult{Stdout: "private-output"}}, nil)
	raw, err := json.Marshal(w.entry)
	if err != nil || strings.Contains(string(raw), "private-") || w.entry.RunID != "run-1" || w.entry.EventID != "ev-2" || w.entry.TaskID != "job" {
		t.Fatal("invalid run metadata", err)
	}
}

func TestLogHandlerAborted(t *testing.T) {
	s, err := New(t.TempDir(), &apiHost{}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.EnableSystemLogs()
	handler := s.LogRequests(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("private-body") }))
	func() {
		defer func() {
			if recover() != http.ErrAbortHandler {
				t.Fatal("expected sanitized HTTP abort")
			}
		}()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/private-path", nil))
	}()
	rows := logPage(t, s.Handler(""), "/api/logs?reason=panic").Items
	if len(rows) != 1 || rows[0].Level != "error" || rows[0].RequestID == "" || rows[0].Status != 0 {
		t.Fatal("missing failed request or fabricated response", rows)
	}
}

func TestLogWriteLimits(t *testing.T) {
	entry := logbook.Entry{Kind: "http", Action: "request", ProjectID: "demo"}
	check := func(t *testing.T, db *sql.DB, limit int64, write func() error) {
		t.Helper()
		if _, err := db.Exec("DELETE FROM baton_logs; UPDATE baton_log_usage SET bytes=0"); err != nil {
			t.Fatal(err)
		}
		if err := write(); err != nil {
			t.Fatal(err)
		}
		// Equal-sized entries reach the limit on the second write, then
		// displace only the oldest entry on the third.
		if _, err := db.Exec("UPDATE baton_log_usage SET bytes=?-bytes", limit); err != nil {
			t.Fatal(err)
		}
		var oldest int64
		for extra := range 2 {
			if err := write(); err != nil {
				t.Fatal(err)
			}
			var used, first int64
			var count int
			err := db.QueryRow(`SELECT bytes, count(*), min(seq) FROM baton_logs, baton_log_usage`).Scan(&used, &count, &first)
			if extra == 0 {
				oldest = first
			}
			if err != nil || used != limit || count != 2 || first != oldest+int64(extra) {
				t.Fatalf("write %d: used %d, count %d, first %d: %v", extra+2, used, count, first, err)
			}
		}
	}
	t.Run("system", func(t *testing.T) {
		db, err := logbook.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var s Service
		check(t, db, 5<<30, func() error {
			s.writeLog(db, entry)
			return nil
		})
	})
	t.Run("project", func(t *testing.T) {
		dir := t.TempDir()
		p, err := core.New(dir, "demo", "Demo", "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		db, err := sql.Open("sqlite3", filepath.Join(dir, ".runtime", "state.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		check(t, db, 1<<30, func() error { return p.RecordLog(entry) })
		check(t, db, 1<<30, func() error {
			tx, err := db.Begin()
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if err := logbook.Append(tx, entry); err != nil {
				return err
			}
			return tx.Commit()
		})
	})
}
