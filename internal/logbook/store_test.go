package logbook

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err = db.Exec("PRAGMA user_version=17"); err != nil {
		t.Fatal(err)
	}
	if err = Init(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func readPage(t *testing.T, db *sql.DB, q Query) Page {
	t.Helper()
	p, err := Read(t.Context(), db, q)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEntryRoundTrip(t *testing.T) {
	db := testDB(t)
	exit := 0
	e := Entry{Seq: 99, At: time.Now().Truncate(time.Second).Add(123456789 * time.Nanosecond).In(time.FixedZone("test", 8*3600)),
		Level: "warn", Kind: "wakeup_receipt", Action: "claim", ProjectID: "project", ObjectID: "object", ThreadID: "main",
		EventID: "ev-1", RunID: "run-1", TaskID: "task-1", WakeupID: "wait-1", ReceiptID: "wr-1", QuestionID: "q-1",
		ScriptID: "check", TimerID: "morning", WorkID: "work-1", RequestID: "req-1", EventType: "task.pick",
		State: "waiting_human", Previous: "running", Reason: "condition_met", Agent: "codex", Model: "vendor/model-no-meta",
		Effort: "high", Phase: "verify", Outcome: "repaired_waiting_retry", Attempt: 2, Revision: 123,
		DueMS: 12345, DurationMS: 33, ExitCode: &exit, Tokens: 99, Method: "PATCH", Route: "/api/projects/{id}/tasks/{task}", Status: 200}
	pattern := e.Route
	e.Route = "PATCH " + pattern
	if err := Write(db, e); err != nil {
		t.Fatal(err)
	}
	var matched int
	if err := db.QueryRow("SELECT count(*) FROM baton_logs WHERE json_valid(data) AND data->>'task_id'=? AND data->>'reason'=? AND data->>'exit_code'=0 AND data->>'seq' IS NULL", e.TaskID, e.Reason).Scan(&matched); err != nil || matched != 1 {
		t.Fatalf("stored JSON lookup: %d %v", matched, err)
	}
	e.Route = pattern
	e.Seq = 1
	e.At = e.At.UTC()
	p := readPage(t, db, Query{})
	if !reflect.DeepEqual(p.Items, []Entry{e}) {
		t.Fatalf("got %+v, want %+v", p.Items, e)
	}
}

func TestEntrySanitization(t *testing.T) {
	db := testDB(t)
	start := time.Now()
	e := Entry{Level: "notice", Kind: "bad\nkind", Action: "/tmp/secret", EventType: "script output", ObjectID: "sk-proj-testcredential000", ThreadID: "a\x00b",
		RunID: strings.Repeat("x", 500), Model: "/home/private", ProjectID: "a/b", State: "\x1b[0m", Reason: "private",
		Agent: "a\tb", Outcome: "secret=value", Method: "POST\r", Route: "/api/projects/secret/tasks/{task}", Status: 10000}
	if err := Write(db, e); err != nil {
		t.Fatal(err)
	}
	got := readPage(t, db, Query{}).Items[0]
	if got.At.Before(start) || got.At.Location() != time.UTC {
		t.Fatalf("bad timestamp %v", got.At)
	}
	want := Entry{Seq: 1, At: got.At, Level: "info", Kind: "unknown", Action: "unknown"}
	if got != want {
		t.Fatalf("unexpected metadata %+v", got)
	}
	for _, route := range []string{"/api/health?secret=123", "/logs\n", "/projects/{id}/events/private", "/home/user/{id}", "/api/projects/{id}/files/../../key"} {
		if validRoute(route) {
			t.Errorf("accepted %q", route)
		}
	}
	for _, route := range []string{"/api/health", "/projects/{id}/events/{event}", "/cli/api/logs"} {
		if !validRoute(route) {
			t.Errorf("rejected %q", route)
		}
	}
}

func TestRetentionAndRollback(t *testing.T) {
	db := testDB(t)
	if err := Init(db); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 17 {
		t.Fatalf("version %d: %v", version, err)
	}
	for _, name := range []string{"kind", "task_id", "event_id", "run_id", "request_id", "project_id", "at"} {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM pragma_index_list('baton_logs') WHERE name=?", "baton_logs_"+name).Scan(&n); err != nil || n != 1 {
			t.Fatalf("index %s: %v", name, err)
		}
	}
	after := int64(0)
	stmt, args := (Query{TaskID: "t", After: &after, Limit: 5}).selectPage()
	var id, parent, unused int
	var detail string
	if err := db.QueryRow("EXPLAIN QUERY PLAN "+stmt, args...).Scan(&id, &parent, &unused, &detail); err != nil || !strings.Contains(detail, "baton_logs_task_id") {
		t.Fatalf("indexed task lookup: %s %v", detail, err)
	}
	e := Entry{Kind: "task", Action: "claim"}
	if err := Write(db, e); err != nil {
		t.Fatal(err)
	}
	// Reach the former row limit in a single statement.
	if _, err := db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<99999)
	INSERT INTO baton_logs (data) SELECT data FROM baton_logs,n WHERE seq=1`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = Append(tx, e); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	q := Query{After: &after, Limit: 1}
	if p := readPage(t, db, q); p.Oldest != 1 || p.Latest != 100000 || p.Gap || p.Next != 1 {
		t.Fatalf("rollback %+v", p)
	}
	if err = Write(db, e); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow("SELECT count(*) FROM baton_logs").Scan(&count); err != nil || count != 100001 {
		t.Fatalf("retained %d: %v", count, err)
	}
	if p := readPage(t, db, q); p.Oldest != 1 || p.Latest != 100001 || p.Gap || !p.More || p.Next != 1 {
		t.Fatalf("retention %+v", p)
	}
	after = 2
	if p := readPage(t, db, q); p.Gap || p.Next != 3 {
		t.Fatalf("boundary %+v", p)
	}
}

func TestOpenRestartAndConcurrency(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a?b #c")
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	e := Entry{Kind: "daemon", Action: "start"}
	if err = WriteSystem(db, e); err != nil {
		t.Fatal(err)
	}
	var mode string
	if err = db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal %s: %v", mode, err)
	}
	for file, perm := range map[string]os.FileMode{"": 0700, "activity.sqlite": 0600, "activity.sqlite-wal": 0600, "activity.sqlite-shm": 0600} {
		info, err := os.Stat(filepath.Join(dir, file))
		if err != nil || info.Mode().Perm() != perm {
			t.Fatalf("permissions %s: %v, %v", file, info, err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "activity.sqlite")
	if err = os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for name, mode := range map[string]os.FileMode{dir: 0700, path: 0600} {
		if info, err := os.Stat(name); err != nil || info.Mode().Perm() != mode {
			t.Fatalf("restart permissions %v: %v", info, err)
		}
	}
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			for range 12 {
				if i%2 == 0 {
					if err := WriteSystem(db, e); err != nil {
						t.Error(err)
						return
					}
				} else {
					p, err := Read(context.Background(), db, Query{Limit: 2})
					if err != nil || len(p.Items) == 0 || p.Next != p.Latest || p.Oldest != 1 {
						t.Errorf("snapshot %+v: %v", p, err)
						return
					}
				}
			}
		})
	}
	wg.Wait()
	if p := readPage(t, db, Query{}); p.Latest != 37 || len(p.Items) != 37 {
		t.Fatalf("lost writes: %d", p.Latest)
	}
}

func TestOpenRejectsLinks(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "existing")
	if err := os.WriteFile(other, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(other, filepath.Join(dir, "activity.sqlite")); err != nil {
		t.Fatal(err)
	}
	if db, err := Open(dir); err == nil {
		db.Close()
		t.Fatal("accepted hard link")
	}
	for i, name := range []string{"activity.sqlite", "activity.sqlite-wal", "activity.sqlite-shm"} {
		d := filepath.Join(dir, fmt.Sprint(i))
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(dir, "outside"), filepath.Join(d, name)); err != nil {
			t.Fatal(err)
		}
		if db, err := Open(d); err == nil {
			db.Close()
			t.Fatalf("followed %s", name)
		}
	}
}
