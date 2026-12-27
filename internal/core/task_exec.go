package core

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// One live Run per project. Selecting a candidate and acquiring the project
// lease are atomic. Only an explicit claim grants the right to finish it.
func taskReserved(q reader, c Control, id string) (bool, error) {
	if c.Owner == "" {
		return false, nil
	}
	r, err := get[Run](q, "run", c.Owner)
	return r.TaskID == id, err
}

func saveTask(tx *sql.Tx, t Task, now time.Time) (Task, error) {
	t.Version++
	t.UpdatedAt = now
	return t, put(tx, "task", t.ID, t)
}

func queueTaskBlocked(tx *sql.Tx, t Task, now time.Time) error {
	key := t.LastEvent
	if key == "" {
		// Older question records may have no associated pick event.
		key = t.QuestionID
	}
	return queueMessage(tx, Message{ID: "blocked-" + key, Thread: t.Thread, EventID: t.LastEvent,
		Kind: "message", Text: "任务 " + t.ID + " 已阻塞 · " + t.Error, At: now})
}

// Materialize a single delivery only when the inbox is idle. Unlike submitted
// user events, task deliveries are disposable. A new run re-reads SQLite.
func nextTaskEvent(tx *sql.Tx, c Control, now time.Time) (Entry, error) {
	for {
		// A stale answer blocks its task, so the next query advances in order.
		ready, err := list[Task](tx, "task", readyTaskSQL+" LIMIT 1", now.UnixMilli())
		if err != nil || len(ready) == 0 {
			return Entry{}, err
		}
		t := ready[0]
		payloadData := map[string]any{"task_id": t.ID, "attempt": t.Attempts + 1}
		if t.ResumeReceiptID != "" {
			receipt, err := taskResumeReceipt(tx, t)
			if err != nil {
				return Entry{}, err
			}
			// A follow-up attempt receives the original trigger evidence. Delivery
			// metadata on the durable receipt can refer to a different attempt.
			receipt.EventID, receipt.RunID, receipt.State, receipt.ProcessedAt = "", "", "pending", nil
			payloadData["wakeup"] = payload(receipt)
		} else if t.QuestionID != "" {
			q, err := get[Question](tx, "question", t.QuestionID)
			if err != nil {
				return Entry{}, err
			}
			valid, err := q.validRefs(tx)
			if err != nil {
				return Entry{}, err
			}
			if !valid || q.TaskID != t.ID || q.State != "answered" || q.Reply == nil {
				t.Status, t.Error = "blocked", "答复所依赖的材料已更新，需重新核对"
				if err = queueTaskBlocked(tx, t, now); err != nil {
					return Entry{}, err
				}
				if _, err = saveTask(tx, t, now); err != nil {
					return Entry{}, err
				}
				continue
			}
			payloadData["question_id"] = q.ID
			payloadData["answers"] = q.Reply.Choices
		}
		e, err := enqueue(tx, Event{ProjectID: c.ID, Thread: t.Thread, Type: "task.pick", Source: "runtime", Key: fmt.Sprintf("task/%s/%d", t.ID, t.Version), Payload: payloadData}, now)
		if err != nil {
			return Entry{}, err
		}
		if e.State != "pending" || e.Attempts != 0 {
			return Entry{}, ErrConflict
		}
		e.TaskID = t.ID
		e.DraftRun = t.DraftRun
		t.Attempts++
		t.LastEvent = e.ID
		if _, err = saveTask(tx, t, now); err != nil {
			return Entry{}, err
		}
		return e, put(tx, "event", e.ID, e)
	}
}

func (s *Store) ClaimTask(in TaskClaim) (Task, error) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	sess, err := s.live(in.RunID)
	if err != nil {
		return Task{}, err
	}
	r := sess.tools.token
	if r.TaskID == "" || in.ID != "" && r.TaskID != in.ID {
		return Task{}, ErrConflict
	}
	var task Task
	err = s.transaction(func(tx *sql.Tx) error {
		if _, err := s.guard(tx, r); err != nil {
			return err
		}
		t, err := get[Task](tx, "task", r.TaskID)
		if err != nil {
			return err
		}
		if t.LastEvent != r.EventID {
			return ErrFenced
		}
		if t.Status == "running" && t.RunID == r.ID {
			task = t
			return nil
		}
		if t.Status != "todo" || t.RunID != "" {
			return ErrConflict
		}
		t.RunID, t.Status = r.ID, "running"
		t.ReadyMS, t.Error, t.FailureKind = 0, "", ""
		task, err = saveTask(tx, t, s.clock())
		return err
	})
	if err == nil {
		sess.tools.taskClaimed = true
		sess.turn.Task = &task
	}
	return task, err
}

// Complete and release use the session's transactional material collector.
// Repeating a terminal action returns its original receipt, even when the
// task has already been reopened, and never applies it to a later owner.
func (s *Store) ActTask(id, action string, in TaskAction) (Task, error) {
	if !identifier.MatchString(id) || len(in.Result) > 8192 || action != "complete" && in.Result != "" {
		return Task{}, ErrInvalid
	}
	if in.RunID == "" {
		if action == "release" {
			return Task{}, ErrConflict
		}
		return s.manualTask(id, action, in)
	}
	if in.Version != 0 || action != "complete" && action != "release" {
		return Task{}, ErrInvalid
	}
	return s.submitTaskAction(in.RunID, RunAction{Action: "task." + action, TaskID: id, Summary: in.Result})
}

func (s *Store) submitTaskAction(runID string, a RunAction) (Task, error) {
	r, err := s.Submit(runID, a)
	if err != nil {
		return Task{}, err
	}
	if r.TaskReceipt == nil || r.TaskReceipt.ID != a.TaskID {
		return Task{}, ErrConflict
	}
	return *r.TaskReceipt, nil
}

const taskMissLimit = 3

// The counter is bounded even if a provider exits without claiming. The next
// run inspects the project before doing work. Unknown connector writes must
// be reconciled first, irrespective of the remaining number of attempts.
func deferTask(tx *sql.Tx, t Task, e Entry, reason string, now time.Time, failure taskFailure) (Task, error) {
	if t.LastEvent != e.ID || t.Status != "todo" && t.Status != "running" {
		return Task{}, ErrFenced
	}
	if err := checkOperations(tx, e.ID); err != nil {
		if !errors.Is(err, ErrConflict) {
			return Task{}, err
		}
		failure = taskFailure{kind: failureOperation}
	}
	t.RunID, t.Error, t.DraftRun, t.Status = "", reason, e.DraftRun, "todo"
	t.retryAfter(failure, now)
	if t.Status == "blocked" {
		if err := queueTaskBlocked(tx, t, now); err != nil {
			return Task{}, err
		}
	}
	return saveTask(tx, t, now)
}

func abandonTask(tx *sql.Tx, e Entry, reason string, now time.Time, failure taskFailure) error {
	t, err := get[Task](tx, "task", e.TaskID)
	if err != nil {
		return err
	}
	if t, err = deferTask(tx, t, e, reason, now, failure); err != nil {
		return err
	}
	e.State, e.Error = "suppressed", t.Error
	return put(tx, "event", e.ID, e)
}

func settleTask(tx *sql.Tx, r *Run, e Entry, out Output, q Question, now time.Time) error {
	t, err := get[Task](tx, "task", e.TaskID)
	if err != nil {
		return err
	}
	if t.LastEvent != e.ID || r.TaskID != t.ID {
		return ErrFenced
	}
	claimed := t.RunID == r.ID && t.Status == "running"
	if !claimed && (out.taskAction != "" || out.Outcome == "ask") {
		return ErrConflict
	}
	if err = checkOperations(tx, e.ID); err != nil {
		return err
	}
	t.RunID, t.Error, t.DraftRun, t.ReadyMS = "", "", "", 0
	switch {
	case out.Outcome == "ask":
		if q.State != "open" || q.TaskID != "" || q.WorkID != "" {
			return ErrConflict
		}
		q.TaskID = t.ID
		t.clearWait()
		t.Status, t.WaitKind, t.QuestionID, t.Misses = "waiting", "question", q.ID, 0
		if err = saveQuestion(tx, q, now); err != nil {
			return err
		}
	case out.taskAction == "task.wait":
		if out.wait == nil {
			return ErrInvalid
		}
		if err = startTaskWait(tx, &t, *r, *out.wait, now, false); err != nil {
			return err
		}
	case out.taskAction == "task.complete":
		t.clearWait()
		t.Result, t.Misses = strings.TrimSpace(out.taskResult), 0
		if t.Verify != "" {
			err = startTaskVerification(tx, &t, *r, now)
		} else {
			err = markTaskDone(tx, &t, now)
		}
		if err != nil {
			return err
		}
	default:
		reason := "本轮退出时任务尚未完成"
		if !claimed {
			reason = "本轮退出前未领取任务"
		}
		if out.taskAction == "task.release" {
			reason = "会话已释放任务"
		}
		if claimed {
			e.DraftRun = ""
		}
		saved, err := deferTask(tx, t, e, reason, now, taskFailure{})
		if err == nil {
			r.TaskReceipt = &saved
		}
		return err
	}
	t.clearFailure()
	saved, err := saveTask(tx, t, now)
	if err == nil {
		r.TaskReceipt = &saved
	}
	return err
}

func resolveTaskQuestion(tx *sql.Tx, q Question, now time.Time) error {
	t, err := get[Task](tx, "task", q.TaskID)
	if err != nil {
		return err
	}
	if t.Status != "waiting" || t.WaitKind != "question" || t.QuestionID != q.ID {
		return nil
	}
	t.WaitKind = ""
	t.Status, t.Error = "blocked", "问题已关闭 · "+q.State
	if q.State == "answered" {
		t.Status, t.Error = "todo", ""
	} else if err := queueTaskBlocked(tx, t, now); err != nil {
		return err
	}
	_, err = saveTask(tx, t, now)
	return err
}

func validateTaskLinks(q reader) error {
	tasks, err := list[Task](q, "task", "")
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if err := t.validateWait(); err != nil {
			return err
		}
		if t.LastEvent != "" {
			e, err := get[Entry](q, "event", t.LastEvent)
			if err != nil || e.TaskID != t.ID || e.Thread != t.Thread {
				return ErrInvalid
			}
		}
		if t.QuestionID != "" {
			card, err := get[Question](q, "question", t.QuestionID)
			if err != nil || card.TaskID != t.ID || card.Thread != t.Thread || t.Status == "waiting" && card.State != "open" || t.Status == "todo" && card.State != "answered" {
				return ErrInvalid
			}
		}
		if t.WakeupID != "" {
			w, err := taskWakeup(q, t)
			if err != nil {
				return err
			}
			source, err := get[Run](q, "run", w.SourceRunID)
			if err != nil || source.ID != w.SourceRunID || source.TaskID != t.ID || source.Thread != t.Thread ||
				source.EventID != t.LastEvent || source.State != "completed" || source.TaskReceipt == nil ||
				source.TaskReceipt.ID != t.ID || source.TaskReceipt.WakeupID != w.Key {
				return ErrInvalid
			}
		}
		if t.ResumeReceiptID != "" {
			receipt, err := taskResumeReceipt(q, t)
			if err != nil {
				return err
			}
			w, err := get[Wakeup](q, "wakeup", receipt.Key)
			if err != nil || w.Key != receipt.Key || w.State != "fired" || w.Mode != "once" || w.ReceiptID != receipt.ID ||
				w.Revision != receipt.Revision || w.Thread != t.Thread || w.Target.Kind != "task" || w.Target.TaskID != t.ID {
				return ErrInvalid
			}
		}
		if t.DraftRun != "" {
			r, err := get[Run](q, "run", t.DraftRun)
			if err != nil || r.TaskID != t.ID || r.State != "failed" || len(r.Drafts) == 0 {
				return ErrInvalid
			}
		}
	}
	return nil
}
