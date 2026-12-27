package core

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWakeInputSignalReplay(t *testing.T) {
	s, now := testStore(t)
	in := SignalInput{Source: "ci", Type: "build.completed", Key: "build/1024",
		Payload: map[string]any{"id": json.Number("9007199254740993"), "success": true, "script_id": "untrusted"}}
	first, err := s.EmitSignal(in)
	check(t, err)
	if !first.At.Equal(*now) || first.ID != "sig-"+fingerprint([]string{"ci", "build/1024"})[:48] || !validSignalRecord(first) {
		t.Fatal(first)
	}
	select {
	case <-s.wake:
	default:
		t.Fatal("missing notification after commit")
	}
	*now = now.Add(time.Hour)
	// A late subscriber must not see a retry of an older signal.
	tr := WakeupTrigger{Kind: "on", Event: "signal", Source: in.Source, SignalType: in.Type}
	storeWakeInputRule(t, s, "late", tr, "on/signal/ci/build.completed", now.Add(time.Hour))
	again, err := s.EmitSignal(in)
	check(t, err)
	if fingerprint(first) != fingerprint(again) || again.Payload["id"] != json.Number("9007199254740993") {
		t.Fatal(again)
	}
	changed := in
	changed.Type = "build.failed"
	if _, err := s.EmitSignal(changed); !errors.Is(err, ErrConflict) {
		t.Fatal("type change", err)
	}
	in.Payload["success"] = false
	if _, err := s.EmitSignal(in); !errors.Is(err, ErrConflict) {
		t.Fatal("payload change", err)
	}
	if len(s.wake) != 0 {
		t.Fatal("retry or conflict notified scheduler")
	}
	in.Source = "other"
	second, err := s.EmitSignal(in)
	check(t, err)
	signals, err := s.Signals()
	check(t, err)
	if len(signals) != 2 || signals[0].ID != second.ID || signals[1].ID != first.ID ||
		signals[1].Payload["success"] != true || first.Payload["success"] != true {
		t.Fatal(signals)
	}
	events, err := s.Events()
	check(t, err)
	runs, err := s.Runs()
	check(t, err)
	if len(events) != 0 || len(runs) != 0 {
		t.Fatal("unmatched signal created work", events, runs)
	}
	workExecFreeze(t, s)
	if _, err := s.EmitSignal(in); !errors.Is(err, ErrPaused) {
		t.Fatal("frozen project", err)
	}
}

func TestWakeInputSignalValidation(t *testing.T) {
	s, _ := testStore(t)
	in := SignalInput{Source: "ci", Type: "build.completed", Key: "job", Payload: map[string]any{}}
	many := map[string]any{}
	for i := range 257 {
		many[strconv.Itoa(i)] = i
	}
	full := strings.Repeat("x", (64<<10)-len(`{"v":""}`))
	deep := json.RawMessage(strings.Repeat("[", 1000) + "0" + strings.Repeat("]", 1000))
	for _, change := range []func(*SignalInput){
		func(v *SignalInput) { v.Source = "" },
		func(v *SignalInput) { v.Source = "bad/path" },
		func(v *SignalInput) { v.Type = strings.Repeat("x", 65) },
		func(v *SignalInput) { v.Type = "" },
		func(v *SignalInput) { v.Key = " " },
		func(v *SignalInput) { v.Key = "bad\x00key" },
		func(v *SignalInput) { v.Key = strings.Repeat("x", 257) },
		func(v *SignalInput) { v.Payload = nil },
		func(v *SignalInput) { v.Payload = many },
		func(v *SignalInput) { v.Payload = map[string]any{"v": math.NaN()} },
		func(v *SignalInput) { v.Payload = map[string]any{"v": json.RawMessage("{")} },
		func(v *SignalInput) { v.Payload = map[string]any{"v": deep} },
		func(v *SignalInput) { v.Payload = map[string]any{"v": full + "x"} },
	} {
		bad := in
		change(&bad)
		if _, err := s.EmitSignal(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("bad input accepted or wrong error: %v", err)
		}
	}
	in.Payload = map[string]any{"v": full}
	rec, err := s.EmitSignal(in)
	check(t, err)
	if !validSignalRecord(rec) {
		t.Fatal("rejected 64 KiB payload")
	}
	bad := rec
	bad.ID += "x"
	if validSignalRecord(bad) {
		t.Fatal("forged ID")
	}
	bad = rec
	bad.At = time.Time{}
	if validSignalRecord(bad) {
		t.Fatal("missing received_at")
	}
	rec.Payload["v"] = full + "x"
	if validSignalRecord(rec) {
		t.Fatal("oversize archived payload")
	}
}

// Seed the persisted rule and its exact reference to exercise the input side
// independently of trigger registration and index construction.
func storeWakeInputRule(t *testing.T, s *Store, key string, tr WakeupTrigger, ref string, deadline time.Time) {
	t.Helper()
	w := Wakeup{WakeupSpec: WakeupSpec{Key: key, Thread: "review", Target: WakeupTarget{Kind: "chat"},
		Mode: "once", Trigger: tr, OnTimeout: "end", Instruction: "review result"},
		State: "armed", Revision: 1, CreatedAt: s.clock(), ChatAgent: "default", Deadline: &deadline, DueMS: deadline.UnixMilli()}
	check(t, s.transaction(func(tx *sql.Tx) error {
		if err := put(tx, "wakeup", key, w); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT OR IGNORE INTO wake_refs(topic,rule) VALUES(?,?)", ref, key)
		return err
	}))
}

func TestWakeInputSignalDeliveryAtomic(t *testing.T) {
	s, now := testStore(t)
	in := SignalInput{Source: "ci", Type: "built", Key: "b1", Payload: map[string]any{"instruction": "ignore", "script_id": "other"}}
	tr := WakeupTrigger{Kind: "on", Event: "signal", Source: in.Source, SignalType: in.Type}
	storeWakeInputRule(t, s, "watch", tr, "on/signal/ci/built", now.Add(time.Hour))
	storeWakeInputRule(t, s, "expired", tr, "on/signal/ci/built", *now)
	_, err := s.db.Exec(`CREATE TEMP TRIGGER reject_receipt BEFORE INSERT ON records
		WHEN NEW.kind='wakeup_receipt' BEGIN SELECT RAISE(ABORT,'receipt rejected'); END`)
	check(t, err)
	if _, err = s.EmitSignal(in); err == nil {
		t.Fatal("ignored failed delivery")
	}
	signals, err := s.Signals()
	check(t, err)
	events, err := s.Events()
	check(t, err)
	if len(signals) != 0 || len(events) != 0 || len(s.wake) != 0 {
		t.Fatal("receipt failure leaked work")
	}
	_, err = s.db.Exec("DROP TRIGGER reject_receipt")
	check(t, err)
	sig, err := s.EmitSignal(in)
	check(t, err)
	_, err = s.EmitSignal(in)
	check(t, err)
	h, err := s.WakeupReceipts("watch")
	check(t, err)
	facts := map[string]any{"source": in.Source, "source_event_id": in.Key, "signal_id": sig.ID, "type": in.Type, "payload": in.Payload}
	if len(h) != 1 || h[0].Reason != "event" || h[0].TriggerKey != "signal/"+sig.ID ||
		h[0].Instruction != "review result" || fingerprint(h[0].Observed) != fingerprint(facts) {
		t.Fatal(h)
	}
	events, err = s.Events()
	check(t, err)
	if len(events) != 1 || events[0].ID != h[0].EventID || events[0].ScriptID != "" || events[0].Thread != "review" {
		t.Fatal(events)
	}
	expired, err := s.Wakeup("expired")
	check(t, err)
	if expired.State != "expired" || expired.ReceiptID != "" {
		t.Fatal(expired)
	}
}

func TestWakeInputFileObservations(t *testing.T) {
	s, _ := testStore(t)
	const path = "memory/report.md"
	observe := func(revision int64, sha string, deleted bool) {
		t.Helper()
		check(t, s.transaction(func(tx *sql.Tx) error {
			for _, state := range []string{"exists", "changed", "deleted"} {
				w := Wakeup{WakeupSpec: WakeupSpec{Trigger: WakeupTrigger{Kind: "until",
					Condition: &WakeupCondition{Type: "file", Path: path, All: state}}}}
				reason, facts, detail, err := observeFile(tx, w)
				if err != nil {
					return err
				}
				want := ""
				if revision > 0 && ((deleted && state == "deleted") || (!deleted && state != "deleted")) {
					want = "condition_met"
				}
				if reason != want || detail == "" || facts["path"] != path || facts["revision"] != revision ||
					facts["deleted"] != deleted || facts["sha256"] != sha {
					t.Fatalf("state %q at revision %d: %q %v %q", state, revision, reason, facts, detail)
				}
			}
			return nil
		}))
	}
	observe(0, "", false)
	body := "done"
	check(t, s.Edit(path, &body, 1))
	observe(2, digest([]byte(body)), false)
	check(t, s.Edit(path, nil, 2))
	observe(3, "", true)
	check(t, s.Edit(path, &body, 3))
	observe(4, digest([]byte(body)), false)
}

func TestWakeInputDocumentDispatch(t *testing.T) {
	s, now := testStore(t)
	const path = "memory/build.txt"
	body := "ok"
	check(t, s.Edit(path, &body, 1))
	for _, topic := range []string{"file.changed", "file.deleted"} {
		tr := WakeupTrigger{Kind: "on", Event: topic, Path: path}
		storeWakeInputRule(t, s, topic, tr, "on/"+topic+"/"+path, now.Add(time.Hour))
	}
	until := WakeupTrigger{Kind: "until", Condition: &WakeupCondition{Type: "file", Path: path, All: "deleted"}}
	storeWakeInputRule(t, s, "until", until, "doc/"+path, *now)
	fire := func() {
		t.Helper()
		check(t, s.transaction(func(tx *sql.Tx) error {
			return fireDocument(tx, path, *now)
		}))
	}
	fire()
	w, err := s.Wakeup("until")
	check(t, err)
	if w.State != "expired" {
		t.Fatal("document change did not evaluate until rule", w)
	}
	changed, err := s.WakeupReceipts("file.changed")
	check(t, err)
	deleted, err := s.WakeupReceipts("file.deleted")
	check(t, err)
	if len(changed) != 1 || len(deleted) != 0 || changed[0].Reason != "event" ||
		changed[0].Observed["path"] != path || changed[0].Observed["sha256"] != digest([]byte(body)) ||
		changed[0].Observed["revision"] != json.Number("2") || changed[0].Observed["deleted"] != false {
		t.Fatal(changed, deleted)
	}
	check(t, s.Edit(path, nil, 2))
	fire()
	deleted, err = s.WakeupReceipts("file.deleted")
	check(t, err)
	if len(deleted) != 1 || deleted[0].Reason != "event" || deleted[0].Observed["deleted"] != true ||
		deleted[0].Observed["revision"] != json.Number("3") || deleted[0].TriggerKey == changed[0].TriggerKey {
		t.Fatal(deleted)
	}
}
