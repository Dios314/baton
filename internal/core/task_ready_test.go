package core

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestTaskReadyExcludesOnlyReservedPick(t *testing.T) {
	s, _ := taskFixture(t)
	addStoredTask(t, s, "z", 20)
	addStoredTask(t, s, "a", 20)
	addStoredTask(t, s, "dependent", 100, "z")
	checkStoredTaskIDs(t, s, true, "z", "a", "one")

	_, e, r, err := s.claimFor("codex", time.Minute, taskHost{}.Agents())
	check(t, err)
	if e.Type != "task.pick" || r.TaskID != "z" || e.TaskID != r.TaskID {
		t.Fatalf("unexpected pick: %+v", r)
	}
	picked, err := s.Task(r.TaskID)
	check(t, err)
	if picked.Status != "todo" || picked.RunID != "" || picked.LastEvent != e.ID {
		t.Fatalf("expected reservation before claim: %+v", picked)
	}
	if _, err := s.ActTask(picked.ID, "block", TaskAction{Version: picked.Version}); !errors.Is(err, ErrConflict) {
		t.Fatalf("manual edit of reserved task: %v", err)
	}
	checkStoredTaskIDs(t, s, false, "one", "z", "a", "dependent")
	checkStoredTaskIDs(t, s, true, "a", "one")

	tools := &Tools{s: s, token: r}
	check(t, tools.BeginExternal())
	defer tools.BindSession(t.Context(), Turn{RunID: r.ID, Event: e.Event, Task: &picked}, nil)()
	claimed, err := s.ClaimTask(TaskClaim{RunID: r.ID, ID: picked.ID})
	check(t, err)
	if claimed.Status != "running" || claimed.RunID != r.ID {
		t.Fatal(claimed)
	}
	checkStoredTaskIDs(t, s, true, "a", "one")
}

func TestTaskRetryClaimClearsDelayAndError(t *testing.T) {
	s, now := taskFixture(t)
	r, closeSession := leaseTask(t, s)
	retry, err := s.ActTask("one", "release", TaskAction{RunID: r.ID})
	closeSession()
	check(t, err)
	if retry.Status != "todo" || retry.ReadyMS <= now.UnixMilli() || retry.Error == "" || retry.Misses != 1 || retry.Attempts != 1 {
		t.Fatalf("expected delayed retry: %+v", retry)
	}
	checkStoredTaskIDs(t, s, true)
	*now = time.UnixMilli(retry.ReadyMS)
	checkStoredTaskIDs(t, s, true, "one")
	_, closeRetry := leaseTask(t, s)
	defer closeRetry()
	running := currentTask(t, s, "running")
	if running.ReadyMS != 0 || running.Error != "" || running.Misses != retry.Misses || running.Attempts != retry.Attempts+1 {
		t.Fatalf("unexpected retry state after claim: %+v", running)
	}
}

func TestTaskPickSkipsStaleAnswerWithoutDecodingWholeQueue(t *testing.T) {
	s, _ := taskFixture(t)
	stale := addStoredTask(t, s, "stale", 100)
	stale.QuestionID = "q"
	addStoredTask(t, s, "next", 50)
	check(t, s.transaction(func(tx *sql.Tx) error {
		q := Question{ID: stale.QuestionID, TaskID: stale.ID, Thread: stale.Thread, State: "answered",
			Reply: &Receipt{}, Refs: map[string]int64{"work/missing": 1}}
		if err := put(tx, "question", q.ID, q); err != nil {
			return err
		}
		if err := put(tx, "task", stale.ID, stale); err != nil {
			return err
		}
		// A decode error below the winning candidate exposes an unbounded read.
		_, err := tx.Exec(`UPDATE records SET data=json_set(data,'$.attempts','invalid') WHERE kind='task' AND id='one'`)
		return err
	}))
	if _, err := s.Task("one"); err == nil {
		t.Fatal("expected undecodable low priority task")
	}
	_, _, r, err := s.claimFor("codex", time.Minute, taskHost{}.Agents())
	check(t, err)
	blocked, err := s.Task(stale.ID)
	check(t, err)
	if r.TaskID != "next" || blocked.Status != "blocked" || blocked.Attempts != 0 {
		t.Fatalf("picked %q, stale task %+v", r.TaskID, blocked)
	}
}
