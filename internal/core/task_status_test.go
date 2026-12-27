package core

import (
	"testing"
	"time"
)

func TestTaskStatusAcrossReservationAndPause(t *testing.T) {
	s, _ := taskFixture(t)
	dep := addStoredTask(t, s, "dep", 70, "one")
	verify := func(pending, tasks, blocked int, busy bool) {
		t.Helper()
		st, err := s.Status()
		check(t, err)
		if st.Pending != pending || st.PendingTasks != tasks || st.PendingTotal() != pending+tasks || st.BlockedTasks != blocked || (st.Owner != "") != busy {
			t.Fatalf("wrong counts: %+v", st)
		}
	}
	verify(0, 2, 0, false)
	actOnStoredTask(t, s, dep, "block")
	verify(0, 1, 1, false)
	_, _, run, err := s.claimFor("codex", time.Minute, taskHost{}.Agents())
	check(t, err)
	if run.TaskID != "one" {
		t.Fatal(run)
	}
	verify(0, 0, 1, true)
	push(t, s, "any", "next")
	verify(1, 0, 1, true)
	check(t, s.Control("pause"))
	verify(1, 1, 1, false)
	data, err := s.Export()
	check(t, err)
	clone, err := Import(t.TempDir(), data)
	check(t, err)
	defer clone.Close()
	s = clone
	verify(1, 1, 1, false)
}
