package core

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func readOverview(t *testing.T, s *Store) ProjectOverview {
	t.Helper()
	o, err := s.Overview()
	check(t, err)
	return o
}

func TestOverviewEmptyAndEffectiveProfile(t *testing.T) {
	s, _ := testStore(t)
	o := readOverview(t, s)
	if o.ProjectID != "sample" || o.Title != "Testing" || o.Goal != "goals" || o.Status != "active" ||
		o.Revision != 1 || o.EnvKeys == nil || o.NextAt != nil || o.Usage != (OverviewUsage{}) || o.Tasks != (OverviewTasks{}) {
		t.Fatal(o)
	}
	raw, err := json.Marshal(o)
	check(t, err)
	for _, field := range []string{`"active_profile":""`, `"agent":""`, `"env_keys":[]`, `"ready":0`, `"reported_runs":0`, `"pending_receipts":0`} {
		if !strings.Contains(string(raw), field) {
			t.Fatalf("missing %s in %s", field, raw)
		}
	}
	check(t, s.SetAgent("claude"))
	_, err = s.ChangeRuntime(RuntimeChange{Op: "env.set", Name: "ZED", Value: json.RawMessage(`"private-value"`)})
	check(t, err)
	o = readOverview(t, s)
	if o.Agent != "claude" || o.ActiveProfile != "" || !slices.Equal(o.EnvKeys, []string{"ZED"}) {
		t.Fatal(o)
	}
	for _, a := range []RuntimeChange{
		{Op: "profile.put", Name: "other", Value: json.RawMessage(`{"env":{"UNUSED":"private-value"}}`)},
		{Op: "profile.put", Name: "dev.a", Value: json.RawMessage(`{"provider":"codex","env":{"ZED":"override-value","API_KEY":"${secret.PRIVATE_REF}"}}`)},
		{Op: "profile.use", Name: "dev.a"},
	} {
		_, err = s.ChangeRuntime(a)
		check(t, err)
	}
	goal := strings.Repeat("中", 600) + "private-tail"
	check(t, s.Edit("goal.md", &goal, 5))
	o = readOverview(t, s)
	if o.Revision != 6 || o.Agent != "codex" || o.ActiveProfile != "dev.a" || !slices.Equal(o.EnvKeys, []string{"API_KEY", "ZED"}) || o.Goal != strings.Repeat("中", 512)+"…" {
		t.Fatal(o)
	}
	if len(o.RecentFiles) == 0 || o.RecentFiles[0] != (OverviewFile{Path: "goal.md", Revision: o.Revision}) {
		t.Fatal(o.RecentFiles)
	}
	raw, err = json.Marshal(o)
	check(t, err)
	for _, word := range []string{"private-", "override-value", "PRIVATE_REF", "UNUSED"} {
		if strings.Contains(string(raw), word) {
			t.Fatalf("leaked %q", word)
		}
	}
}

func TestOverviewTaskReadinessAndReservation(t *testing.T) {
	s, now := taskFixture(t)
	done := addStoredTask(t, s, "done", 0)
	addStoredTask(t, s, "dep", 100, "done", "one")
	high := addStoredTask(t, s, "high", 30, "done")
	*now = now.Add(time.Second)
	actOnStoredTask(t, s, done, "complete")
	o := readOverview(t, s)
	if o.Tasks != (OverviewTasks{Total: 4, Todo: 3, Done: 1, Ready: 2}) || len(o.Ready) != 2 ||
		o.Ready[0].ID != high.ID || o.Ready[1].ID != "one" || o.Recent[0].ID != "done" ||
		len(o.Waiting) != 1 || o.Waiting[0].BlockedBy != "one" || o.NextAt == nil || !o.NextAt.Equal(*now) {
		t.Fatal(o)
	}
	_, _, r, err := s.claimFor("codex", time.Minute, taskHost{}.Agents())
	check(t, err)
	o = readOverview(t, s)
	if r.TaskID != high.ID || o.Tasks.Running != 1 || o.Tasks.Todo != 2 || o.Tasks.Ready != 1 ||
		len(o.Ready) != 1 || o.Ready[0].ID != "one" || o.NextID != "one" {
		t.Fatal(o)
	}
}

func TestOverviewNextAt(t *testing.T) {
	s, now := taskFixture(t)
	r, closeSession := leaseTask(t, s)
	retry, err := s.ActTask("one", "release", TaskAction{RunID: r.ID})
	closeSession()
	check(t, err)
	addStoredTask(t, s, "dep", 10, "one")
	wantNext := func(kind, id string, ms int64) {
		t.Helper()
		o := readOverview(t, s)
		if o.NextAt == nil || o.NextKind != kind || o.NextID != id || o.NextAt.UnixMilli() != ms {
			t.Fatalf("want %s %s %d, got %+v", kind, id, ms, o)
		}
	}
	wantNext("task", "one", retry.ReadyMS)
	_, err = s.SetTimer("main", Schedule{Key: "timer", Instruction: "timer note", Due: time.UnixMilli(retry.ReadyMS - 100)})
	check(t, err)
	wantNext("timer", "timer", retry.ReadyMS-100)
	w := Wakeup{WakeupSpec: WakeupSpec{Key: "w", Trigger: WakeupTrigger{Kind: "until", Condition: &WakeupCondition{Type: "check"}}}, State: "armed"}
	save := func() {
		check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "wakeup", w.Key, w) }))
	}
	deadline := time.UnixMilli(retry.ReadyMS - 200)
	w.Deadline, w.DueMS, w.CheckDueMS = &deadline, deadline.UnixMilli(), retry.ReadyMS
	save()
	wantNext("deadline", "w", deadline.UnixMilli())
	w.CheckDueMS = retry.ReadyMS - 300
	save()
	wantNext("check", "w", w.CheckDueMS)
	e := push(t, s, "main", "later")
	e.Ready = retry.ReadyMS - 400
	check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "event", e.ID, e) }))
	wantNext("event", e.ID, e.Ready)
	w.State = "paused"
	save()
	*now = time.UnixMilli(retry.ReadyMS)
	o := readOverview(t, s)
	if o.Tasks.Ready != 1 || o.ArmedWakeups != 0 || o.ArmedTimers != 1 || o.NextAt == nil || !o.NextAt.Equal(*now) {
		t.Fatal(o)
	}
}

func TestOverviewEvidenceAndUsage(t *testing.T) {
	s, now := testStore(t)
	zero, nonzero := 0, 2
	// Older runs can carry positive tokens without the usage_reported flag.
	runs := []Run{
		{ID: "unknown", State: "completed"},
		{ID: "legacy", State: "completed", Tokens: 100},
		{ID: "known", State: "completed", UsageReported: true, Tokens: 34},
		{ID: "first", State: "completed", Phase: ExecuteScript, ScriptID: "verify", UsageReported: true, ShellResult: ShellResult{ExitCode: &zero}},
		{ID: "last", Agent: "bash", EventID: "ev", State: "failed", End: now, Phase: ExecuteScript, ScriptID: "verify", ScriptVersion: 3, UsageReported: true, Error: "private-error", ShellResult: ShellResult{ExitCode: &nonzero, Stdout: "private-out", Stderr: "private-err"}},
		{ID: "unrelated", Agent: "bash", EventID: "later", State: "completed", Phase: ExecuteScript, ScriptID: "verify", ShellResult: ShellResult{ExitCode: &zero}},
		{ID: "build", State: "completed", Phase: BuildScript, ScriptID: "another", ShellResult: ShellResult{ExitCode: &zero}},
		{ID: "live", State: "running", Phase: ExecuteScript, ScriptID: "verify"},
	}
	check(t, s.transaction(func(tx *sql.Tx) error {
		ev := Entry{Event: Event{ID: "ev", ScriptID: "verify", Source: "runtime", Type: "script.run", Payload: map[string]any{"verify_task_id": "t"}}, State: "failed", LastRun: "last"}
		if err := put(tx, "event", ev.ID, ev); err != nil {
			return err
		}
		for _, r := range runs {
			if err := put(tx, "run", r.ID, r); err != nil {
				return err
			}
		}
		return nil
	}))
	o := readOverview(t, s)
	if o.Usage != (OverviewUsage{Runs: 8, ReportedRuns: 4, Tokens: 134}) {
		t.Fatal(o.Usage)
	}
	v := o.LatestVerification
	if v == nil || v.TaskID != "t" || v.RunID != "last" || v.EventID != "ev" || v.ScriptID != "verify" || v.ScriptVersion != 3 || v.State != "failed" || v.ExitCode == nil || *v.ExitCode != 2 || v.EndedAt == nil || !v.EndedAt.Equal(*now) {
		t.Fatal(v)
	}
	raw, err := json.Marshal(o)
	check(t, err)
	if strings.Contains(string(raw), "private-") {
		t.Fatal("leaked raw script output")
	}
}

func TestOverviewBoundedFacts(t *testing.T) {
	s, now := testStore(t)
	const n = overviewLimit + 4
	check(t, s.transaction(func(tx *sql.Tx) error {
		for i := range n {
			id := fmt.Sprintf("t%d", i)
			task := Task{TaskSpec: TaskSpec{ID: id, Title: strings.Repeat("文", 200), Description: "private-text"}, Status: "blocked", Error: "private-error", UpdatedAt: now.Add(time.Duration(i) * time.Second)}
			if err := put(tx, "task", id, task); err != nil {
				return err
			}
			q := Question{ID: id, Thread: id, State: "open", Request: Ask{Key: id, Context: "private-context", Items: []Item{{Title: "确认范围"}}}}
			if err := put(tx, "question", id, q); err != nil {
				return err
			}
			e := Entry{Event: Event{ID: id, Key: id, Source: "test", Payload: map[string]any{"message": "private-input"}}, State: "failed", Error: "private-issue"}
			if err := put(tx, "event", id, e); err != nil {
				return err
			}
		}
		for i, state := range []string{"pending", "claimed", "consumed"} {
			id := fmt.Sprintf("r%d", i)
			r := WakeupReceipt{ID: id, Key: id, State: state, Instruction: "private-instruction"}
			if err := put(tx, "wakeup_receipt", id, r); err != nil {
				return err
			}
		}
		task := Task{TaskSpec: TaskSpec{ID: "legacy", Title: "等待答复"}, Status: "waiting", QuestionID: "t0", UpdatedAt: *now}
		return put(tx, "task", task.ID, task)
	}))
	o := readOverview(t, s)
	if o.Tasks != (OverviewTasks{Total: n + 1, Waiting: 1, Blocked: n}) || o.OpenQuestions != n || o.FailedEvents != n || o.PendingReceipts != 1 || o.NextAt != nil {
		t.Fatal(o)
	}
	if len(o.Blocked) != overviewLimit || len(o.Questions) != overviewLimit || len(o.FailedEventIDs) != overviewLimit ||
		len(o.Recent) != overviewLimit || o.Recent[0].ID != fmt.Sprintf("t%d", n-1) || len([]rune(o.Recent[0].Title)) != 161 || len(o.Waiting) != 1 || o.Waiting[0].WaitKind != "question" || o.Questions[0].Title != "确认范围" {
		t.Fatal(o)
	}
	raw, err := json.Marshal(o)
	check(t, err)
	if strings.Contains(string(raw), "private-") {
		t.Fatal("leaked task, question, event or receipt content")
	}
}

func TestOverviewSkipsIneligibleQueues(t *testing.T) {
	s, now := taskFixture(t)
	actOnStoredTask(t, s, currentTask(t, s, "todo"), "block")
	addStoredTask(t, s, "dependent", 100, "one")
	// A script awaiting a human answer suppresses other invocations of
	// that script. Neither it nor the dependent task can advance the clock.
	check(t, s.transaction(func(tx *sql.Tx) error {
		for _, state := range []string{"waiting_human", "pending"} {
			e := Entry{Event: Event{ID: state, Source: "test", Key: state, ScriptID: "script"}, State: state}
			if err := put(tx, "event", e.ID, e); err != nil {
				return err
			}
		}
		return nil
	}))
	o := readOverview(t, s)
	if o.NextAt != nil || o.Tasks.Ready != 0 || len(o.Waiting) != 1 || o.Waiting[0].BlockedBy != "one" {
		t.Fatal(o)
	}
	w := Wakeup{WakeupSpec: WakeupSpec{Key: "alarm", Trigger: WakeupTrigger{Kind: "at"}}, State: "armed", DueMS: now.Add(time.Minute).UnixMilli()}
	check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "wakeup", w.Key, w) }))
	o = readOverview(t, s)
	if o.ArmedWakeups != 1 || o.NextAt == nil || o.NextAt.UnixMilli() != w.DueMS || o.NextKind != "wakeup" || o.NextID != w.Key {
		t.Fatal(o)
	}
}
