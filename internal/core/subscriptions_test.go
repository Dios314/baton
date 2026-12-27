package core

import (
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func subscribeToSignal(t *testing.T, s *Store, x WakeupSpec) Wakeup {
	t.Helper()
	x.Trigger = WakeupTrigger{Kind: "on", Event: "signal", Source: "ci", SignalType: "build.completed"}
	x.Mode = "repeat"
	w, err := s.SaveWakeup(x, 0)
	check(t, err)
	return w
}
func reportSignal(t *testing.T, s *Store, key string) Signal {
	t.Helper()
	result, err := s.EmitSignal(SignalInput{Source: "ci", Key: key, Type: "build.completed", Payload: map[string]any{"build": key}})
	check(t, err)
	return result
}

func TestSubscriptionConcurrentBatchAndRecovery(t *testing.T) {
	s, now, x := wakeFixture(t)
	x.MaxFires = 4
	w := subscribeToSignal(t, s, x)
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			k := fmt.Sprintf("build-%d", i%4)
			_, err := s.EmitSignal(SignalInput{Source: "ci", Key: k, Type: "build.completed", Payload: map[string]any{"build": k}})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	reportSignal(t, s, "beyond-limit")
	w, err := s.Wakeup(w.Key)
	check(t, err)
	if w.State != "fired" || w.Fires != 4 {
		t.Fatal(w)
	}
	rss, err := s.WakeupReceipts(w.Key)
	check(t, err)
	if len(rss) != 4 {
		t.Fatal(rss)
	}
	leader := rss[3]
	for i, r := range rss {
		if r.State != "pending" || r.Sequence != 4-i || r.EventID != leader.EventID || i != 3 && r.LeaderID != leader.ID {
			t.Fatal(r)
		}
	}
	revived := transferWakeupStore(t, s, true)
	revived.now = func() time.Time { return *now }
	check(t, revived.Control("activate"))
	h := &chatHost{infos: chatInfos(), fn: send}
	if !stepHost(t, revived, h) || stepHost(t, revived, h) {
		t.Fatal("expected one merged delivery")
	}
	turn := h.lastTurn()
	if turn.Event.ID != leader.EventID || len(turn.Event.Payload["wakeups"].([]any)) != 4 {
		t.Fatal(turn.Event)
	}
	rs, err := revived.WakeupReceipts(w.Key)
	check(t, err)
	for _, r := range rs {
		if r.State != "consumed" || r.RunID != turn.RunID || r.ProcessedAt == nil {
			t.Fatal(r)
		}
	}
	transferWakeupStore(t, revived, true)
}

func TestSubscriptionPauseResumeAndVersion(t *testing.T) {
	s, _, x := wakeFixture(t)
	w := subscribeToSignal(t, s, x)
	reportSignal(t, s, "first")
	reportSignal(t, s, "second")
	if _, err := s.PauseWakeup(w.Key, 2); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	_, err := s.PauseWakeup(w.Key, 1)
	check(t, err)
	reportSignal(t, s, "paused")
	rs, err := s.WakeupReceipts(w.Key)
	check(t, err)
	if len(rs) != 2 || rs[0].State != "withdrawn" || rs[1].State != "withdrawn" {
		t.Fatal(rs)
	}
	transferWakeupStore(t, s, true)
	_, err = s.ResumeWakeup(w.Key, 1)
	check(t, err)
	reportSignal(t, s, "new")
	spec := w.WakeupSpec
	spec.Instruction = "revised"
	w, err = s.SaveWakeup(spec, 1)
	check(t, err)
	if w.Fires != 0 || w.ReceiptID != "" || w.Revision != 2 {
		t.Fatal(w)
	}
	reportSignal(t, s, "last")
	_, err = s.CancelWakeup(w.Key, 2)
	check(t, err)
	reportSignal(t, s, "cancelled")
	rs, err = s.WakeupReceipts(w.Key)
	check(t, err)
	if len(rs) != 4 {
		t.Fatal(rs)
	}
	for _, r := range rs {
		if r.State != "withdrawn" {
			t.Fatal(r)
		}
	}
	transferWakeupStore(t, s, true)
}

func TestSubscriptionCooldownDoesNotDropUniqueHits(t *testing.T) {
	s, now, x := wakeFixture(t)
	actOnStoredTask(t, s, currentTask(t, s, "todo"), "complete")
	x.Cooldown = 60
	w := subscribeToSignal(t, s, x)
	reportSignal(t, s, "one")
	h := &chatHost{infos: chatInfos(), fn: send}
	if !stepHost(t, s, h) {
		t.Fatal("first")
	}
	reportSignal(t, s, "two")
	if stepHost(t, s, h) {
		t.Fatal("cooldown")
	}
	*now = now.Add(time.Minute)
	if !stepHost(t, s, h) {
		t.Fatal("lost hit")
	}
	rs, err := s.WakeupReceipts(w.Key)
	check(t, err)
	if len(rs) != 2 || rs[0].EventID == rs[1].EventID || rs[0].State != "consumed" {
		t.Fatal(rs)
	}
}

func TestSubscriptionFileEdgeAndNext(t *testing.T) {
	s, _, x := wakeFixture(t)
	const path = "memory/edge.md"
	edit := func(txt string) {
		c, err := s.Info()
		check(t, err)
		var value *string
		if txt != "" {
			value = &txt
		}
		check(t, s.Edit(path, value, c.Revision))
	}
	edit("baseline")
	x.Mode = "edge"
	x.Trigger = WakeupTrigger{Kind: "until", Match: "next", Condition: &WakeupCondition{Type: "file", Path: path, All: "exists"}}
	_, err := s.SaveWakeup(x, 0)
	check(t, err)
	x.Key = "update"
	x.Mode = "repeat"
	x.Trigger.Match = "current"
	x.Trigger.Condition.All = "changed"
	_, err = s.SaveWakeup(x, 0)
	check(t, err)
	edit("baseline")
	edit("two")
	edit("three")
	checkCount := func(k string, n int) {
		t.Helper()
		rr, err := s.WakeupReceipts(k)
		check(t, err)
		if len(rr) != n {
			t.Fatalf("%s expected %d got %+v", k, n, rr)
		}
	}
	checkCount("report", 0)
	checkCount("update", 2)
	edit("")
	edit("three")
	edit("three")
	checkCount("report", 1)
	checkCount("update", 3)
	edit("")
	edit("three")
	checkCount("report", 2)
	checkCount("update", 4)
	transferWakeupStore(t, s, true)
}

func TestSubscriptionCheckUnknownAndLoop(t *testing.T) {
	s, _, x := wakeFixture(t)
	body := "echo '{}'"
	_, err := s.PutScript(t.Context(), workspaceHost{}, "probe", ScriptInput{Content: &body})
	check(t, err)
	x.Mode = "edge"
	x.Trigger = WakeupTrigger{Kind: "until", Condition: &WakeupCondition{Type: "check", CheckID: "probe", Interval: 10}}
	w, err := s.SaveWakeup(x, 0)
	check(t, err)
	for _, state := range []string{"false", "true", "unknown", "true", "false", "true"} {
		check(t, s.transaction(func(tx *sql.Tx) error {
			w.CheckState, w.CheckFingerprint = state, "constant"
			if err := put(tx, "wakeup", w.Key, w); err != nil {
				return err
			}
			return evaluateWakeup(tx, &w, s.clock())
		}))
	}
	if w.Fires != 2 {
		t.Fatal(w)
	}
	check(t, s.transaction(func(tx *sql.Tx) error {
		r, err := get[WakeupReceipt](tx, "wakeup_receipt", w.ReceiptID)
		if err != nil {
			return err
		}
		return deliverWakeup(tx, &w, "event", "loop", map[string]any{"event_id": r.EventID}, s.clock())
	}))
	if w.Fires != 2 || w.LastError == "" {
		t.Fatal(w)
	}
}

func TestSubscriptionAgentCannotSignalItself(t *testing.T) {
	s, _, x := wakeFixture(t)
	w := subscribeToSignal(t, s, x)
	reportSignal(t, s, "first")
	_, ev, r, err := s.claimFor("codex", time.Minute, chatInfos())
	check(t, err)
	if ev.Type != "wakeup.fired" {
		t.Fatal(ev)
	}
	sig := SignalInput{Source: "ci", Type: "build.completed", Key: "chain", Payload: map[string]any{}}
	stored, err := s.EmitSessionSignal(sig, r.ID)
	check(t, err)
	if stored.OriginEventID != ev.ID {
		t.Fatal(stored)
	}
	oneWakeReceipt(t, s, w.Key, "claimed")
	w, err = s.Wakeup(w.Key)
	check(t, err)
	if w.LastError == "" || w.Fires != 1 {
		t.Fatal(w)
	}
	check(t, s.finish(&Tools{s: s, token: r}, ev, Output{Outcome: "silent"}))
	sig.Key = "stale"
	if _, err := s.EmitSessionSignal(sig, r.ID); !errors.Is(err, ErrFenced) {
		t.Fatal(err)
	}
	transferWakeupStore(t, s, true)
}

func TestSubscriptionOverdueSlotsStaySpaced(t *testing.T) {
	s, now := testStore(t)
	body := "echo ok"
	_, err := s.PutScript(t.Context(), workspaceHost{}, "review", ScriptInput{Content: &body})
	check(t, err)
	x := WakeupSpec{Key: "limit", Instruction: "check", Target: WakeupTarget{Kind: "script", ScriptID: "review"}, Cooldown: 60}
	subscribeToSignal(t, s, x)
	reportSignal(t, s, "first")
	reportSignal(t, s, "second")
	*now = now.Add(time.Hour)
	_, ev, r, err := s.claimFor("codex", time.Minute, nil)
	check(t, err)
	if r.ID == "" || ev.ScriptID != "review" {
		t.Fatal(r, ev)
	}
	check(t, s.finish(&Tools{s: s, token: r}, ev, Output{Outcome: "silent"}))
	_, _, blocked, err := s.claimFor("codex", time.Minute, nil)
	check(t, err)
	if blocked.ID != "" {
		t.Fatal("overdue delivery bypassed cooldown", blocked)
	}
	*now = now.Add(time.Minute)
	_, ev2, r2, err := s.claimFor("codex", time.Minute, nil)
	check(t, err)
	if r2.ID == "" || ev2.ID == ev.ID {
		t.Fatal("second delivery lost", ev2)
	}
}
