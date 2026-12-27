package core

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

type wakeProbeFunc func(context.Context, Script, []Document, func(Document) (string, error)) (string, error)

func (f wakeProbeFunc) Name() string { return "probe" }
func (f wakeProbeFunc) Run(context.Context, Turn, *Tools) (Output, error) {
	panic("unexpected model call")
}
func (f wakeProbeFunc) RunWakeCheck(ctx context.Context, d Script, docs []Document, read func(Document) (string, error)) (string, error) {
	return f(ctx, d, docs, read)
}

// Seed a bound rule directly so runner and persistence tests are independent
// of registration and the evaluator's trigger support.
func newWakeProbe(t *testing.T, timeout int, interval int64) (*Store, *time.Time, Wakeup) {
	t.Helper()
	s, now := testStore(t)
	body := "echo probe"
	d, err := s.PutScript(t.Context(), workspaceHost{}, "probe", ScriptInput{Content: &body, ScriptSpec: ScriptSpec{Timeout: timeout}})
	check(t, err)
	deadline := now.Add(time.Hour)
	w := Wakeup{
		WakeupSpec: WakeupSpec{Key: "watch", Mode: "once", Thread: "main", Target: WakeupTarget{Kind: "chat"}, Instruction: "report", OnTimeout: "end",
			Trigger: WakeupTrigger{Kind: "until", Condition: &WakeupCondition{Type: "check", CheckID: d.ID, Interval: interval}}},
		Revision: 1, State: "armed", CreatedAt: *now, Deadline: &deadline, DueMS: deadline.UnixMilli(),
		CheckVersion: d.Version, CheckSHA: d.SHA, CheckDueMS: now.UnixMilli(),
	}
	check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "wakeup", w.Key, w) }))
	return s, now, w
}

func TestWakeCheckOutput(t *testing.T) {
	a := parseWakeCheck(`{"state":"true","fingerprint":"v1","summary":"private"}`)
	b := parseWakeCheck(`{"summary":"changed","fingerprint":"v1","state":"true"}`)
	c := parseWakeCheck(`{"state":"true","fingerprint":"v2"}`)
	if a.state != "true" || a.key != "v1" || a.key != b.key || a.summary != "private" || b.summary != "changed" || a.key == c.key {
		t.Fatal(a, b, c)
	}
	for _, out := range []string{"{\"state\":\"true\",\"summary\":\"\\u001b[1m\"}", "{\"state\":\"true\",\"summary\":\"" + strings.Repeat("a", 1025) + "\"}", "", "null", "[]", "{}", `{"state":"unknown"}`, `{"state":"yes"}`, `{"state":true}`,
		`{"state":"false","state":"true"}`, `{"state":"true","summary":1}`, `{"state":"true"}{}`,
		`{"state":"true"} extra`, `{"state":"true","ignored":true}`, `{"state":"true"}` + strings.Repeat(" ", MaxWakeCheckOutput)} {
		r := parseWakeCheck(out)
		if r.problem == "" || r.key != "" || r.state == "true" {
			t.Fatalf("unexpected result %+v", r)
		}
	}
}

func TestWakeCheckBackoffAndRecovery(t *testing.T) {
	s, now, original := newWakeProbe(t, 2, 5)
	for i, tc := range []struct {
		out   string
		err   error
		state string
		delay int
	}{
		{`{"state":"true","fingerprint":"revision-1","summary":"ready"}`, nil, "true", 5},
		{`{"state":"unknown","summary":"private"}`, nil, "unknown", 10},
		{`{"state":"true"}`, errors.New("private"), "unknown", 20},
		{`not json`, nil, "unknown", 40},
		{`{"state":"false"}`, nil, "false", 5},
	} {
		var a wakeCheckAttempt
		check(t, s.transaction(func(tx *sql.Tx) error { return a.claim(tx, *now) }))
		if a.rule.Key != original.Key || a.limit != 2*time.Second {
			t.Fatal("claim or script timeout", a.rule.Key, a.limit)
		}
		runner := wakeProbeFunc(func(ctx context.Context, d Script, files []Document, read func(Document) (string, error)) (string, error) {
			until, ok := ctx.Deadline()
			if !ok || time.Until(until) > 2*time.Second || d.SHA != original.CheckSHA {
				t.Fatal("wrong deadline or script")
			}
			for _, doc := range files {
				if doc.Path == d.Path {
					body, err := read(doc)
					check(t, err)
					if body != "echo probe" {
						t.Fatal("not the pinned script")
					}
					return tc.out, tc.err
				}
			}
			t.Fatal("missing script")
			return "", nil
		})
		res := a.run(t.Context(), runner, s.read)
		check(t, s.transaction(func(tx *sql.Tx) error {
			_, err := a.record(tx, res, *now)
			return err
		}))
		w, err := s.Wakeup(original.Key)
		check(t, err)
		if w.CheckState != tc.state || w.CheckedAt == nil || !w.CheckedAt.Equal(*now) || w.CheckDueMS != now.Add(time.Duration(tc.delay)*time.Second).UnixMilli() || w.DueMS != original.DueMS {
			t.Fatal(w)
		}
		if strings.Contains(w.CheckSummary+w.CheckFingerprint+w.LastError, "private") || w.CheckSummary == "" {
			t.Fatal("unsafe diagnostic", w)
		}
		if tc.state == "unknown" {
			if w.CheckFailures != i || w.LastError == "" || w.CheckFingerprint != "" {
				t.Fatal(w)
			}
		} else if w.CheckFailures != 0 || w.LastError != "" || w.CheckFingerprint == "" {
			t.Fatal(w)
		}
		ok, err := s.stepWakeCheck(t.Context(), runner)
		check(t, err)
		if ok {
			t.Fatal("early retry")
		}
		*now = now.Add(time.Duration(tc.delay) * time.Second)
	}
}

func TestWakeCheckRejectsStaleResults(t *testing.T) {
	for _, action := range []string{"cancel", "pause", "replace", "manual", "deadline"} {
		t.Run(action, func(t *testing.T) {
			s, now, w := newWakeProbe(t, 90, 60)
			calls := 0
			runner := wakeProbeFunc(func(ctx context.Context, _ Script, _ []Document, _ func(Document) (string, error)) (string, error) {
				calls++
				until, ok := ctx.Deadline()
				if !ok || time.Until(until) > 30*time.Second {
					t.Fatal("unbounded check")
				}
				// Transactions must be available throughout the probe.
				switch action {
				case "cancel":
					_, err := s.CancelWakeup(w.Key, w.Revision)
					check(t, err)
				case "pause":
					check(t, s.Control("pause"))
				case "replace", "manual":
					check(t, s.transaction(func(tx *sql.Tx) error {
						current, err := get[Wakeup](tx, "wakeup", w.Key)
						if err != nil {
							return err
						}
						if action == "replace" {
							current.Revision++
						} else {
							current.CheckDueMS = now.UnixMilli()
						}
						return put(tx, "wakeup", w.Key, current)
					}))
				case "deadline":
					*now = *w.Deadline
				}
				busy, err := s.stepWakeCheck(t.Context(), wakeProbeFunc(nil))
				check(t, err)
				if busy {
					t.Fatal("duplicate check")
				}
				return `{"state":"true"}`, nil
			})
			worked, err := s.stepWakeCheck(t.Context(), runner)
			check(t, err)
			got, err := s.Wakeup(w.Key)
			check(t, err)
			if !worked || calls != 1 || got.CheckedAt != nil || got.CheckState != "" || got.ReceiptID != "" || action == "deadline" && got.State != "expired" {
				t.Fatal(worked, calls, got)
			}
		})
	}
}

func TestWakeCheckRejectsScriptChanges(t *testing.T) {
	for _, action := range []string{"disable", "repair", "edit", "republish"} {
		t.Run(action, func(t *testing.T) {
			s, now, w := newWakeProbe(t, 60, 5)
			var a wakeCheckAttempt
			check(t, s.transaction(func(tx *sql.Tx) error { return a.claim(tx, *now) }))
			d := a.script
			switch action {
			case "disable":
				_, err := s.DisableScript(d.ID, d.Version)
				check(t, err)
			case "repair":
				d.AutoRepair = true
				check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "script", d.ID, d) }))
			case "edit":
				body := "echo replaced"
				check(t, s.Edit(d.Path, &body, a.project.Revision))
			case "republish":
				body := "echo probe"
				_, err := s.PutScript(t.Context(), workspaceHost{}, d.ID, ScriptInput{Content: &body, Expected: d.Version})
				check(t, err)
			}
			check(t, s.transaction(func(tx *sql.Tx) error {
				_, err := a.record(tx, parseWakeCheck(`{"state":"true"}`), *now)
				return err
			}))
			got, err := s.Wakeup(w.Key)
			check(t, err)
			if got.CheckState != "unknown" || got.LastError == "" || got.CheckFingerprint != "" {
				t.Fatal(got)
			}
			*now = time.UnixMilli(got.CheckDueMS).UTC()
			var next wakeCheckAttempt
			check(t, s.transaction(func(tx *sql.Tx) error { return next.claim(tx, *now) }))
			if next.rule.Key == "" || next.script.ID != "" || next.run(t.Context(), wakeProbeFunc(nil), s.read).problem == "" {
				t.Fatal("invalid script was executable")
			}
		})
	}
}

func TestWakeCheckTimeoutBeforeLaunch(t *testing.T) {
	s, now, w := newWakeProbe(t, 30, 5)
	*now = *w.Deadline
	worked, err := s.stepWakeCheck(t.Context(), wakeProbeFunc(nil))
	check(t, err)
	got, err := s.Wakeup(w.Key)
	check(t, err)
	if !worked || got.State != "expired" || got.CheckedAt != nil || got.ReceiptID != "" {
		t.Fatal(got)
	}
}

func TestWakeCheckUnavailableAndLate(t *testing.T) {
	s, now, w := newWakeProbe(t, 1, 0)
	var a wakeCheckAttempt
	check(t, s.transaction(func(tx *sql.Tx) error { return a.claim(tx, *now) }))
	if r := a.run(t.Context(), agentFunc(nil), s.read); r.problem == "" || r.state == "true" {
		t.Fatal("host without check support", r)
	}
	*now = now.Add(time.Second)
	check(t, s.transaction(func(tx *sql.Tx) error {
		_, err := a.record(tx, parseWakeCheck(`{"state":"true"}`), *now)
		return err
	}))
	got, err := s.Wakeup(w.Key)
	check(t, err)
	if got.CheckState != "unknown" || got.CheckDueMS != now.Add(120*time.Second).UnixMilli() || got.LastError == "" {
		t.Fatal(got)
	}
}

func TestWakeCheckConcurrentStep(t *testing.T) {
	s, _, w := newWakeProbe(t, 30, 5)
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := s.stepWakeCheck(t.Context(), wakeProbeFunc(func(ctx context.Context, _ Script, _ []Document, _ func(Document) (string, error)) (string, error) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			return `{"state":"true"}`, nil
		}))
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("check never started: %v", err)
	}
	worked, err := s.stepWakeCheck(t.Context(), wakeProbeFunc(nil))
	_, cancelErr := s.CancelWakeup(w.Key, w.Revision)
	close(release)
	check(t, <-done)
	check(t, err)
	check(t, cancelErr)
	got, err := s.Wakeup(w.Key)
	check(t, err)
	if worked || got.State != "cancelled" || got.CheckedAt != nil {
		t.Fatal("duplicate or late check", got)
	}
}
