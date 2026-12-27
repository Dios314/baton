package core

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"alwayson/internal/logbook"
)

func TestLogFactRecords(t *testing.T) {
	const private = "unlisted-business-data"
	at := time.UnixMilli(1000)
	end := at.Add(1250 * time.Millisecond)
	exit := 7
	hash := strings.Repeat("a", 64)
	run := "run-" + strings.Repeat("a", 24)
	data := map[string]any{"task_id": private, "wakeup": map[string]any{"key": private}, "body": private}
	doc := Document{Path: "work/" + private, Source: run, SHA: private, Revision: 5}
	script := Script{ScriptSpec: ScriptSpec{Path: private, Goal: private}, ID: "check", Version: 4, Disabled: true}

	// Compare the entire projection, so adding a new field that copies
	// business input breaks this test even when its value is a valid ID.
	for _, tc := range []struct {
		kind, id string
		record   any
		want     logbook.Entry
	}{
		{"meta", "project", Control{Project: Project{Title: private, Revision: 4}, Agent: "codex", Owner: run, Status: "paused"},
			logbook.Entry{ObjectID: "project", State: "paused", Reason: "paused", Level: "warn", Agent: "codex", Revision: 4, RunID: run}},
		{"runtime", "config", RuntimeConfig{Active: private, Env: map[string]string{private: private}, MCP: map[string]MCPServer{"a": {Command: private}}},
			logbook.Entry{ObjectID: "config"}},
		{"event", "ev", Entry{Event: Event{ID: "ev", Thread: "main", Source: private, Type: private, Key: private, Payload: data}, State: "pending", Attempts: 2, Ready: 18, Error: private, LastRun: run},
			logbook.Entry{ObjectID: "ev", EventID: "ev", ThreadID: "main", State: "pending", Level: "warn", Reason: "retry", Attempt: 2, DueMS: 18, RunID: run}},
		{"run", run, Run{ID: run, Thread: "main", EventID: "ev", ScriptID: "check", State: "failed", Phase: ExecuteScript, At: at, End: &end, Revision: 8,
			Agent: "bash", Model: "bash", Error: private, Session: private, ActionHash: private, Drafts: []string{private},
			ShellResult: ShellResult{ExitCode: &exit, Stdout: private, Stderr: private}},
			logbook.Entry{ObjectID: run, RunID: run, ThreadID: "main", EventID: "ev", ScriptID: "check", State: "failed", Phase: "execute", Level: "error", Reason: "script_exit", ExitCode: &exit, DurationMS: 1250, Revision: 8, Agent: "bash", Model: "bash"}},
		{"task", "task-a", Task{TaskSpec: TaskSpec{ID: "task-a", Thread: "main", Title: private, Description: private, Acceptance: private}, Status: "todo", Version: 4, Attempts: 2, ReadyMS: 50, FailureKind: FailureRateLimit, Error: private, LastEvent: "ev", Result: private},
			logbook.Entry{ObjectID: "task-a", TaskID: "task-a", ThreadID: "main", EventID: "ev", State: "todo", Level: "warn", Reason: FailureRateLimit, Revision: 4, Attempt: 2, DueMS: 50}},
		{"wakeup", "wake", Wakeup{WakeupSpec: WakeupSpec{Key: "wake", Thread: "main", SourceRunID: run, Target: WakeupTarget{Kind: "task", TaskID: "t"}, Instruction: private}, Revision: 2, Fires: 1, ReceiptID: "wr", SourceEventID: "ev", State: "fired", CheckSummary: private, LastMatchKey: private},
			logbook.Entry{ObjectID: "wake", WakeupID: "wake", ThreadID: "main", RunID: run, TaskID: "t", ReceiptID: "wr", EventID: "ev", Attempt: 1, Revision: 2, State: "fired", Reason: "fired"}},
		{"wakeup_receipt", "wr", WakeupReceipt{Key: "wake", ID: "wr", TriggerKey: private, Instruction: private, Observed: data, EventID: "ev", TaskID: "t", RunID: run, At: at, ProcessedAt: &end, Reason: "timeout", State: "consumed", Revision: 2, Sequence: 1},
			logbook.Entry{ObjectID: "wr", ReceiptID: "wr", WakeupID: "wake", TaskID: "t", RunID: run, EventID: "ev", State: "consumed", Level: "warn", Reason: "timeout", Attempt: 1, Revision: 2, DurationMS: 1250}},
		{"question", "q", Question{ID: "q", Thread: "main", TaskID: "t", Rev: 2, Request: Ask{Key: private, Context: private, Expires: &end}, Reason: private, State: "expired"},
			logbook.Entry{ObjectID: "q", QuestionID: "q", ThreadID: "main", TaskID: "t", Revision: 2, State: "expired", Reason: "expired", Level: "warn", DueMS: end.UnixMilli()}},
		{"message", "msg", Message{Thread: "main", QuestionID: "q", EventID: "ev", State: "pending", Attempts: 2, Ready: 50, Receipt: private, Text: private, Kind: private, Error: private},
			logbook.Entry{ObjectID: "msg", ThreadID: "main", QuestionID: "q", EventID: "ev", State: "pending", Attempt: 2, DueMS: 50, Level: "warn", Reason: "retry"}},
		{"operation", hash, Operation{Thread: "main", RunID: run, State: "unknown", Args: data, Key: private, Receipt: private},
			logbook.Entry{ObjectID: hash, ThreadID: "main", RunID: run, State: "unknown", Reason: "unknown", Level: "error"}},
		{"timer", "job", Timer{ID: "job", Thread: "main", Schedule: Schedule{ScriptID: "check", Key: private, Instruction: private, Version: 8}, State: "armed", DueMS: 40},
			logbook.Entry{ObjectID: "job", TimerID: "job", ThreadID: "main", ScriptID: "check", State: "armed", Revision: 8, DueMS: 40}},
		{"work", "work-a", Work{WorkSpec: WorkSpec{ID: "work-a", Thread: "main", Goal: private, Output: private, Contains: private, Execution: Execution{Provider: "claude", Model: "opus", Effort: "high", Profile: private}}, Question: "q", State: "waiting_human", Version: 2, Progress: private},
			logbook.Entry{ObjectID: "work-a", WorkID: "work-a", ThreadID: "main", QuestionID: "q", State: "waiting_human", Revision: 2, Reason: "wait_question", Agent: "claude", Model: "opus", Effort: "high"}},
		{"script", script.ID, script, logbook.Entry{ObjectID: "check", ScriptID: "check", Revision: 4, State: "disabled", Reason: "disabled"}},
		{"script_version", versionKey(script), script, logbook.Entry{ObjectID: "check", ScriptID: "check", Revision: 4, State: "disabled", Reason: "disabled"}},
		{"doc", doc.Path, doc, logbook.Entry{Revision: 5, RunID: run}},
		{"version", "5/" + doc.Path, doc, logbook.Entry{Revision: 5, RunID: run}},
		{"draft", run + "/" + doc.Path, doc, logbook.Entry{Revision: 5, RunID: run}},
		{"image", hash, Image{ID: hash, Name: private, Path: private}, logbook.Entry{ObjectID: hash}},
		{"signal", "sig-1", Signal{OriginEventID: "ev", SignalInput: SignalInput{Source: private, Key: private, Type: private, Payload: data}}, logbook.Entry{ObjectID: "sig-1", EventID: "ev"}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			tc.want.Kind, tc.want.Action = tc.kind, "save"
			if tc.want.Level == "" {
				tc.want.Level = "info"
			}
			p := reflect.New(reflect.TypeOf(tc.record))
			p.Elem().Set(reflect.ValueOf(tc.record))
			for _, v := range []any{tc.record, p.Interface()} {
				got := logFact(tc.kind, tc.id, v)
				if !reflect.DeepEqual(got, tc.want) || factState(tc.kind, v) != tc.want.State {
					t.Errorf("%T: got %+v, want %+v", v, got, tc.want)
				}
			}
		})
	}
}

func TestLogFactEventLinks(t *testing.T) {
	due := time.UnixMilli(100)
	rec := WakeupReceipt{ID: "wr", Key: "wake", EventID: "ev", Observed: map[string]any{"task_id": "bogus"}}
	for _, tc := range []struct {
		event Event
		links logbook.Entry
	}{
		{Event{Source: "runtime", Type: "task.pick", Key: "task/t/7", Payload: map[string]any{"task_id": "t", "question_id": "q", "answers": []any{"bogus"}}}, logbook.Entry{TaskID: "t", QuestionID: "q"}},
		{Event{Source: "runtime", Type: "task.pick", Key: "task/t/8", Payload: map[string]any{"task_id": "t", "wakeup": payload(WakeupReceipt{TaskID: "t", ID: "wr", Key: "wake"})}}, logbook.Entry{TaskID: "t", WakeupID: "wake", ReceiptID: "wr"}},
		{Event{Source: "scheduler", Type: "timer.due", Key: timerKey("daily", 2, due), At: due, Payload: payload(Trigger{ID: "daily", Version: 2})}, logbook.Entry{TimerID: "daily", DueMS: 100}},
		{Event{Source: "scheduler", Type: "wakeup.fired", Key: "wakeup/wr", Payload: map[string]any{"wakeup": payload(rec)}}, logbook.Entry{WakeupID: "wake", ReceiptID: "wr"}},
		{Event{Source: "question-service", Type: "question.answered", Key: "q/v1/answered", Payload: payload(Receipt{ID: "ans", Answer: Answer{QuestionID: "q", Rev: 1}})}, logbook.Entry{QuestionID: "q", ReceiptID: "ans"}},
		{Event{Source: "runtime", Type: "work.continue", Key: "work-a/v2", Payload: map[string]any{"work_id": "work-a", "version": 2}}, logbook.Entry{WorkID: "work-a"}},
		{Event{Source: "runtime", Type: "script.run", Key: "task.wait/run-" + strings.Repeat("a", 24), ScriptID: "verify", Payload: map[string]any{"verify_task_id": "t"}}, logbook.Entry{TaskID: "t", ScriptID: "verify"}},
	} {
		x := tc.event
		got := logFact("event", "ev", Entry{Event: x, State: "pending"})
		want := tc.links
		want.Kind, want.Level, want.Action, want.State, want.EventID, want.ObjectID, want.EventType = "event", "info", "save", "pending", "ev", "ev", x.Type
		if got != want {
			t.Errorf("%s: got %+v, want %+v", x.Type, got, want)
		}
		bad := x
		bad.Key += "/extra"
		link := logFact("event", "ev", Entry{Event: bad})
		if link.TaskID != "" || link.QuestionID != "" || link.WorkID != "" || link.TimerID != "" || link.ReceiptID != "" || link.WakeupID != "" {
			t.Errorf("invalid key for %s: %+v", x.Type, link)
		}
		x.Source = "ao"
		got = logFact("event", "ev", Entry{Event: x})
		if got.TaskID != "" || got.WakeupID != "" || got.WorkID != "" || got.QuestionID != "" || got.ReceiptID != "" || got.TimerID != "" {
			t.Errorf("external %s forged links: %+v", x.Type, got)
		}
	}
}

func TestLogFactCanary(t *testing.T) {
	for _, s := range []string{"SECRET_123", "sk-testABC", "ghp_abcdef", "API_KEY_123", "access-token", "BearerABC", "CANARY-TOKEN-1", "\x1b[31mred", "a\nb", "a\x00b", "work/private", "..", "x=y", strings.Repeat("x", 65)} {
		x := Execution{Provider: s, Model: s, Effort: s}
		entries := []logbook.Entry{
			logFact("run", s, Run{Agent: s, Model: s, Effort: s, Phase: s, Outcome: s, Thread: s, EventID: s, QuestionID: s, State: s, Error: s}),
			logFact("task", s, Task{Status: s, RunID: s, LastEvent: s, FailureKind: s, WaitKind: s, WakeupID: s, ResumeReceiptID: s}),
			logFact("event", s, Entry{Event: Event{Type: s, Execution: x, ScriptID: s, Thread: s, Source: s, Key: s}, State: s, TaskID: s, WorkID: s}),
			logFact("wakeup_receipt", s, WakeupReceipt{State: s, Reason: s, Key: s, RunID: s, EventID: s, TaskID: s}),
			logFact("event", "ev", Entry{Event: Event{Type: "task.pick", Key: "task/t/1", Source: "runtime", Payload: map[string]any{"task_id": "t", "question_id": s, "wakeup": map[string]any{"task_id": "t", "key": s, "receipt_id": s}}}}),
		}
		b, err := json.Marshal(entries)
		if err != nil {
			t.Fatal(err)
		}
		marker, _ := json.Marshal(s)
		if strings.Contains(string(b), string(marker)) {
			t.Errorf("leaked %q in %s", s, b)
		}
	}
}

func TestLogFactVerification(t *testing.T) {
	for _, exit := range []int{0, 1} {
		s, _ := verifyFixture(t, "exit "+strconv.Itoa(exit))
		waiting := submitVerification(t, s)
		got := logFact("task", waiting.ID, waiting)
		if got.Reason != "verify_pending" || got.EventID != waiting.VerifyEventID || got.WakeupID != waiting.WakeupID || got.ScriptID != "verify" {
			t.Fatal(got)
		}
		ev, err := s.Event(waiting.VerifyEventID)
		check(t, err)
		if link := logFact("event", ev.ID, ev); link.TaskID != waiting.ID || link.ScriptID != "verify" {
			t.Fatal(link)
		}
		runVerification(t, s, waiting, exit)
		state, reason := "done", "verify_passed"
		if exit != 0 {
			state, reason = "todo", "verify_retry"
		}
		result := currentTask(t, s, state)
		got = logFact("task", result.ID, result)
		if got.Reason != reason || got.ReceiptID == "" || got.ReceiptID != result.VerifyReceiptID || got.EventID != ev.ID {
			t.Fatal(got)
		}
	}
}

func TestLogFactRun(t *testing.T) {
	r := Run{Agent: "codex", Model: "gpt-6.3-astra", Effort: "max", Session: "native-id", State: "completed", Outcome: "ask", Tokens: 4096,
		TaskID: "t", TaskReceipt: &Task{TaskSpec: TaskSpec{ID: "t"}, Status: "waiting", WaitKind: "question", QuestionID: "q", Attempts: 3}}
	got := logFact("run", "run-1", r)
	if got.Model != r.Model || got.Agent != r.Agent || got.Effort != r.Effort || got.Outcome != "ask" || got.Tokens != 4096 || got.Attempt != 3 || got.QuestionID != "q" || got.Reason != "wait_question" {
		t.Fatal(got)
	}
	r.TaskReceipt = nil
	r.State, r.Outcome, r.Error = "failed", "", (&ProviderFailure{Kind: FailureRateLimit}).Error()
	if e := logFact("run", "run-1", r); e.Level != "error" || e.Reason != FailureRateLimit {
		t.Fatal(e)
	}
	r.Error += " extra detail"
	if e := logFact("run", "run-1", r); e.Reason != "failed" {
		t.Fatal(e)
	}
	code := 0
	r = Run{State: "completed", ShellResult: ShellResult{ExitCode: &code}}
	e := logFact("run", "run-1", &r)
	code = 1
	if e.ExitCode == nil || *e.ExitCode != 0 || e.DurationMS != 0 {
		t.Fatal(e)
	}
}
