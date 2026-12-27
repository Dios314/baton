package core

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (s *Store) Tasks(ready bool) ([]Task, error) {
	if ready {
		return readyTasks(s.db, s.clock())
	}
	return list[Task](s.db, "task", "ORDER BY seq")
}

func (s *Store) Task(id string) (Task, error) {
	return get[Task](s.db, "task", id)
}

// Match taskReserved in the same snapshot as the task and its dependencies.
// IS NOT keeps all candidates when no run owns the project or it has no task.
// Upserts preserve seq, including when multiple tasks share a creation time.
const readyTaskSQL = `AND data->>'status'='todo'
		AND COALESCE(data->>'ready_ms',0)<=?
		AND records.id IS NOT (
			SELECT r.data->>'task_id' FROM records c
			JOIN records r ON r.kind='run' AND r.id=c.data->>'owner'
			WHERE c.kind='meta' AND c.id='project'
		)
		AND NOT EXISTS (
			SELECT 1 FROM json_each(records.data,'$.depends_on') dep
			LEFT JOIN records p ON p.kind='task' AND p.id=dep.value
			WHERE p.data->>'status' IS NOT 'done'
		)
		ORDER BY data->>'priority' DESC, seq, id`

func readyTasks(q reader, now time.Time) ([]Task, error) {
	return list[Task](q, "task", readyTaskSQL, now.UnixMilli())
}

func checkTaskSpec(spec TaskSpec) error {
	if spec.Verify != "" && !identifier.MatchString(spec.Verify) {
		return invalid("invalid verify script id")
	}
	if len(spec.Title) > 1024 || len(spec.Description) > 65536 || len(spec.Acceptance) > 32768 || len(spec.DependsOn) > 512 {
		return invalid("oversize task definition")
	}
	if !identifier.MatchString(spec.ID) || !identifier.MatchString(spec.Thread) ||
		strings.TrimSpace(spec.Title) == "" || spec.Priority < 0 || spec.Priority > 100 {
		return invalid("task_id, thread_id, title and priority (0-100) required")
	}
	seen := make(map[string]bool, len(spec.DependsOn))
	for _, id := range spec.DependsOn {
		if !identifier.MatchString(id) || id == spec.ID || seen[id] {
			return invalid("invalid or duplicate dependency %q for task %q", id, spec.ID)
		}
		seen[id] = true
	}
	return nil
}

// Task edits do not change the project revision or fence a concurrent chat.
func (s *Store) taskControl(tx *sql.Tx) (Control, error) {
	if !s.workEnabled.Load() {
		return Control{}, fmt.Errorf("%w: start with -long-work", ErrPaused)
	}
	c, err := control(tx)
	if err == nil && c.Status == "frozen" {
		return c, ErrPaused
	}
	return c, err
}

func (s *Store) AddTask(spec TaskSpec) (Task, error) {
	if spec.ID == "" {
		spec.ID = ID("task")
	}
	if spec.Thread == "" {
		spec.Thread = spec.ID
	}
	var task Task
	err := s.transaction(func(tx *sql.Tx) error {
		if _, err := s.taskControl(tx); err != nil {
			return err
		}
		if err := checkTaskSpec(spec); err != nil {
			return err
		}
		old, err := get[Task](tx, "task", spec.ID)
		if err == nil {
			if fingerprint(old.TaskSpec) != fingerprint(spec) {
				return ErrConflict
			}
			task = old
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		// No existing task can reference a new ID. Only an edit can
		// introduce a cycle through another task.
		if _, err = taskPrerequisites(tx, spec); err != nil {
			return err
		}
		now := s.clock()
		task = Task{TaskSpec: spec, Status: "todo", Version: 1, CreatedAt: now, UpdatedAt: now}
		if err = bindTaskVerify(tx, &task, spec.Verify); err != nil {
			return err
		}
		return put(tx, "task", task.ID, task)
	})
	if err != nil {
		return Task{}, err
	}
	s.signal()
	return task, nil
}

// Check every reference even when an earlier prerequisite is unfinished.
func taskPrerequisites(q reader, spec TaskSpec) (bool, error) {
	done := true
	for _, id := range spec.DependsOn {
		p, err := get[Task](q, "task", id)
		if errors.Is(err, ErrMissing) {
			return false, invalid("missing dependency %q", id)
		}
		if err != nil {
			return false, err
		}
		if p.Status == "cancelled" {
			return false, invalid("cancelled dependency %q", id)
		}
		done = done && p.Status == "done"
	}
	return done, nil
}

func (s *Store) editTask(id string, version int, edit func(*sql.Tx, *Task) error) (Task, error) {
	var task Task
	err := s.transaction(func(tx *sql.Tx) error {
		c, err := s.taskControl(tx)
		if err != nil {
			return err
		}
		task, err = get[Task](tx, "task", id)
		if err != nil {
			return err
		}
		if version != task.Version || task.Status == "running" || task.RunID != "" {
			return ErrConflict
		}
		reserved, err := taskReserved(tx, c, id)
		if err != nil {
			return err
		}
		if reserved {
			return ErrConflict
		}
		if err = edit(tx, &task); err != nil {
			return err
		}
		task.Version++
		task.UpdatedAt = s.clock()
		return put(tx, "task", id, task)
	})
	if err != nil {
		return Task{}, err
	}
	s.signal()
	return task, nil
}

func (s *Store) UpdateTask(id string, patch TaskPatch) (Task, error) {
	return s.editTask(id, patch.Version, func(tx *sql.Tx, task *Task) error {
		if task.Status != "todo" && task.Status != "blocked" {
			return ErrConflict
		}
		if patch.Title == nil && patch.Description == nil && patch.Acceptance == nil && patch.DependsOn == nil && patch.Priority == nil && patch.Verify == nil {
			return invalid("empty task update")
		}
		if patch.Verify != nil {
			if err := bindTaskVerify(tx, task, *patch.Verify); err != nil {
				return err
			}
		}
		if patch.Title != nil {
			task.Title = *patch.Title
		}
		if patch.Description != nil {
			task.Description = *patch.Description
		}
		if patch.Acceptance != nil {
			task.Acceptance = *patch.Acceptance
		}
		if patch.Priority != nil {
			task.Priority = *patch.Priority
		}
		if patch.DependsOn != nil {
			task.DependsOn = *patch.DependsOn
		}
		if err := checkTaskSpec(task.TaskSpec); err != nil {
			return err
		}
		if patch.DependsOn != nil && len(task.DependsOn) > 0 {
			graph, err := loadTaskGraph(tx)
			if err != nil {
				return err
			}
			graph[id] = task
			return graph.validate(tx)
		}
		return nil
	})
}

func (s *Store) manualTask(id, action string, in TaskAction) (Task, error) {
	return s.editTask(id, in.Version, func(tx *sql.Tx, task *Task) error {
		if in.RunID != "" {
			return invalid("manual task action cannot specify run_id")
		}
		if task.LastEvent != "" && (action == "reopen" || action == "complete") {
			if err := checkOperations(tx, task.LastEvent); err != nil {
				return err
			}
		}
		switch action {
		case "complete":
			if task.Status != "todo" || task.Verify != "" {
				return ErrConflict
			}
			done, err := taskPrerequisites(tx, task.TaskSpec)
			if err != nil {
				return err
			}
			if !done {
				return ErrConflict
			}
			task.Status, task.Result, task.Error = "done", in.Result, ""
			task.Misses, task.ReadyMS, task.DraftRun = 0, 0, ""
		case "block":
			if task.Status != "todo" {
				return ErrConflict
			}
			task.Status, task.Error = "blocked", in.Result
			task.ReadyMS = 0
		case "cancel":
			if task.VerificationPending() {
				w, err := taskWakeup(tx, *task)
				if err != nil {
					return err
				}
				if err = withdrawVerifier(tx, w, "任务已取消"); err != nil {
					return err
				}
				w.State = "cancelled"
				if err = put(tx, "wakeup", w.Key, w); err != nil {
					return err
				}
			} else if task.Status != "todo" && task.Status != "blocked" {
				return ErrConflict
			}
			if err := checkTaskDependents(tx, id, true); err != nil {
				return err
			}
			task.Status, task.Result = "cancelled", in.Result
			task.ReadyMS, task.DraftRun = 0, ""
		case "reopen":
			if task.Status != "done" && task.Status != "blocked" && task.Status != "cancelled" {
				return ErrConflict
			}
			if task.Status == "done" {
				if err := checkTaskDependents(tx, id, false); err != nil {
					return err
				}
			}
			if _, err := taskPrerequisites(tx, task.TaskSpec); err != nil {
				return err
			}
			task.Status, task.Misses, task.ReadyMS = "todo", 0, 0
			task.resetVerification()
			task.Result, task.Error = "", ""
		default:
			return invalid("unknown manual task action %q", action)
		}
		if err := withdrawPendingResume(tx, *task, s.clock()); err != nil {
			return err
		}
		task.clearFailure()
		task.clearWait()
		return nil
	})
}

// Cancelled dependents no longer require their prerequisites. Reopening one
// rechecks them, so a cancelled chain must be restored from the root first.
func checkTaskDependents(q reader, id string, cancelling bool) error {
	dependents, err := list[Task](q, "task", `AND data->>'status'!='cancelled'
		AND (? OR data->>'status' IN ('done','running','waiting') OR id IN (
 SELECT data->>'task_id' FROM records WHERE kind='run' AND data->>'state'='running' AND data->>'task_id' IS NOT NULL
))
		AND EXISTS (SELECT 1 FROM json_each(records.data,'$.depends_on') WHERE value=?)
		LIMIT 1`, cancelling, id)
	if err != nil {
		return err
	}
	if len(dependents) > 0 {
		return fmt.Errorf("%w: task %q depends on %q", ErrConflict, dependents[0].ID, id)
	}
	return nil
}

type taskGraph map[string]*Task

func loadTaskGraph(q reader) (taskGraph, error) {
	// Read the record key alongside the decoded task so a malformed snapshot
	// cannot silently replace another node when the graph is indexed.
	rows, err := q.Query("SELECT id,data FROM records WHERE kind='task'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	graph := taskGraph{}
	for rows.Next() {
		var id string
		var raw []byte
		var task Task
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if err := decodeRecord(raw, &task); err != nil || task.ID != id {
			return nil, invalid("invalid task record %q", id)
		}
		graph[id] = &task
	}
	return graph, rows.Err()
}

func (graph taskGraph) validate(q reader) error {
	const (
		visiting = 1
		visited  = 2
	)
	state := make(map[string]int, len(graph))
	var visit func(*Task) error
	visit = func(task *Task) error {
		switch state[task.ID] {
		case visiting:
			return invalid("dependency cycle at task %q", task.ID)
		case visited:
			return nil
		}
		state[task.ID] = visiting
		for _, id := range task.DependsOn {
			p := graph[id]
			if p == nil || p.Status == "cancelled" && task.Status != "cancelled" {
				return invalid("missing or cancelled dependency %q", id)
			}
			if task.Status == "done" && p.Status != "done" {
				return invalid("unfinished dependency %q for completed task %q", id, task.ID)
			}
			if err := visit(p); err != nil {
				return err
			}
		}
		// A wait also prevents progress, but unlike a prerequisite it can
		// explicitly observe a cancellation or a blocked task.
		if task.WakeupID != "" {
			w, err := taskWakeup(q, *task)
			if err != nil {
				return err
			}
			for _, id := range taskWaitIDs(w.Trigger) {
				if graph[id] == nil {
					return invalid("missing wait target %q", id)
				}
				if err := visit(graph[id]); err != nil {
					return err
				}
			}
		}
		state[task.ID] = visited
		return nil
	}
	for _, task := range graph {
		if err := visit(task); err != nil {
			return err
		}
	}
	return nil
}

func (t Task) validateWait() error {
	if t.Status == "waiting" {
		question := t.WaitKind == "question" && t.QuestionID != "" && t.WakeupID == ""
		wakeup := t.WaitKind == "wakeup" && identifier.MatchString(t.WakeupID) && t.QuestionID == ""
		if (!question && !wakeup) || t.ResumeReceiptID != "" || t.ReadyMS != 0 {
			return invalid("invalid wait for task %q", t.ID)
		}
	} else if t.WaitKind != "" || t.WakeupID != "" {
		return invalid("unexpected wait for task %q", t.ID)
	}
	if t.ResumeReceiptID != "" && (t.Status != "todo" || t.QuestionID != "" || !identifier.MatchString(t.ResumeReceiptID)) {
		return invalid("invalid resume for task %q", t.ID)
	}
	if t.QuestionID != "" && (t.Status == "done" || t.Status == "cancelled") {
		return invalid("unexpected question for task %q", t.ID)
	}
	return nil
}

// Snapshots cannot carry a running task or transfer a lease to another host.
func validateTasks(q reader) error {
	graph, err := loadTaskGraph(q)
	if err != nil {
		return err
	}
	for _, task := range graph {
		if err := checkTaskSpec(task.TaskSpec); err != nil {
			return err
		}
		if task.Version < 1 || task.Attempts < 0 || task.Misses < 0 || task.TransientFailures < 0 || task.TransientFailures > transientFailureLimit || task.RunID != "" {
			return invalid("invalid task version, counters or lease for %q", task.ID)
		}
		switch task.Status {
		case "todo", "blocked", "done", "cancelled", "waiting":
		default:
			return invalid("invalid task status %q", task.Status)
		}
		if err := task.validateWait(); err != nil {
			return err
		}
		if err := validateTaskVerification(q, *task); err != nil {
			return err
		}
		if task.ResumeReceiptID != "" {
			if _, err := taskResumeReceipt(q, *task); err != nil {
				return err
			}
		}
		if task.QuestionID != "" {
			question, err := get[Question](q, "question", task.QuestionID)
			if err != nil || !identifier.MatchString(task.QuestionID) || question.ID != task.QuestionID ||
				question.Thread != task.Thread || task.Status == "waiting" && question.State != "open" {
				return invalid("invalid question for task %q", task.ID)
			}
		}
	}
	return graph.validate(q)
}
