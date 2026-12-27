package logbook

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func logJSON(at time.Time) string {
	return fmt.Sprintf(`{"at":"%s","kind":"日志"}`, at.UTC().Format(timestamp))
}

func checkUsage(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var got, actual int
	if err := db.QueryRow(`SELECT bytes,(SELECT coalesce(sum(length(CAST(data AS BLOB))),0) FROM baton_logs)
		FROM baton_log_usage`).Scan(&got, &actual); err != nil || got != want || actual != want {
		t.Fatalf("counter %d, stored %d, want %d: %v", got, actual, want, err)
	}
}

func TestRetentionMigration(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(dir, "activity.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`PRAGMA user_version=17;
		CREATE TABLE records(seq INTEGER PRIMARY KEY AUTOINCREMENT, data TEXT);
		INSERT INTO records(data) VALUES('business');
		CREATE TABLE baton_logs(seq INTEGER PRIMARY KEY AUTOINCREMENT, data TEXT NOT NULL CHECK(json_valid(data)));
		CREATE TRIGGER baton_logs_trim AFTER INSERT ON baton_logs WHEN NEW.seq>100000 BEGIN
		 DELETE FROM baton_logs WHERE seq<=NEW.seq-100000;
		END;`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// Equal timestamps break ties by seq. The newest insertion is expired.
	for _, delta := range []time.Duration{0, -time.Hour, -time.Hour, -31 * 24 * time.Hour} {
		if _, err = db.Exec("INSERT INTO baton_logs(data) VALUES(?)", logJSON(now.Add(delta))); err != nil {
			t.Fatal(err)
		}
	}
	size := len(logJSON(now))
	if err = initWithLimit(db, int64(2*size)); err != nil {
		t.Fatal(err)
	}
	checkUsage(t, db, 2*size)
	var version, triggers int
	var record string
	if err = db.QueryRow(`SELECT user_version,(SELECT count(*) FROM sqlite_master WHERE name='baton_logs_trim'),
		(SELECT data FROM records WHERE seq=1) FROM pragma_user_version`).Scan(&version, &triggers, &record); err != nil || version != 17 || triggers != 0 || record != "business" {
		t.Fatalf("version %d triggers %d record %q: %v", version, triggers, record, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkUsage(t, db, 2*size)
	if err = WriteSystem(db, Entry{}); err != nil {
		t.Fatal(err)
	}
	p := readPage(t, db, Query{})
	if len(p.Items) != 3 || p.Items[0].Seq != 1 || p.Items[1].Seq != 3 || p.Items[2].Seq != 5 {
		t.Fatalf("migration or sequence reset: %+v", p)
	}
}

func TestRetentionTimeBoundary(t *testing.T) {
	db := testDB(t)
	now := time.Now().Add(-time.Hour).In(time.FixedZone("west", -7*3600))
	boundary := now.Add(-30 * 24 * time.Hour)
	for _, delta := range []time.Duration{-1, 0, 1} {
		if _, err := db.Exec("INSERT INTO baton_logs(data) VALUES(?)", logJSON(boundary.Add(delta))); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = retain(tx, now, maxProjectLogBytes); err != nil {
		t.Fatal(err)
	}
	var first, count int
	if err = tx.QueryRow("SELECT min(seq),count(*) FROM baton_logs").Scan(&first, &count); err != nil || first != 2 || count != 2 {
		t.Fatalf("first %d count %d: %v", first, count, err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	checkUsage(t, db, 3*len(logJSON(now)))
	// A future stamp must not advance the clock; a late arrival must not rewind it.
	for _, delta := range []time.Duration{0, 60 * 24 * time.Hour, -60 * 24 * time.Hour} {
		if err = Write(db, Entry{At: now.Add(delta)}); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.QueryRow("SELECT min(seq),count(*) FROM baton_logs").Scan(&first, &count); err != nil || first != 4 || count != 2 {
		t.Fatalf("write expiry: first %d count %d: %v", first, count, err)
	}
}

func TestByteEvictionRollback(t *testing.T) {
	db := testDB(t)
	now := time.Now().UTC()
	data := logJSON(now)
	if _, err := db.Exec("INSERT INTO baton_logs(data) VALUES(?)", data); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = Append(tx, Entry{At: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	var size int64
	if err = tx.QueryRow("SELECT length(CAST(data AS BLOB)) FROM baton_logs WHERE seq=2").Scan(&size); err != nil {
		t.Fatal(err)
	}
	// Exceed the limit by just one UTF-8 byte.
	if err = retain(tx, now, size+int64(len(data))-1); err != nil {
		t.Fatal(err)
	}
	var used, first int64
	if err = tx.QueryRow("SELECT bytes,(SELECT min(seq) FROM baton_logs) FROM baton_log_usage").Scan(&used, &first); err != nil || used != size || first != 2 {
		t.Fatalf("used %d first %d: %v", used, first, err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	checkUsage(t, db, len(data))
	if p := readPage(t, db, Query{}); p.Next != 1 || p.Latest != 1 {
		t.Fatalf("rollback: %+v", p)
	}
}

func TestConcurrentPruneAndRead(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
		INSERT INTO baton_logs(data) SELECT ? FROM n`, pruneBatch*2+1, logJSON(time.Now().Add(-31*24*time.Hour))); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if i%2 == 0 {
				if err := Prune(t.Context(), db); err != nil {
					t.Error(err)
				}
				return
			}
			p, err := Read(t.Context(), db, Query{})
			if err != nil || len(p.Items) != 0 || p.Next != pruneBatch*2+1 {
				t.Errorf("expired logs: %+v %v", p, err)
			}
		})
	}
	wg.Wait()
	checkUsage(t, db, 0)
}

func TestIdlePruneIsIndexedAndReadOnly(t *testing.T) {
	db := testDB(t)
	if err := Write(db, Entry{}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	if err := Prune(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var id, parent, unused int
	var plan string
	if err := db.QueryRow("EXPLAIN QUERY PLAN SELECT 1 FROM baton_logs WHERE data->>'at' < ? ORDER BY data->>'at',seq LIMIT ?", cutoff(time.Now()), pruneBatch).Scan(&id, &parent, &unused, &plan); err != nil || !strings.Contains(plan, "baton_logs_at") || !strings.Contains(plan, "SEARCH") {
		t.Fatalf("expiry lookup: %s %v", plan, err)
	}
}

func TestByteEvictionAcrossBatches(t *testing.T) {
	db := testDB(t)
	data := logJSON(time.Now())
	const n = 2*pruneBatch + 3
	if _, err := db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
		INSERT INTO baton_logs(data) SELECT ? FROM n`, n, data); err != nil {
		t.Fatal(err)
	}
	if err := initWithLimit(db, int64(2*len(data))); err != nil {
		t.Fatal(err)
	}
	checkUsage(t, db, 2*len(data))
	after := int64(0)
	q := Query{After: &after, Limit: 1}
	if p := readPage(t, db, q); !p.Gap || !p.More || p.Next != n-1 {
		t.Fatalf("missing prefix: %+v", p)
	}
	after = n - 2
	if p := readPage(t, db, q); p.Gap || p.Next != n-1 {
		t.Fatalf("boundary: %+v", p)
	}
}

func TestRetentionLimitsOnReopen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit int64
	}{
		{"project", 1 << 30},
		{"system", 5 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			open := func() *sql.DB {
				t.Helper()
				var db *sql.DB
				var err error
				if tc.name == "system" {
					db, err = Open(dir)
				} else {
					db, err = sql.Open("sqlite3", filepath.Join(dir, "state.sqlite"))
					if err == nil {
						err = Init(db)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { db.Close() })
				return db
			}
			db := open()
			if _, err := db.Exec("INSERT INTO baton_logs(data) VALUES(?),(?)", logJSON(time.Now().Add(-time.Hour)), logJSON(time.Now())); err != nil {
				t.Fatal(err)
			}
			for extra := range 2 {
				if _, err := db.Exec("UPDATE baton_log_usage SET bytes=?", tc.limit+int64(extra)); err != nil {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				db = open()
				p := readPage(t, db, Query{})
				if len(p.Items) != 2-extra || p.Oldest != int64(1+extra) {
					t.Fatalf("limit + %d bytes: %+v", extra, p)
				}
			}
		})
	}
}
