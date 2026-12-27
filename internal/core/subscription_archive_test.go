package core

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"
)

// Write a snapshot fixture without generating new observations or updating
// receipts in response to the deliberately inconsistent event mutations.
func storeArchiveRow(t *testing.T, tx *sql.Tx, kind, id string, value any) {
	t.Helper()
	b, err := json.Marshal(value)
	check(t, err)
	_, err = tx.Exec("INSERT OR REPLACE INTO records(kind,id,data) VALUES(?,?,?)", kind, id, string(b))
	check(t, err)
}

func TestSubscriptionArchiveSignalGroup(t *testing.T) {
	s, now := testStore(t)
	src, err := s.Chat(ChatInput{Key: "start", Text: "Watch CI", Agent: "claude"}, chatInfos())
	check(t, err)
	w, first, e := archivedChatWakeup(t, s, src)
	w.Mode, w.MaxFires, w.State, w.Fires = "repeat", 3, "armed", 2
	w.Trigger = WakeupTrigger{Kind: "on", Event: "signal", Source: "ci", SignalType: "build.completed"}
	w.ReceiptID, w.LastFired = "wr-2", now
	hit := func(key string, seq int) (Signal, WakeupReceipt) {
		sig := Signal{SignalInput: SignalInput{Source: "ci", Type: "build.completed", Key: key, Payload: map[string]any{"success": true}},
			ID: "sig-" + fingerprint([]string{"ci", key})[:48], At: *now}
		r := first
		r.Reason, r.TriggerKey, r.Sequence, r.Lineage = "event", "signal/"+sig.ID, seq, []string{w.Key}
		r.Observed = map[string]any{"signal_id": sig.ID, "source": sig.Source, "source_event_id": sig.Key, "type": sig.Type, "payload": sig.Payload}
		if seq > 1 {
			r.ID, r.LeaderID = w.ReceiptID, first.ID
		}
		return sig, r
	}
	s1, a := hit("build-1", 1)
	s2, b := hit("build-2", 2)
	save := func(t *testing.T, rule Wakeup, leader, follower WakeupReceipt, event Entry, sig Signal) {
		t.Helper()
		check(t, s.transaction(func(tx *sql.Tx) error {
			storeArchiveRow(t, tx, "wakeup", w.Key, rule)
			storeArchiveRow(t, tx, "event", e.ID, event)
			// Archive order is independent of the rule's sequence numbers.
			storeArchiveRow(t, tx, "wakeup_receipt", b.ID, follower)
			storeArchiveRow(t, tx, "wakeup_receipt", a.ID, leader)
			storeArchiveRow(t, tx, "signal", s1.ID, s1)
			storeArchiveRow(t, tx, "signal", s2.ID, sig)
			return nil
		}))
	}
	group := func(leader, follower WakeupReceipt) Entry {
		event := e
		event.Payload = map[string]any{"wakeup": payload(leader), "wakeups": []any{payload(leader), payload(follower)}}
		return event
	}
	for _, state := range []string{"armed", "expired", "fired"} {
		rule := w
		rule.State = state
		if state == "fired" {
			rule.MaxFires = 2
		}
		save(t, rule, a, b, group(a, b), s2)
		dst := transferWakeupStore(t, s, true)
		got, err := get[Signal](dst.db, "signal", s2.ID)
		check(t, err)
		if fingerprint(got) != fingerprint(s2) {
			t.Fatal("signal changed")
		}
		rs, err := dst.WakeupReceipts(w.Key)
		check(t, err)
		if len(rs) != 2 {
			t.Fatal(rs)
		}
		transferWakeupStore(t, dst, true)
	}

	for _, name := range []string{"latest", "count", "limit", "once", "paused", "cancelled", "old pending", "filter", "signal data", "unlisted", "duplicate", "order", "payload", "leader", "revision", "lineage", "gap", "script"} {
		t.Run(name, func(t *testing.T) {
			rule, r, sig := w, b, s2
			event := group(a, r)
			switch name {
			case "latest":
				rule.ReceiptID = a.ID
			case "count":
				rule.Fires--
			case "limit":
				rule.MaxFires = 1001
			case "once":
				rule.Mode, rule.MaxFires = "once", 1
			case "paused", "cancelled":
				rule.State = name
			case "old pending":
				rule.Revision++
				rule.Fires, rule.ReceiptID = 0, ""
			case "filter":
				rule.Trigger.Source = "other"
			case "signal data":
				sig.Payload = map[string]any{"success": false}
			case "unlisted":
				delete(event.Payload, "wakeups")
			case "duplicate":
				event.Payload["wakeups"] = []any{payload(a), payload(b), payload(b)}
			case "order":
				event.Payload["wakeups"] = []any{payload(b), payload(a)}
			case "payload":
				event.Payload["wakeups"].([]any)[1].(map[string]any)["instruction"] = "different"
			case "leader":
				r.LeaderID = "other"
				event = group(a, r)
			case "revision":
				r.Revision++
				event = group(a, r)
			case "lineage":
				r.Lineage = []string{"unrelated"}
				event = group(a, r)
			case "gap":
				r.Sequence++
				event = group(a, r)
			case "script":
				event.ChatAgent, event.ScriptID = "", "verify"
			}
			save(t, rule, a, r, event, sig)
			transferWakeupStore(t, s, false)
		})
	}

	// A second hit can also have its own delivery after the first was
	// processed. Only the current version's most recent ID is on the rule.
	one, two := e, e
	next := b
	next.EventID, next.LeaderID = ID("ev"), ""
	one.Payload = map[string]any{"wakeup": payload(a)}
	two.ID, two.Key = next.EventID, "wakeup/"+next.ID
	two.Payload = map[string]any{"wakeup": payload(next)}
	processed := a
	processed.State, one.State = "consumed", "consumed"
	save(t, w, processed, next, one, s2)
	check(t, s.transaction(func(tx *sql.Tx) error {
		storeArchiveRow(t, tx, "event", two.ID, two)
		return nil
	}))
	transferWakeupStore(t, s, true)
	_, err = s.db.Exec("DELETE FROM records WHERE kind='event' AND id=?", two.ID)
	check(t, err)
	transferWakeupStore(t, s, false)

	withdrawn := group(a, b)
	withdrawn.State, a.State, b.State = "suppressed", "withdrawn", "withdrawn"
	for _, state := range []string{"paused", "cancelled"} {
		w.State = state
		save(t, w, a, b, withdrawn, s2)
		transferWakeupStore(t, s, true)
	}
	w.Revision++
	w.State, w.Fires, w.ReceiptID, w.LastFired = "armed", 0, "", nil
	w.Trigger = WakeupTrigger{Kind: "on", Event: "file.changed", Path: "artifacts/report.json"}
	save(t, w, a, b, withdrawn, s2)
	transferWakeupStore(t, s, true)
	_, err = s.db.Exec("DELETE FROM records WHERE kind='signal' AND id=?", s1.ID)
	check(t, err)
	transferWakeupStore(t, s, false)
}

func TestSubscriptionArchiveConditions(t *testing.T) {
	s, now := testStore(t)
	body := "echo first"
	d, err := s.PutScript(t.Context(), workspaceHost{}, "verify", ScriptInput{Content: &body})
	check(t, err)
	body = "echo second"
	_, err = s.PutScript(t.Context(), workspaceHost{}, "verify", ScriptInput{Expected: d.Version, Content: &body})
	check(t, err)
	w := Wakeup{WakeupSpec: WakeupSpec{Key: "check", Thread: "main", Instruction: "verify", Mode: "edge", MaxFires: 10,
		Target:  WakeupTarget{Kind: "script", ScriptID: d.ID},
		Trigger: WakeupTrigger{Kind: "until", Condition: &WakeupCondition{Type: "check", CheckID: d.ID, Interval: 60}}},
		Revision: 1, CreatedAt: *now, State: "armed", ScriptVersion: d.Version, ScriptSHA: d.SHA, CheckVersion: d.Version, CheckSHA: d.SHA}
	test := func(valid bool) {
		t.Helper()
		check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "wakeup", w.Key, w) }))
		transferWakeupStore(t, s, valid)
	}
	test(true)
	w.CheckVersion++
	test(false)
	w.CheckVersion--
	w.Trigger.Condition.Interval = 4
	test(false)
	w.Trigger.Condition = &WakeupCondition{Type: "file", Path: "artifacts/out", All: "deleted"}
	test(false) // stale check binding
	w.CheckVersion, w.CheckSHA = 0, ""
	test(true)
	w.Trigger.Condition.Path = "../escape"
	test(false)
	w.Trigger = WakeupTrigger{Kind: "on", Event: "file.deleted", Path: "artifacts/out"}
	test(false) // edge requires a condition
	w.Mode = "repeat"
	test(true)
	w.Trigger.SignalType = "build.completed"
	test(false)
}

func TestSubscriptionArchiveUnmatchedSignal(t *testing.T) {
	s, now := testStore(t)
	sig := Signal{
		SignalInput: SignalInput{Source: "ci", Type: "build.completed", Key: "build-7", Payload: map[string]any{"id": json.Number("9007199254740993")}},
		ID:          "sig-" + fingerprint([]string{"ci", "build-7"})[:48], At: *now,
	}
	save := func(row Signal) {
		t.Helper()
		check(t, s.transaction(func(tx *sql.Tx) error {
			storeArchiveRow(t, tx, "signal", sig.ID, row)
			return nil
		}))
	}
	save(sig)
	dst := transferWakeupStore(t, s, true)
	got, err := get[Signal](dst.db, "signal", sig.ID)
	check(t, err)
	if fingerprint(got) != fingerprint(sig) {
		t.Fatal("signal lost precision")
	}
	events, err := dst.Events()
	check(t, err)
	if len(events) != 0 {
		t.Fatal("unexpected signal delivery")
	}
	bad := sig
	bad.ID = "other"
	save(bad)
	transferWakeupStore(t, s, false)
	bad = sig
	bad.Key = "different"
	save(bad)
	transferWakeupStore(t, s, false)
	bad = sig
	bad.At = time.Time{}
	save(bad)
	transferWakeupStore(t, s, false)
	bad = sig
	bad.Type = ""
	save(bad)
	transferWakeupStore(t, s, false)
}
