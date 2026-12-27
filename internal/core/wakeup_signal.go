package core

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func signalRecordID(in SignalInput) string {
	return "sig-" + fingerprint([]string{in.Source, in.Key})[:48]
}

// Snapshot the JSON before comparing or delivering it. This also gives Go
// callers the same number representation as a record read back from SQLite.
func normalizeSignalInput(in *SignalInput) error {
	if !identifier.MatchString(in.Source) || !identifier.MatchString(in.Type) {
		return invalid("signal source and type must be identifiers")
	}
	if in.Key == "" || len(in.Key) > 256 || !utf8.ValidString(in.Key) ||
		strings.TrimSpace(in.Key) != in.Key || strings.IndexFunc(in.Key, unicode.IsControl) >= 0 {
		return invalid("signal source_event_id")
	}
	if in.Payload == nil || len(in.Payload) > 256 {
		return invalid("signal payload must be an object with at most 256 fields")
	}
	raw, err := json.Marshal(in.Payload)
	if err != nil || len(raw) > 64<<10 {
		return invalid("signal payload must be valid JSON up to 64 KiB")
	}
	var data map[string]any
	if err := decodeRecord(raw, &data); err != nil || !signalDepthOK(data, 990) {
		return invalid("signal payload JSON")
	}
	in.Payload = data
	return nil
}

// SQLite accepts 1000 levels. Leave space for the signal, receipt and
// event wrappers, including a merged wakeups array.
func signalDepthOK(value any, remaining int) bool {
	if remaining < 0 {
		return false
	}
	switch v := value.(type) {
	case map[string]any:
		for _, item := range v {
			if !signalDepthOK(item, remaining-1) {
				return false
			}
		}
	case []any:
		for _, item := range v {
			if !signalDepthOK(item, remaining-1) {
				return false
			}
		}
	}
	return true
}

func validSignalRecord(s Signal) bool {
	return !s.At.IsZero() && normalizeSignalInput(&s.SignalInput) == nil && s.ID == signalRecordID(s.SignalInput)
}

func (s *Store) Signals() ([]Signal, error) {
	return list[Signal](s.db, "signal", "ORDER BY seq DESC LIMIT 100")
}

// Signals are inert data. Only a matching, already armed rule can select a
// delivery target. A retry must never reach rules registered after receipt.
func (s *Store) EmitSignal(in SignalInput) (Signal, error) {
	return s.EmitSessionSignal(in, "")
}

func (s *Store) EmitSessionSignal(in SignalInput, runID string) (Signal, error) {
	if err := normalizeSignalInput(&in); err != nil {
		return Signal{}, err
	}
	sig := Signal{SignalInput: in, ID: signalRecordID(in)}
	inserted := false
	err := s.transaction(func(tx *sql.Tx) error {
		if _, err := wakeControl(tx); err != nil {
			return err
		}
		old, err := get[Signal](tx, "signal", sig.ID)
		if err == nil {
			if fingerprint(old.SignalInput) != fingerprint(in) {
				return ErrConflict
			}
			sig = old
			return logDuplicate(tx, "signal", sig.ID, sig)
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		if runID != "" {
			run, err := get[Run](tx, "run", runID)
			if err != nil {
				return err
			}
			if run.State != "running" || run.ID != runID {
				return ErrFenced
			}
			if _, err = s.guard(tx, run); err != nil {
				return err
			}
			sig.OriginEventID = run.EventID
		}
		sig.At = s.clock()
		if err := put(tx, "signal", sig.ID, sig); err != nil {
			return err
		}
		inserted = true
		facts := map[string]any{
			"signal_id": sig.ID, "source": in.Source, "source_event_id": in.Key,
			"type": in.Type, "payload": in.Payload,
		}
		return fireInput(tx, "signal", in.Source+"/"+in.Type, "signal/"+sig.ID, facts, sig.At)
	})
	if err != nil {
		return Signal{}, err
	}
	if inserted {
		s.signal()
	}
	return sig, nil
}

func inputWakeups(tx *sql.Tx, ref string) ([]Wakeup, error) {
	return list[Wakeup](tx, "wakeup", `AND data->>'state'='armed' AND id IN
		(SELECT rule FROM wake_refs WHERE topic=?) ORDER BY seq`, ref)
}

func fireInput(tx *sql.Tx, topic, subject, key string, facts map[string]any, now time.Time) error {
	rules, err := inputWakeups(tx, "on/"+topic+"/"+subject)
	if err != nil {
		return err
	}
	for i := range rules {
		w := &rules[i]
		tr := w.Trigger
		filter := tr.Path
		if topic == "signal" {
			filter = tr.Source + "/" + tr.SignalType
		}
		if tr.Kind != "on" || tr.Event != topic || filter != subject {
			continue
		}
		if w.Deadline != nil && !now.Before(*w.Deadline) {
			err = evaluateWakeup(tx, w, now)
		} else {
			err = deliverWakeup(tx, w, "event", key, facts, now)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func documentFacts(d Document) map[string]any {
	return map[string]any{"path": d.Path, "sha256": d.SHA, "revision": d.Revision, "deleted": d.Deleted}
}

// flushWakeChanges calls this only for a change of digest or deletion state.
// Include the revision so deleting and recreating identical content is distinct.
func fireDocument(tx *sql.Tx, path string, now time.Time) error {
	doc, err := get[Document](tx, "doc", path)
	if err != nil {
		return err
	}
	topic := "file.changed"
	if doc.Deleted {
		topic = "file.deleted"
	}
	key := fmt.Sprintf("file/%s/%d", path, doc.Revision)
	if err := fireInput(tx, topic, path, key, documentFacts(doc), now); err != nil {
		return err
	}
	rules, err := inputWakeups(tx, "doc/"+path)
	if err != nil {
		return err
	}
	for i := range rules {
		tr := rules[i].Trigger
		if tr.Kind != "until" || tr.Condition == nil || tr.Condition.Type != "file" || tr.Condition.Path != path {
			continue
		}
		if err := evaluateWakeup(tx, &rules[i], now); err != nil {
			return err
		}
	}
	return nil
}

func observeFile(tx *sql.Tx, w Wakeup) (reason string, facts map[string]any, detail string, err error) {
	c := w.Trigger.Condition
	if c == nil || c.Type != "file" || !ValidPath(c.Path) ||
		(c.All != "exists" && c.All != "changed" && c.All != "deleted") {
		return "", nil, "", invalid("file condition")
	}
	doc, err := get[Document](tx, "doc", c.Path)
	if errors.Is(err, ErrMissing) {
		// A path that has never existed has no deletion evidence.
		return "", documentFacts(Document{Path: c.Path}), "文件尚未出现 " + c.Path, nil
	}
	if err != nil {
		return "", nil, "", err
	}
	detail = "文件存在 " + c.Path
	if doc.Deleted {
		detail = "文件已删除 " + c.Path
	}
	// Registration records the initial observation as the baseline for changed.
	if doc.Deleted == (c.All == "deleted") {
		reason = "condition_met"
	}
	return reason, documentFacts(doc), detail, nil
}
