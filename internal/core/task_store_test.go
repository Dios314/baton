package core

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func addStoredTask(t *testing.T, s *Store, id string, priority int, deps ...string) Task {
	t.Helper()
	task, err := s.AddTask(TaskSpec{ID: id, Title: id, Priority: priority, DependsOn: deps})
	check(t, err)
	return task
}

func actOnStoredTask(t *testing.T, s *Store, task Task, action string) Task {
	t.Helper()
	next, err := s.manualTask(task.ID, action, TaskAction{Version: task.Version, Result: "note"})
	check(t, err)
	if next.Version != task.Version+1 || next.ID != task.ID || !next.UpdatedAt.Equal(s.clock()) {
		t.Fatalf("%s: %+v -> %+v", action, task, next)
	}
	return next
}

func checkStoredTaskIDs(t *testing.T, s *Store, ready bool, want ...string) {
	t.Helper()
	tasks, err := s.Tasks(ready)
	check(t, err)
	var ids []string
	for _, task := range tasks {
		ids = append(ids, task.ID)
	}
	if tasks == nil || !slices.Equal(ids, want) {
		t.Fatalf("Tasks(%t) = %#v, want %v", ready, tasks, want)
	}
}

func TestTaskStorePersistenceAndReplay(t *testing.T) {
	s, now := testStore(t)
	checkStoredTaskIDs(t, s, false)
	checkStoredTaskIDs(t, s, true)
	if _, err := s.Task("missing"); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	s.EnableWork(true)
	spec := TaskSpec{Title: "title", Description: "details", Acceptance: "ok"}
	task, err := s.AddTask(spec)
	check(t, err)
	if !strings.HasPrefix(task.ID, "task-") || task.Thread != task.ID || task.Status != "todo" ||
		task.Version != 1 || !task.CreatedAt.Equal(*now) || !task.UpdatedAt.Equal(*now) {
		t.Fatal(task)
	}
	*now = now.Add(time.Second)
	done := actOnStoredTask(t, s, task, "complete")
	if done.Status != "done" || done.Result != "note" || done.CreatedAt != task.CreatedAt {
		t.Fatal(done)
	}
	check(t, s.Close())
	reopened, err := Open(s.dir)
	check(t, err)
	defer reopened.Close()
	reopened.EnableWork(true)
	spec.ID, spec.DependsOn = task.ID, []string{}
	replay, err := reopened.AddTask(spec)
	check(t, err)
	if !reflect.DeepEqual(replay, done) {
		t.Fatalf("replay reset task: %+v", replay)
	}
	spec.Acceptance = "changed"
	if _, err := reopened.AddTask(spec); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	checkStoredTaskIDs(t, reopened, false, task.ID)
	checkStoredTaskIDs(t, reopened, true)
}

func TestTaskStoreWriteGuardsAndSignals(t *testing.T) {
	s, _ := testStore(t)
	rejectWrites := func() {
		t.Helper()
		_, add := s.AddTask(TaskSpec{ID: "new", Title: "new"})
		_, edit := s.UpdateTask("a", TaskPatch{Version: 1})
		_, act := s.manualTask("a", "block", TaskAction{Version: 1})
		for _, err := range []error{add, edit, act} {
			if !errors.Is(err, ErrPaused) {
				t.Fatalf("write without permission: %v", err)
			}
		}
	}
	rejectWrites()
	s.EnableWork(true)
	check(t, s.Control("pause"))
	before, err := s.Info()
	check(t, err)
	requireWake := func() {
		t.Helper()
		select {
		case <-s.wake:
		default:
			t.Fatal("missing signal")
		}
	}
	requireWake() // Drain the pause notification.
	task := addStoredTask(t, s, "a", 1)
	requireWake()
	title, desc, acceptance, priority := "b", "details", "expected", 0
	task, err = s.UpdateTask(task.ID, TaskPatch{Version: task.Version, Title: &title,
		Description: &desc, Acceptance: &acceptance, Priority: &priority})
	check(t, err)
	requireWake()
	if task.Title != title || task.Description != desc || task.Acceptance != acceptance || task.Priority != 0 || task.Version != 2 {
		t.Fatal(task)
	}
	task = actOnStoredTask(t, s, task, "block")
	requireWake()
	after, err := s.Info()
	check(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("task edits changed project control: %+v", after)
	}
	after.Status = "frozen"
	check(t, s.transaction(func(tx *sql.Tx) error { return save(tx, after) }))
	rejectWrites()
	current, err := s.Task(task.ID)
	check(t, err)
	if !reflect.DeepEqual(task, current) {
		t.Fatal(current)
	}
	checkStoredTaskIDs(t, s, false, "a")
}

func TestTaskStoreAddDuringChat(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	infos := chatInfos()
	event, err := s.Chat(ChatInput{Key: "request", Text: "plan"}, infos)
	check(t, err)
	host := &chatHost{infos: infos, fn: func(turn Turn, tools *Tools) (Output, error) {
		_, err := s.AddTask(TaskSpec{ID: "chat-task", Thread: turn.Event.Thread, Title: "plan"})
		return Output{Outcome: "send", Message: "ok"}, err
	}}
	if !stepHost(t, s, host) {
		t.Fatal("chat did not run")
	}
	stored, err := s.Event(event.ID)
	check(t, err)
	if stored.State != "consumed" {
		t.Fatal(stored)
	}
	checkStoredTaskIDs(t, s, true, "chat-task")
}

func TestTaskStoreDependencyValidationAndRollback(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	a := addStoredTask(t, s, "a", 0)
	b := addStoredTask(t, s, "b", 100, a.ID)
	c := addStoredTask(t, s, "c", 50, a.ID, b.ID)
	actOnStoredTask(t, s, addStoredTask(t, s, "x", 0), "cancel")
	for _, spec := range []TaskSpec{
		{ID: "d", Title: " \t "}, {ID: "../d", Title: "d"}, {Thread: "/bad", Title: "d"},
		{Title: "d", Priority: -1}, {Title: "d", Priority: 101},
		{ID: "d", Title: "d", DependsOn: []string{"d"}},
		{Title: "d", DependsOn: []string{"a", "a"}},
		{Title: "d", DependsOn: []string{"b", "missing"}},
		{Title: "d", DependsOn: []string{"a", "x"}},
	} {
		if _, err := s.AddTask(spec); !errors.Is(err, ErrInvalid) {
			t.Fatalf("AddTask(%+v): %v", spec, err)
		}
	}
	change := "should roll back"
	for _, deps := range [][]string{{"a"}, {"b"}, {"c"}, {"x"}, {"missing"}, {"b", "b"}} {
		if _, err := s.UpdateTask("a", TaskPatch{Version: 1, Title: &change, DependsOn: &deps}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("deps %v: %v", deps, err)
		}
	}
	blank, high := " ", 101
	for _, patch := range []TaskPatch{{Version: 1, Title: &blank}, {Version: 1, Priority: &high}} {
		if _, err := s.UpdateTask("a", patch); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if _, err := s.manualTask("a", "cancel", TaskAction{Version: 1}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	stored, err := s.Task("a")
	check(t, err)
	if !reflect.DeepEqual(stored, a) {
		t.Fatalf("failed edits persisted: %+v", stored)
	}
	if _, err := s.manualTask("c", "complete", TaskAction{Version: 1}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	checkStoredTaskIDs(t, s, true, "a")
	a = actOnStoredTask(t, s, a, "complete")
	checkStoredTaskIDs(t, s, true, "b")
	b = actOnStoredTask(t, s, b, "complete")
	checkStoredTaskIDs(t, s, true, "c")
	if _, err = s.manualTask("a", "reopen", TaskAction{Version: a.Version}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	actOnStoredTask(t, s, b, "reopen")
	actOnStoredTask(t, s, a, "reopen")
	checkStoredTaskIDs(t, s, true, "a")
	empty := []string{}
	c, err = s.UpdateTask("c", TaskPatch{Version: c.Version, DependsOn: &empty})
	check(t, err)
	if len(c.DependsOn) != 0 || c.Priority != 50 {
		t.Fatal(c)
	}
	checkStoredTaskIDs(t, s, true, "c", "a")
	check(t, validateTasks(s.db))
}

func TestTaskStoreReadyOrderAndBoundary(t *testing.T) {
	s, now := testStore(t)
	s.EnableWork(true)
	addStoredTask(t, s, "low", 1)
	z := addStoredTask(t, s, "z", 20)
	addStoredTask(t, s, "a", 20)
	delayed := addStoredTask(t, s, "high", 100)
	delayed.ReadyMS = now.Add(time.Millisecond).UnixMilli()
	check(t, s.transaction(func(tx *sql.Tx) error {
		return put(tx, "task", delayed.ID, delayed)
	}))
	actOnStoredTask(t, s, addStoredTask(t, s, "blocked", 30), "block")
	actOnStoredTask(t, s, addStoredTask(t, s, "cancelled", 40), "cancel")
	title := "updated"
	_, err := s.UpdateTask(z.ID, TaskPatch{Version: z.Version, Title: &title})
	check(t, err)
	checkStoredTaskIDs(t, s, true, "z", "a", "low")
	*now = now.Add(time.Millisecond)
	checkStoredTaskIDs(t, s, true, "high", "z", "a", "low")
	check(t, s.transaction(func(tx *sql.Tx) error {
		tasks, err := readyTasks(tx, *now)
		if err == nil && (len(tasks) != 4 || tasks[0].ID != "high") {
			return fmt.Errorf("unexpected transaction view: %+v", tasks)
		}
		return err
	}))
}

func TestTaskStoreConcurrentWriters(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	const writers = 12
	race := func(write func(int) error, wantSuccess int) {
		t.Helper()
		start := make(chan struct{})
		errs := make([]error, writers)
		var wg sync.WaitGroup
		for i := range writers {
			wg.Go(func() {
				<-start
				errs[i] = write(i)
			})
		}
		close(start)
		wg.Wait()
		success := 0
		for _, err := range errs {
			if err == nil {
				success++
			} else if !errors.Is(err, ErrConflict) {
				t.Fatal(err)
			}
		}
		if success != wantSuccess {
			t.Fatalf("%d successful writes, want %d", success, wantSuccess)
		}
	}
	race(func(int) error {
		_, err := s.AddTask(TaskSpec{ID: "shared", Title: "start"})
		return err
	}, writers)
	checkStoredTaskIDs(t, s, false, "shared")
	race(func(i int) error {
		title := fmt.Sprint(i)
		_, err := s.UpdateTask("shared", TaskPatch{Version: 1, Title: &title})
		return err
	}, 1)
	race(func(int) error {
		_, err := s.manualTask("shared", "complete", TaskAction{Version: 2})
		return err
	}, 1)
	task, err := s.Task("shared")
	check(t, err)
	if task.Status != "done" || task.Version != 3 || task.Title == "start" {
		t.Fatal(task)
	}
}

func TestTaskStoreConcurrentDependencyEdits(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	addStoredTask(t, s, "a", 1)
	addStoredTask(t, s, "b", 1)

	// Both edits are valid in isolation. Exactly one must see the other
	// committed edge and reject the resulting cycle.
	start := make(chan struct{})
	results := make(chan error, 2)
	for id, dep := range map[string]string{"a": "b", "b": "a"} {
		go func() {
			<-start
			_, err := s.UpdateTask(id, TaskPatch{Version: 1, DependsOn: &[]string{dep}})
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, ErrInvalid) {
		t.Fatalf("concurrent edits: %v, %v", first, second)
	}
	check(t, validateTasks(s.db))
	ready, err := s.Tasks(true)
	check(t, err)
	if len(ready) != 1 || ready[0].Version != 1 {
		t.Fatalf("expected one unchanged root: %+v", ready)
	}
}

func TestTaskStoreManualTransitions(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	task := addStoredTask(t, s, "a", 1)
	for _, version := range []int{0, 2} {
		if _, err := s.UpdateTask(task.ID, TaskPatch{Version: version}); !errors.Is(err, ErrConflict) {
			t.Fatalf("edit version %d: %v", version, err)
		}
		if _, err := s.manualTask(task.ID, "complete", TaskAction{Version: version}); !errors.Is(err, ErrConflict) {
			t.Fatalf("complete version %d: %v", version, err)
		}
	}
	if _, err := s.manualTask(task.ID, "release", TaskAction{Version: 1}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.manualTask(task.ID, "complete", TaskAction{Version: 1, RunID: "run"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	task = actOnStoredTask(t, s, task, "block")
	if task.Status != "blocked" {
		t.Fatal(task)
	}
	if _, err := s.manualTask(task.ID, "complete", TaskAction{Version: task.Version}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	desc := "clarified"
	task, err := s.UpdateTask(task.ID, TaskPatch{Version: task.Version, Description: &desc})
	check(t, err)
	if task.Status != "blocked" || task.Description != desc {
		t.Fatal(task)
	}
	task.Attempts, task.Misses, task.ReadyMS = 8, 2, s.clock().Add(time.Hour).UnixMilli()
	task.Result, task.Error, task.QuestionID = "old", "failed", "q"
	check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "task", task.ID, task) }))
	task = actOnStoredTask(t, s, task, "reopen")
	if task.Status != "todo" || task.Attempts != 8 || task.Misses != 0 || task.ReadyMS != 0 ||
		task.Result != "" || task.Error != "" || task.QuestionID != "" {
		t.Fatal(task)
	}
	for _, action := range []string{"cancel", "complete"} {
		task = actOnStoredTask(t, s, task, action)
		if _, err = s.UpdateTask(task.ID, TaskPatch{Version: task.Version}); !errors.Is(err, ErrConflict) {
			t.Fatalf("editing %s: %v", task.Status, err)
		}
		task = actOnStoredTask(t, s, task, "reopen")
		checkStoredTaskIDs(t, s, true, task.ID)
	}
	for _, status := range []string{"running", "todo"} {
		task.Status = status
		if status == "todo" {
			task.RunID = "lease"
		}
		check(t, s.transaction(func(tx *sql.Tx) error { return put(tx, "task", task.ID, task) }))
		if _, err = s.UpdateTask(task.ID, TaskPatch{Version: task.Version}); !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
		for _, action := range []string{"complete", "cancel", "reopen", "block"} {
			if _, err = s.manualTask(task.ID, action, TaskAction{Version: task.Version}); !errors.Is(err, ErrConflict) {
				t.Fatalf("%s leased %s task: %v", action, status, err)
			}
		}
	}
}

func TestTaskStoreCancelledChain(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	parent := addStoredTask(t, s, "p", 1)
	child := addStoredTask(t, s, "c", 1, parent.ID)
	child = actOnStoredTask(t, s, child, "cancel")
	parent = actOnStoredTask(t, s, parent, "cancel")
	check(t, validateTasks(s.db))
	if _, err := s.manualTask(child.ID, "reopen", TaskAction{Version: child.Version}); err == nil {
		t.Fatal("reopened child with a cancelled prerequisite")
	}
	actOnStoredTask(t, s, parent, "reopen")
	actOnStoredTask(t, s, child, "reopen")
	checkStoredTaskIDs(t, s, true, parent.ID)
}

func TestTaskStoreSnapshotValidation(t *testing.T) {
	s, _ := testStore(t)
	s.EnableWork(true)
	check(t, validateTasks(s.db))
	a := addStoredTask(t, s, "a", 1)
	b := addStoredTask(t, s, "b", 2, "a")
	addStoredTask(t, s, "c", 3, "a", "b")
	check(t, validateTasks(s.db))
	for name, change := range map[string]func(*Task){
		"key mismatch":    func(v *Task) { v.ID = "other" },
		"thread":          func(v *Task) { v.Thread = "bad/id" },
		"version":         func(v *Task) { v.Version = 0 },
		"attempts":        func(v *Task) { v.Attempts = -1 },
		"invalid state":   func(v *Task) { v.Status = "unknown" },
		"running":         func(v *Task) { v.Status = "running" },
		"orphan lease":    func(v *Task) { v.RunID = "run" },
		"orphan question": func(v *Task) { v.QuestionID = "missing" },
		"no question":     func(v *Task) { v.Status = "waiting" },
		"self":            func(v *Task) { v.DependsOn = []string{"a"} },
		"cycle":           func(v *Task) { v.DependsOn = []string{"c"} },
		"missing":         func(v *Task) { v.DependsOn = []string{"missing"} },
		"cancelled":       func(v *Task) { v.Status = "cancelled" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := a
			change(&bad)
			err := s.transaction(func(tx *sql.Tx) error {
				if err := put(tx, "task", a.ID, bad); err != nil {
					return err
				}
				return validateTasks(tx)
			})
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("invalid snapshot: %+v, got %v", bad, err)
			}
		})
	}
	b.Status = "done"
	err := s.transaction(func(tx *sql.Tx) error {
		if err := put(tx, "task", b.ID, b); err != nil {
			return err
		}
		return validateTasks(tx)
	})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("completed before dependency: %v", err)
	}
	b.Status, b.QuestionID = "waiting", "q"
	check(t, s.transaction(func(tx *sql.Tx) error {
		if err := put(tx, "question", "q", Question{ID: "q", Thread: b.Thread, State: "open"}); err != nil {
			return err
		}
		if err := put(tx, "task", b.ID, b); err != nil {
			return err
		}
		return validateTasks(tx)
	}))
}
