package core

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// refs is a rebuildable inverse index. Changes and receipts live in the
// same SQLite write transaction as the facts. No goroutine waits on a rule.
const wakeSchema = `
CREATE UNIQUE INDEX IF NOT EXISTS wake_once ON records(data->>'key',data->>'revision',data->>'trigger_key') WHERE kind='wakeup_receipt';
CREATE INDEX IF NOT EXISTS wake_history ON records(data->>'key',seq) WHERE kind='wakeup_receipt';
CREATE INDEX IF NOT EXISTS wake_batch ON records(data->>'leader_id') WHERE kind='wakeup_receipt';
CREATE INDEX IF NOT EXISTS wake_probe_due ON records(data->>'state',data->>'check_due_ms') WHERE kind='wakeup' AND data->>'check_due_ms' IS NOT NULL;
CREATE TABLE IF NOT EXISTS wake_refs(topic TEXT, rule TEXT, PRIMARY KEY(topic,rule)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS wake_rule ON wake_refs(rule);
CREATE TABLE IF NOT EXISTS wake_changes(kind TEXT, id TEXT, PRIMARY KEY(kind,id)) WITHOUT ROWID;
`

func indexWakeup(tx *sql.Tx, w Wakeup) error {
	if _, err := tx.Exec("DELETE FROM wake_refs WHERE rule=?", w.Key); err != nil {
		return err
	}
	if w.State != "armed" {
		return nil
	}
	var topics []string
	tr := w.Trigger
	if c := tr.Condition; c != nil {
		if c.Type == "tasks" {
			for _, id := range c.IDs {
				topics = append(topics, "task/"+id)
			}
		} else if c.Type == "file" {
			topics = append(topics, "doc/"+c.Path)
		} else if c.Type == "script_event" {
			topics = append(topics, "event/"+c.EventID)
		}
	} else if tr.Kind == "on" {
		subject := tr.TaskID + tr.ScriptID + tr.Path
		if tr.Event == "signal" {
			subject = tr.Source + "/" + tr.SignalType
		}
		topics = append(topics, "on/"+tr.Event+"/"+subject)
	}
	for _, topic := range topics {
		if _, err := tx.Exec("INSERT OR IGNORE INTO wake_refs(topic,rule) VALUES(?,?)", topic, w.Key); err != nil {
			return err
		}
	}
	return nil
}

func restoreWakeups(tx *sql.Tx) error {
	if _, err := tx.Exec("DELETE FROM wake_refs"); err != nil {
		return err
	}
	rules, err := list[Wakeup](tx, "wakeup", "AND data->>'state'='armed'")
	if err != nil {
		return err
	}
	for _, w := range rules {
		if err = indexWakeup(tx, w); err != nil {
			return err
		}
	}
	return nil
}

// Collect changed objects, not every intermediate write. The last write
// includes the execution result, which may follow the terminal event.
func wakeChange(tx *sql.Tx, kind, id string, value any) error {
	switch kind {
	case "wakeup":
		w, ok := value.(Wakeup)
		if !ok || w.Key != id {
			return invalid("invalid wakeup write")
		}
		return indexWakeup(tx, w)
	case "event":
		e, ok := value.(Entry)
		if !ok || e.ScriptID == "" && receiptIn(e) == "" {
			return nil
		}
		if e.ScriptID != "" && (e.State == "consumed" || e.State == "failed") {
			// Rewriting an existing terminal record is not a new Bash exit.
			var repeat bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM records WHERE kind='event' AND id=?
				AND data->>'state'=? AND COALESCE(data->>'last_run_id','')=?)`, id, e.State, e.LastRun).Scan(&repeat); err != nil || repeat {
				return err
			}
		}
		// A verifier is single-use. A developer must complete a fresh
		// task run to obtain another attempt, even after preflight failed.
		if isVerificationEvent(e) && e.State == "pending" {
			previous, err := get[Entry](tx, "event", id)
			if err == nil && previous.State != "claimed" {
				return ErrConflict
			}
			if err != nil && !errors.Is(err, ErrMissing) {
				return err
			}
		}
		if e.State == "pending" && e.LastRun == "" {
			// No delivery to track on initial enqueue. A manual retry after
			// preflight failed can also have no run, but must reset its receipt.
			var retry bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM records WHERE kind='event' AND id=? AND data->>'state'='failed')", id).Scan(&retry); err != nil {
				return err
			}
			if !retry {
				return nil
			}
		}
	case "doc":
		doc, ok := value.(Document)
		if !ok {
			return invalid("expected document")
		}
		old, err := get[Document](tx, "doc", id)
		if err != nil && !errors.Is(err, ErrMissing) {
			return err
		}
		if old.SHA == doc.SHA && old.Deleted == doc.Deleted {
			return nil
		}
	case "task":
		// Editing the title or priority of a blocked task is not a new block.
		if t, ok := value.(Task); ok && t.Status == "blocked" {
			var repeat bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM records WHERE kind='task' AND id=? AND data->>'status'='blocked')", id).Scan(&repeat); err != nil {
				return err
			}
			if repeat {
				return nil
			}
		}
	default:
		return nil
	}
	_, err := tx.Exec("INSERT OR IGNORE INTO wake_changes(kind,id) VALUES(?,?)", kind, id)
	return err
}

// An active task and its wakeup can finish in the same transaction that
// makes another task ready. Drain the resulting transitions before committing.
func flushWakeChanges(tx *sql.Tx, now time.Time) error {
	for {
		var kind, id string
		err := tx.QueryRow("SELECT kind,id FROM wake_changes LIMIT 1").Scan(&kind, &id)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM wake_changes WHERE kind=? AND id=?", kind, id); err != nil {
			return err
		}
		if kind == "doc" {
			if err := fireDocument(tx, id, now); err != nil {
				return err
			}
			continue
		}
		var topic, subject, triggerKey string
		var facts map[string]any
		if kind == "task" {
			t, err := get[Task](tx, kind, id)
			if err != nil {
				return err
			}
			if t.Status == "waiting" && t.WakeupID != "" {
				w, err := get[Wakeup](tx, "wakeup", t.WakeupID)
				if err != nil {
					return err
				}
				if err = evaluateWakeup(tx, &w, now); err != nil {
					return err
				}
			}
			topic, subject = "task."+t.Status, id
			triggerKey = fmt.Sprintf("task/%s/%d", id, t.Version)
			facts = map[string]any{"task_id": id, "status": t.Status, "version": t.Version}
			if t.Verify != "" {
				facts["verify"], facts["verify_event_id"], facts["verify_attempts"] = t.Verify, t.VerifyEventID, t.VerifyAttempts
				if t.Error != "" {
					facts["error"] = t.Error
				}
			}
		} else {
			e, err := get[Entry](tx, kind, id)
			if err != nil {
				return err
			}
			if rid := receiptIn(e); rid != "" {
				if err = trackBatch(tx, e, rid, now); err != nil {
					return err
				}
			}
			if e.ScriptID == "" {
				continue
			}
			topic, subject = scriptOutcome(tx, e), e.ScriptID
			triggerKey = fmt.Sprintf("script/%s/%s/%d/%s", id, e.LastRun, e.Attempts, e.State)
			if topic != "" {
				facts = scriptFact(tx, e)
			}
		}
		filter := "on/" + topic + "/"
		rules, err := list[Wakeup](tx, "wakeup", `AND data->>'state'='armed' AND id IN
   (SELECT rule FROM wake_refs WHERE topic IN (?,?,?)) ORDER BY seq`, kind+"/"+id, filter, filter+subject)
		if err != nil {
			return err
		}
		for i := range rules {
			w := &rules[i]
			if w.Trigger.Kind == "on" && w.Trigger.Event == topic && (w.Deadline == nil || now.Before(*w.Deadline)) {
				facts["event_type"] = topic
				err = deliverWakeup(tx, w, "event", triggerKey, facts, now)
			} else {
				err = evaluateWakeup(tx, w, now)
			}
			if err != nil {
				return err
			}
		}
	}
}

func trackReceipt(tx *sql.Tx, e Entry, id string, now time.Time) error {
	r, err := get[WakeupReceipt](tx, "wakeup_receipt", id)
	if err != nil {
		return err
	}
	if r.TaskID != "" {
		if e.TaskID != r.TaskID {
			return ErrConflict
		}
		// A task can be handed off again. Preserve its first successful delivery.
		if r.State == "consumed" || r.State == "withdrawn" {
			return nil
		}
		r.EventID = e.ID
	} else if r.EventID != e.ID {
		return ErrConflict
	}
	if r.State == "withdrawn" {
		return nil
	}
	if e.State == "claimed" && e.Type == "wakeup.fired" && r.LeaderID == "" {
		w, err := get[Wakeup](tx, "wakeup", r.Key)
		if err != nil {
			return err
		}
		if recurring(w) && w.Cooldown > 0 && w.Revision == r.Revision {
			w.LastStartedMS = now.UnixMilli()
			if err := put(tx, "wakeup", w.Key, w); err != nil {
				return err
			}
		}
	}
	r.RunID = e.LastRun
	switch e.State {
	case "claimed", "pending":
		r.State, r.ProcessedAt = e.State, nil
	case "failed", "suppressed", "consumed":
		r.State, r.ProcessedAt = e.State, &now
		if e.State == "suppressed" {
			r.State = "withdrawn"
			if e.LastRun != "" || r.TaskID != "" {
				r.State = "failed"
			}
		}
	default:
		return nil
	}
	return put(tx, "wakeup_receipt", id, r)
}
