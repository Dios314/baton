package core

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func transferWakeupStore(t *testing.T, s *Store, valid bool) *Store {
	t.Helper()
	data, err := s.Export()
	check(t, err)
	dst, err := Import(t.TempDir(), data)
	if dst != nil {
		t.Cleanup(func() { dst.Close() })
	}
	if !valid {
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected invalid archive, got %v", err)
		}
		return nil
	}
	check(t, err)
	c, err := dst.Info()
	check(t, err)
	if c.Status != "frozen" {
		t.Fatalf("unexpected status %s", c.Status)
	}
	return dst
}

func TestWakeupArchiveChatAndTimer(t *testing.T) {
	s, now := testStore(t)
	host := &chatHost{infos: chatInfos(), fn: send}
	src, err := s.Chat(ChatInput{Key: "start", Text: "Remember me", Agent: "claude", Execution: Execution{Model: "first"}}, host.Agents())
	check(t, err)
	stepHost(t, s, host)
	src, err = s.Event(src.ID)
	check(t, err)
	_, err = s.SetTimer("chat", Schedule{Key: "legacy", Instruction: "timer", Due: now.Add(time.Second)})
	check(t, err)
	*now = now.Add(time.Minute)
	stepHost(t, s, host)
	transferWakeupStore(t, s, true) // format 1, no wakeup records
	w, r, e := archivedChatWakeup(t, s, src)
	check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "wakeup_ref", "derived", map[string]any{"key": w.Key}) }))
	dst := transferWakeupStore(t, s, true)
	if _, err = get[any](dst.db, "wakeup_ref", "derived"); !errors.Is(err, ErrMissing) {
		t.Fatal("derived row imported")
	}
	stored, err := get[Wakeup](dst.db, "wakeup", w.Key)
	check(t, err)
	if fingerprint(stored) != fingerprint(w) {
		t.Fatal("rule changed")
	}
	storedEvent, err := dst.Event(e.ID)
	check(t, err)
	if chatChoice(storedEvent) != "claude" || storedEvent.Execution != src.Execution {
		t.Fatal("lost chat selection")
	}

	// The payload remains pending while the stored receipt advances.
	stepHost(t, s, host)
	r.State, r.RunID, r.ProcessedAt = "consumed", host.lastTurn().RunID, now
	check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "wakeup_receipt", r.ID, r) }))
	transferWakeupStore(t, s, true)
	w.Revision++
	w.State, w.ReceiptID, w.Instruction = "armed", "", "updated"
	check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "wakeup", w.Key, w) }))
	transferWakeupStore(t, s, true)
	check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "event", e.ID, e) }))
	transferWakeupStore(t, s, false) // a superseded delivery cannot re-enter the queue
	e.State, r.State = "failed", "failed"
	check(t, s.transaction(func(tx *sql.Tx) error {
		if err := put(tx, "event", e.ID, e); err != nil {
			return err
		}
		return put(tx, "wakeup_receipt", r.ID, r)
	}))
	dst = transferWakeupStore(t, s, true)
	check(t, dst.Control("activate"))
	if err := dst.Retry(e.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale retry: %v", err)
	}
}

func TestWakeupArchiveRejectsCrossBinding(t *testing.T) {
	s, now := testStore(t)
	src, err := s.Chat(ChatInput{Key: "start", Text: "remember me", Agent: "claude", Execution: Execution{Model: "first"}}, chatInfos())
	check(t, err)
	*now = now.Add(time.Minute)
	rule, receipt, delivery := archivedChatWakeup(t, s, src)
	for name, mutate := range map[string]func(*Wakeup, *WakeupReceipt, *Entry){
		"rule id":        func(w *Wakeup, _ *WakeupReceipt, _ *Entry) { w.Key = "other" },
		"revision":       func(w *Wakeup, _ *WakeupReceipt, _ *Entry) { w.Revision = 0 },
		"rule state":     func(w *Wakeup, _ *WakeupReceipt, _ *Entry) { w.State = "unknown" },
		"receipt id":     func(_ *Wakeup, r *WakeupReceipt, _ *Entry) { r.ID = "other" },
		"future receipt": func(_ *Wakeup, r *WakeupReceipt, _ *Entry) { r.Revision++ },
		"receipt state":  func(_ *Wakeup, r *WakeupReceipt, _ *Entry) { r.State = "unknown" },
		"missing event":  func(_ *Wakeup, r *WakeupReceipt, _ *Entry) { r.EventID = "other" },
		"source":         func(_ *Wakeup, _ *WakeupReceipt, e *Entry) { e.Source = "web" },
		"source key":     func(_ *Wakeup, _ *WakeupReceipt, e *Entry) { e.Key = "wakeup/wr-other" },
		"delivery id":    func(_ *Wakeup, _ *WakeupReceipt, e *Entry) { e.ID = "ev-other" },
		"wrong thread":   func(_ *Wakeup, _ *WakeupReceipt, e *Entry) { e.Thread = "elsewhere" },
		"script":         func(_ *Wakeup, _ *WakeupReceipt, e *Entry) { e.ScriptID = "verify" },
		"agent":          func(_ *Wakeup, _ *WakeupReceipt, e *Entry) { e.ChatAgent = "codex" },
		"model":          func(w *Wakeup, _ *WakeupReceipt, e *Entry) { w.Execution.Model = "other"; e.Execution = w.Execution },
		"evidence":       func(_ *Wakeup, _ *WakeupReceipt, e *Entry) { e.Payload["wakeup"].(map[string]any)["observed"] = nil },
		"forged instruction": func(_ *Wakeup, _ *WakeupReceipt, e *Entry) {
			e.Payload["wakeup"].(map[string]any)["instruction"] = "changed"
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, r, e := rule, receipt, delivery
			e.Payload = map[string]any{"wakeup": payload(r)}
			mutate(&w, &r, &e)
			check(t, s.transaction(func(tx *sql.Tx) error {
				if _, err := tx.Exec("UPDATE records SET data=? WHERE kind='wakeup' AND id=?", string(mustWakeJSON(t, w)), rule.Key); err != nil {
					return err
				}
				if err := put(tx, "wakeup_receipt", receipt.ID, r); err != nil {
					return err
				}
				return put(tx, "event", delivery.ID, e)
			}))
			transferWakeupStore(t, s, false)
		})
	}
	check(t, s.transaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM records WHERE kind IN ('wakeup','wakeup_receipt')"); err != nil {
			return err
		}
		return put(tx, "event", delivery.ID, delivery)
	}))
	transferWakeupStore(t, s, false)
}

func TestWakeupArchiveScriptAndTask(t *testing.T) {
	s, now := testStore(t)
	s.EnableWork(true)
	task, err := s.AddTask(TaskSpec{ID: "dev", Title: "Implement"})
	check(t, err)
	body := "echo one"
	host := workspaceHost{&chatHost{infos: chatInfos()}}
	script, err := s.PutScript(t.Context(), host, "verify", ScriptInput{Content: &body})
	check(t, err)
	body = "echo two"
	_, err = s.PutScript(t.Context(), host, "verify", ScriptInput{Expected: script.Version, Content: &body})
	check(t, err)
	w := Wakeup{WakeupSpec: WakeupSpec{Key: "check", Thread: task.Thread, Target: WakeupTarget{Kind: "script", ScriptID: script.ID},
		Trigger: WakeupTrigger{Kind: "at", After: 60}, Instruction: "verify"}, CreatedAt: *now, Revision: 1, State: "fired", ReceiptID: "wr-check", ScriptVersion: script.Version, ScriptSHA: script.SHA}
	r := WakeupReceipt{ID: w.ReceiptID, Key: w.Key, Revision: 1, Reason: "time", TriggerKey: "once", Instruction: w.Instruction, At: *now, State: "pending", EventID: "ev-check"}
	e := Entry{Event: Event{ID: r.EventID, Thread: w.Thread, ProjectID: "sample", ScriptID: script.ID, Key: "wakeup/" + r.ID, Source: "scheduler", Type: "wakeup.fired", At: *now, Payload: map[string]any{"wakeup": payload(r)}}, State: "pending"}
	savePair := func() {
		t.Helper()
		check(t, s.transaction(func(tx *sql.Tx) error {
			if err := put(tx, "wakeup", w.Key, w); err != nil {
				return err
			}
			if err := put(tx, "wakeup_receipt", r.ID, r); err != nil {
				return err
			}
			if r.EventID == "" {
				_, err := tx.Exec("DELETE FROM records WHERE kind='event' AND id=?", e.ID)
				return err
			}
			return put(tx, "event", e.ID, e)
		}))
	}
	savePair()
	transferWakeupStore(t, s, true)
	w.ScriptVersion++
	savePair()
	transferWakeupStore(t, s, false)
	w.ScriptVersion = script.Version
	e.ScriptID = "wrong"
	savePair()
	transferWakeupStore(t, s, false)
	w.Target = WakeupTarget{Kind: "task", TaskID: task.ID}
	w.ScriptVersion, w.ScriptSHA = 0, ""
	r.TaskID, r.EventID = task.ID, ""
	savePair()
	transferWakeupStore(t, s, true)
	r.TaskID, w.Target.TaskID = "missing", "missing"
	savePair()
	transferWakeupStore(t, s, false)
}

func mustWakeJSON(t *testing.T, w Wakeup) []byte {
	t.Helper()
	data, err := json.Marshal(w)
	check(t, err)
	return data
}
