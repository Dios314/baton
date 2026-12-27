package core

import (
	"database/sql"
	"errors"
	"math"
	"slices"
	"testing"
	"time"
)

func TestWakeupStoreReplayAndRevision(t *testing.T) {
	s, now := testStore(t)
	check(t, s.Control("pause"))
	msg, err := s.Chat(ChatInput{Thread: "review", Key: "first", Text: "report", Agent: "claude"}, chatInfos())
	check(t, err)
	in := WakeupSpec{Key: "review", Thread: msg.Thread, Target: WakeupTarget{Kind: "chat"},
		Trigger: WakeupTrigger{Kind: "at", After: 60}, Instruction: " report "}
	first, err := s.SaveWakeup(in, 0)
	check(t, err)
	if first.State != "armed" || first.Revision != 1 || first.DueMS != now.Add(time.Minute).UnixMilli() ||
		first.Trigger.After != 60 || first.Trigger.At != nil || first.Deadline != nil ||
		first.SourceEventID != msg.ID || first.ChatAgent != "claude" || first.Instruction != "report" {
		t.Fatal(first)
	}
	*now = now.Add(time.Hour)
	_, err = s.Chat(ChatInput{Thread: msg.Thread, Key: "later", Text: "new"}, chatInfos())
	check(t, err)
	in.Mode, in.Trigger.Match, in.OnTimeout = "once", "current", "wake"
	again, err := s.SaveWakeup(in, 0)
	check(t, err)
	if fingerprint(again) != fingerprint(first) {
		t.Fatalf("replay changed schedule or chat: %+v", again)
	}
	paused, err := s.CheckWakeup(in.Key, 1)
	check(t, err)
	if paused.State != "armed" {
		t.Fatal(paused)
	}
	in.Trigger.After = 120
	if _, err = s.SaveWakeup(in, 0); !errors.Is(err, ErrConflict) {
		t.Fatal("overwrote existing key", err)
	}
	second, err := s.SaveWakeup(in, 1)
	check(t, err)
	if second.Revision != 2 || second.DueMS != now.Add(2*time.Minute).UnixMilli() {
		t.Fatal(second)
	}
	if _, err = s.CancelWakeup(in.Key, 1); !errors.Is(err, ErrConflict) {
		t.Fatal("stale cancellation", err)
	}
	if _, err = s.CheckWakeup(in.Key, 1); !errors.Is(err, ErrConflict) {
		t.Fatal("stale check", err)
	}
	for range 2 {
		w, err := s.CancelWakeup(in.Key, 2)
		check(t, err)
		if w.State != "cancelled" || w.Revision != 2 {
			t.Fatal(w)
		}
	}
	replay, err := s.SaveWakeup(in, 0)
	check(t, err)
	if replay.State != "cancelled" {
		t.Fatal("rearmed on replay")
	}
	workExecFreeze(t, s)
	if _, err = s.SaveWakeup(in, 0); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	if _, err = s.CancelWakeup(in.Key, 2); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	if _, err = s.CheckWakeup(in.Key, 2); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	rules, err := s.Wakeups()
	check(t, err)
	if len(rules) != 1 || rules[0].State != "cancelled" {
		t.Fatal(rules)
	}
}

func TestWakeupStoreChatRun(t *testing.T) {
	s, _ := testStore(t)
	x := Execution{Model: "chosen", Effort: "high"}
	msg, err := s.Chat(ChatInput{Thread: "original", Key: "first", Text: "report", Execution: x}, chatInfos())
	check(t, err)
	_, _, run, err := s.claimFor("codex", time.Minute, chatInfos())
	check(t, err)
	in := WakeupSpec{Key: "watch", Target: WakeupTarget{Kind: "chat"}, SourceRunID: run.ID,
		Trigger: WakeupTrigger{Kind: "on", Event: "script.failed", ScriptID: "verify"}, Instruction: "follow up"}
	in.Thread = "other"
	if _, err = s.SaveWakeup(in, 0); err == nil {
		t.Fatal("accepted mismatched thread")
	}
	in.Thread = ""
	w, err := s.SaveWakeup(in, 0)
	check(t, err)
	if w.Thread != msg.Thread || w.SourceEventID != msg.ID || w.Execution != x || w.ChatAgent != run.Agent ||
		w.Deadline == nil || !w.Deadline.Equal(run.At.Add(24*time.Hour)) || w.DueMS != w.Deadline.UnixMilli() {
		t.Fatal(w)
	}
	check(t, s.Control("pause"))
	replay, err := s.SaveWakeup(in, 0)
	check(t, err)
	if fingerprint(w) != fingerprint(replay) {
		t.Fatal(replay)
	}
	in.Instruction = "revised"
	edited, err := s.SaveWakeup(in, w.Revision)
	check(t, err)
	if edited.Revision != 2 || edited.SourceEventID != msg.ID || edited.Execution != x {
		t.Fatal(edited)
	}
	in.Thread = "unrelated"
	if _, err := s.SaveWakeup(in, edited.Revision); err == nil {
		t.Fatal("retargeted an inactive run")
	}
	in.Thread, in.Key = "", "new"
	if _, err := s.SaveWakeup(in, 0); err == nil {
		t.Fatal("inactive run registered a new rule")
	}
}

func TestWakeupStoreConditionsAndHistory(t *testing.T) {
	s, now := taskFixture(t)
	addStoredTask(t, s, "two", 0)
	msg, err := s.Chat(ChatInput{Key: "request", Text: "check"}, nil)
	check(t, err)
	cond := &WakeupCondition{Type: "tasks", IDs: []string{"two", "one"}, WakeOnBlocked: true}
	in := WakeupSpec{Key: "summary", Thread: msg.Thread, Target: WakeupTarget{Kind: "chat"}, Instruction: "report",
		Trigger: WakeupTrigger{Kind: "until", Condition: cond, Match: "next"}, ExpiresIn: 300}
	w, err := s.SaveWakeup(in, 0)
	check(t, err)
	if cond.All != "" || cond.IDs[0] != "two" || !slices.Equal(w.Trigger.Condition.IDs, []string{"one", "two"}) ||
		w.Trigger.Condition.All != "done" || w.ExpiresIn != 300 || w.ExpiresAt != nil ||
		w.Deadline == nil || !w.Deadline.Equal(now.Add(5*time.Minute)) {
		t.Fatal(w)
	}
	*now = now.Add(time.Minute)
	cond.IDs = []string{"one", "two"}
	replay, err := s.SaveWakeup(in, 0)
	check(t, err)
	if fingerprint(w) != fingerprint(replay) {
		t.Fatal(replay)
	}
	x, err := s.ExplainWakeup(in.Key)
	check(t, err)
	if x.Met || x.Rule.Revision != 1 {
		t.Fatal(x)
	}
	after, err := s.Wakeup(in.Key)
	check(t, err)
	if fingerprint(w) != fingerprint(after) {
		t.Fatal("explain mutated the rule")
	}
	check(t, s.transaction(func(tx *sql.Tx) error {
		for _, r := range []WakeupReceipt{{ID: "a", Key: in.Key, Revision: 1}, {ID: "b", Key: "another"}, {ID: "c", Key: in.Key, Revision: 2}} {
			if err := put(tx, "wakeup_receipt", r.ID, r); err != nil {
				return err
			}
		}
		return nil
	}))
	history, err := s.WakeupReceipts(in.Key)
	check(t, err)
	if len(history) != 2 || history[0].ID != "c" || history[1].ID != "a" {
		t.Fatal(history)
	}
}

func TestWakeupStoreScriptPin(t *testing.T) {
	s, now := testStore(t)
	h := workspaceHost{&chatHost{infos: chatInfos()}}
	body := "echo ready"
	d, err := s.PutScript(t.Context(), h, "check", ScriptInput{Content: &body})
	check(t, err)
	e, err := s.Enqueue(Event{Thread: "main", Source: "cli", Type: "script.run", Key: "verify", ScriptID: d.ID, Payload: map[string]any{}})
	check(t, err)
	end := now.Add(time.Hour).In(time.FixedZone("east", 8*3600))
	in := WakeupSpec{Key: "audit", Target: WakeupTarget{Kind: "script", ScriptID: d.ID}, Instruction: "verify", ExpiresAt: &end,
		Trigger: WakeupTrigger{Kind: "until", Condition: &WakeupCondition{Type: "script_event", EventID: e.ID}}}
	w, err := s.SaveWakeup(in, 0)
	check(t, err)
	if w.ScriptSHA != d.SHA || w.ScriptVersion != d.Version || w.OnTimeout != "end" || w.Thread != "main" ||
		w.Deadline == nil || !w.Deadline.Equal(end) || w.DueMS != end.UnixMilli() || w.Trigger.Condition.All != "terminal" {
		t.Fatal(w)
	}
	_, err = s.PutScript(t.Context(), h, d.ID, ScriptInput{Content: &body, Expected: d.Version, ScriptSpec: ScriptSpec{AutoRepair: true}})
	check(t, err)
	replay, err := s.SaveWakeup(in, 0)
	check(t, err)
	if replay.ScriptVersion != d.Version {
		t.Fatal("replay rebound the script")
	}
	in.Instruction = "different"
	if _, err = s.SaveWakeup(in, 1); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted auto repair", err)
	}
	saved, err := s.Wakeup(w.Key)
	check(t, err)
	if fingerprint(saved) != fingerprint(w) {
		t.Fatal("failed replacement changed the old rule")
	}
}

func TestWakeupStoreInvalidInput(t *testing.T) {
	s, now := taskFixture(t)
	msg, err := s.Chat(ChatInput{Key: "request", Text: "check"}, nil)
	check(t, err)
	in := WakeupSpec{Key: "watch", Thread: msg.Thread, Target: WakeupTarget{Kind: "chat"}, Instruction: "check"}
	for _, trigger := range []WakeupTrigger{
		{Kind: "at"},
		{Kind: "at", At: now, After: 5},
		{Kind: "at", After: math.MaxInt64},
		{Kind: "at", After: -1},
		{Kind: "at", After: 10, Event: "task.done"},
		{Kind: "on", Event: "script.failed", TaskID: "one"},
		{Kind: "on", Event: "task.done", ScriptID: "verify"},
		{Kind: "on", Event: "task.done", Match: "next"},
		{Kind: "on", Event: "task.running"},
		{Kind: "until"},
		{Kind: "until", Condition: &WakeupCondition{Type: "tasks"}},
		{Kind: "until", Condition: &WakeupCondition{Type: "tasks", IDs: []string{"one", "one"}}},
		{Kind: "until", Condition: &WakeupCondition{Type: "tasks", IDs: []string{"one", "missing"}}},
		{Kind: "until", Condition: &WakeupCondition{Type: "tasks", IDs: []string{"one"}, All: "todo"}},
		{Kind: "until", Condition: &WakeupCondition{Type: "script_event", EventID: msg.ID}},
	} {
		in.Trigger = trigger
		if _, err := s.SaveWakeup(in, 0); !errors.Is(err, ErrInvalid) {
			t.Fatalf("trigger %+v: %v", trigger, err)
		}
	}
	in.Trigger = WakeupTrigger{Kind: "on", Event: "task.done"}
	in.ExpiresIn, in.ExpiresAt = 1, now
	if _, err = s.SaveWakeup(in, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal("two deadlines", err)
	}
	in.ExpiresIn, in.ExpiresAt = 0, nil
	in.Thread = "unknown"
	if _, err = s.SaveWakeup(in, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal("unknown chat", err)
	}
	rules, err := s.Wakeups()
	check(t, err)
	if len(rules) != 0 {
		t.Fatal(rules)
	}
}

func TestWakeupStoreTaskRegistration(t *testing.T) {
	s, now := taskFixture(t)
	addStoredTask(t, s, "two", 0, "one")
	addStoredTask(t, s, "three", 0, "two")
	r, closeSession := leaseTask(t, s)
	defer closeSession()
	in := WakeupSpec{Key: "wait", SourceRunID: r.ID, Instruction: "resume",
		Target: WakeupTarget{Kind: "task", TaskID: r.TaskID}, Trigger: WakeupTrigger{Kind: "at", At: now}}
	if _, err := s.SaveWakeup(in, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal("external task target", err)
	}
	forged := in
	forged.Target = WakeupTarget{Kind: "chat"}
	if _, err := s.SaveWakeup(forged, 0); err == nil {
		t.Fatal("developer run used as management run")
	}
	register := func(spec WakeupSpec) error {
		return s.transaction(func(tx *sql.Tx) error {
			_, err := registerTaskWakeup(tx, spec, *now)
			return err
		})
	}
	other := in
	other.Target.TaskID = "two"
	if err := register(other); err == nil {
		t.Fatal("registered wait on another task's behalf")
	}
	for _, id := range []string{"one", "three"} {
		cycle := in
		cycle.Trigger = WakeupTrigger{Kind: "until", Condition: &WakeupCondition{Type: "tasks", IDs: []string{id}}}
		if err := register(cycle); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted cyclic wait", id, err)
		}
	}
	check(t, register(in))
	got, err := s.Wakeup(in.Key)
	check(t, err)
	if got.State != "armed" || got.OnTimeout != "block" || got.Thread != r.Thread || got.SourceEventID != r.EventID {
		t.Fatal(got)
	}
	currentTask(t, s, "running")
	forged.Target = WakeupTarget{Kind: "script", ScriptID: "other"}
	if _, err := s.SaveWakeup(forged, got.Revision); !errors.Is(err, ErrConflict) {
		t.Fatal("replaced a task wait", err)
	}
}

func TestWakeupStoreConcurrentReplay(t *testing.T) {
	s, now := testStore(t)
	msg, err := s.Chat(ChatInput{Key: "request", Text: "review"}, nil)
	check(t, err)
	at := now.Add(time.Hour).In(time.FixedZone("east", 8*3600))
	in := WakeupSpec{Key: "later", Thread: msg.Thread, Target: WakeupTarget{Kind: "chat"},
		Trigger: WakeupTrigger{Kind: "at", At: &at}, Instruction: "review"}
	results := make(chan error, 100)
	for range cap(results) {
		go func() {
			w, err := s.SaveWakeup(in, 0)
			if err == nil && (w.Revision != 1 || w.DueMS != at.UnixMilli() || w.Trigger.At.Location() != time.UTC) {
				err = errors.New("inconsistent replay")
			}
			results <- err
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	rules, err := s.Wakeups()
	check(t, err)
	if len(rules) != 1 || rules[0].Revision != 1 {
		t.Fatal(rules)
	}
}
