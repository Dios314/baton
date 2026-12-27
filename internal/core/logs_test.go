package core

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"alwayson/internal/logbook"
)

func projectLogPage(t *testing.T, s *Store, q logbook.Query) logbook.Page {
	t.Helper()
	p, err := s.Logs(t.Context(), q)
	check(t, err)
	for _, e := range p.Items {
		if e.ProjectID != "sample" {
			t.Fatal("missing project scope")
		}
	}
	return p
}

func TestProjectLogTransactions(t *testing.T) {
	s, _ := testStore(t)
	e := push(t, s, "main", "input-canary")
	q := logbook.Query{ProjectID: "sample", Kind: "event", EventID: e.ID}
	first := projectLogPage(t, s, q)
	if len(first.Items) != 1 || first.Items[0].Action != "create" || first.Items[0].State != "pending" {
		t.Fatal(first)
	}
	if _, err := s.Logs(t.Context(), logbook.Query{ProjectID: "another"}); err == nil {
		t.Fatal("foreign project accepted")
	}
	check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "event", e.ID, e) }))
	err := s.transaction(func(tx *sql.Tx) error {
		e.State = "failed"
		if err := put(tx, "event", e.ID, e); err != nil {
			return err
		}
		return ErrConflict
	})
	if !errors.Is(err, ErrConflict) || projectLogPage(t, s, q).Latest != first.Latest {
		t.Fatal("read, no-op or rollback emitted a log")
	}
	push(t, s, "main", "input-canary")
	step(t, s, send)
	p := projectLogPage(t, s, q)
	if len(p.Items) != 4 || p.Items[1].Action != "duplicate" ||
		p.Items[2].Action != "update" || p.Items[2].Previous != "pending" || p.Items[2].State != "claimed" ||
		p.Items[3].Previous != "claimed" || p.Items[3].State != "consumed" {
		t.Fatal(p)
	}
}

func TestProjectLogMetadata(t *testing.T) {
	s, _ := testStore(t)
	dir := t.TempDir()
	check(t, s.BindWorkspace(dir))
	check(t, s.BindWorkspace(dir))
	check(t, s.BindWorkspace(""))
	change := RuntimeChange{Op: "env.set", Name: "CANARY_NAME", Value: json.RawMessage(`"canary-value"`)}
	for range 2 {
		_, err := s.ChangeRuntime(change)
		check(t, err)
	}
	_, err := s.RevealEnvironment()
	check(t, err)
	push(t, s, "main", "input-canary")
	step(t, s, func(_ Turn, _ *Tools) (Output, error) {
		return Output{Outcome: "send", Message: "message-canary", Session: "session-canary"}, nil
	})
	s.logBackgroundError("worker", errors.New("error-canary"))
	s.logBackgroundError("delivery", &ProviderFailure{Kind: "provider-canary"})
	p := projectLogPage(t, s, logbook.Query{})
	data, err := json.Marshal(p)
	check(t, err)
	if strings.Contains(strings.ToLower(string(data)), "canary") || strings.Contains(string(data), dir) {
		t.Fatal("private content in project log")
	}
	count := map[string]int{}
	for _, e := range p.Items {
		count[e.Kind+"/"+e.Action]++
	}
	for _, key := range []string{"workspace/bind", "workspace/unbind", "runtime/env.set", "runtime/env.reveal", "worker/error", "delivery/error"} {
		if count[key] != 1 {
			t.Errorf("got %d logs for %s", count[key], key)
		}
	}
}

func TestProjectLogRecovery(t *testing.T) {
	s, _ := testStore(t)
	e := push(t, s, "main", "lost")
	_, _, r, err := s.claimFor("fixture", Lease, nil)
	check(t, err)
	check(t, s.transaction(func(tx *sql.Tx) error {
		op := Operation{ID: "op", RunID: r.ID, State: "started"}
		if err := put(tx, "operation", op.ID, op); err != nil {
			return err
		}
		return put(tx, "message", "msg", Message{ID: "msg", EventID: e.ID, State: "sending"})
	}))
	last := projectLogPage(t, s, logbook.Query{}).Latest
	check(t, s.Close())
	reopened, err := Open(s.dir)
	check(t, err)
	defer reopened.Close()
	want := map[string]string{"operation": "started/unknown", "message": "sending/pending", "event": "claimed/pending", "run": "running/interrupted"}
	for _, e := range projectLogPage(t, reopened, logbook.Query{After: &last}).Items {
		if e.Action == "snapshot" {
			t.Fatal("backfilled a new project")
		}
		if e.Action == "update" && e.Previous+"/"+e.State == want[e.Kind] {
			delete(want, e.Kind)
		}
	}
	if len(want) != 0 {
		t.Fatal("missing recovery transitions", want)
	}
}

func TestProjectLogSnapshotOnce(t *testing.T) {
	s, _ := testStore(t)
	e := push(t, s, "main", "key")
	push(t, s, "main", "key")
	check(t, s.Control("pause"))
	archive, err := s.Export()
	check(t, err)
	other, err := Import(t.TempDir(), archive)
	check(t, err)
	q := logbook.Query{Kind: "event", EventID: e.ID}
	if p := projectLogPage(t, other, q); len(p.Items) != 1 || p.Items[0].Action != "snapshot" || p.Items[0].State != "pending" {
		t.Fatal("import replayed source history", p)
	}
	check(t, other.Close())
	// Simulate a database predating the migration marker.
	_, err = s.db.Exec("DROP TABLE project_log_seed")
	check(t, err)
	check(t, s.Close())
	q.Action = "snapshot"
	for _, dir := range []string{s.dir, s.dir, other.dir} {
		reopened, err := Open(dir)
		check(t, err)
		p := projectLogPage(t, reopened, q)
		check(t, reopened.Close())
		if len(p.Items) != 1 || p.Items[0].State != "pending" {
			t.Fatal("expected one current-state snapshot", p)
		}
	}
}

func TestProjectLogRelatedChanges(t *testing.T) {
	s, now, spec := wakeFixture(t)
	_, err := s.SaveWakeup(spec, 0)
	check(t, err)
	timer, err := s.SetTimer("main", Schedule{Key: "follow", Instruction: "remind", Due: *now})
	check(t, err)
	check(t, s.Cancel(timer.ID, timer.Version))
	push(t, s, "main", "ask")
	step(t, s, askAgent)
	questions, err := s.Questions()
	check(t, err)
	check(t, s.Dismiss(questions[0].ID, "personal reason"))
	actOnStoredTask(t, s, currentTask(t, s, "todo"), "complete")
	r := oneWakeReceipt(t, s, spec.Key, "pending")
	want := map[string]string{
		"task": "todo/done", "timer": "armed/cancelled", "question": "open/dismissed",
		"wakeup": "armed/fired", "wakeup_receipt": "/pending",
	}
	for _, e := range projectLogPage(t, s, logbook.Query{}).Items {
		if e.Kind == "wakeup_receipt" && e.ReceiptID != r.ID {
			t.Fatal("missing receipt link")
		}
		if e.Previous+"/"+e.State == want[e.Kind] {
			delete(want, e.Kind)
		}
	}
	if len(want) != 0 {
		t.Fatal("missing related changes", want)
	}
}

func TestProjectLogLegacyWindow(t *testing.T) {
	s, _ := testStore(t)
	check(t, s.transaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DROP TABLE project_log_seed"); err != nil {
			return err
		}
		for i := range 102 {
			id := fmt.Sprintf("legacy-%d", i)
			data, err := json.Marshal(Entry{Event: Event{ID: id, Key: id, ProjectID: "sample", Source: "web", Thread: "main", Type: "user.message"}, State: "consumed"})
			if err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO records(kind,id,data) VALUES('event',?,?)", id, string(data)); err != nil {
				return err
			}
		}
		return nil
	}))
	check(t, s.Close())
	reopened, err := Open(s.dir)
	check(t, err)
	defer reopened.Close()
	page := projectLogPage(t, reopened, logbook.Query{Kind: "event", Limit: 500})
	if len(page.Items) != 100 {
		t.Fatalf("expected 100 snapshots, got %d", len(page.Items))
	}
	for i, e := range page.Items {
		if e.Action != "snapshot" || e.EventID != fmt.Sprintf("legacy-%d", i+2) || e.Previous != "" {
			t.Fatal("unexpected history", e)
		}
	}
}

func TestLogSignalReplay(t *testing.T) {
	s, _ := testStore(t)
	input := SignalInput{Source: "ci", Type: "complete", Key: "replay-test", Payload: map[string]any{"note": "private"}}
	sig, err := s.EmitSignal(input)
	check(t, err)
	_, err = s.EmitSignal(input)
	check(t, err)
	rows := projectLogPage(t, s, logbook.Query{Kind: "signal", ObjectID: sig.ID}).Items
	if len(rows) != 2 || rows[0].Action != "create" || rows[1].Action != "duplicate" {
		t.Fatal(rows)
	}
}
