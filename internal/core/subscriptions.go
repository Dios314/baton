package core

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
)

func recurring(w Wakeup) bool { return w.Mode == "repeat" || w.Mode == "edge" }

func normalizeSubscription(in *WakeupSpec) error {
	switch in.Mode {
	case "once":
		if in.MaxFires != 0 || in.Cooldown != 0 {
			return invalid("once does not accept max_fires or cooldown")
		}
	case "repeat", "edge":
		if in.Trigger.Kind == "at" || in.Mode == "edge" && in.Trigger.Kind != "until" || in.Target.Kind == "task" {
			return invalid("repeat requires on/until; edge requires until; task waits fire once")
		}
		if in.MaxFires == 0 {
			in.MaxFires = 100
		}
		if in.MaxFires < 1 || in.MaxFires > 1000 || in.Cooldown < 0 || in.Cooldown > 86400 {
			return invalid("max_fires 1..1000, cooldown_seconds 0..86400")
		}
		if in.OnTimeout == "" {
			in.OnTimeout = "end"
		}
	default:
		return invalid("expected once, repeat or edge")
	}
	return nil
}

func isProbe(w Wakeup) bool { return w.Trigger.Condition != nil && w.Trigger.Condition.Type == "check" }

func bindSubscription(tx *sql.Tx, w *Wakeup, now time.Time) error {
	if isProbe(*w) {
		d, err := activeScript(tx, w.Trigger.Condition.CheckID)
		if err != nil {
			return err
		}
		if d.SHA == "" || d.AutoRepair {
			return invalid("check requires a published Bash script without auto repair")
		}
		w.CheckVersion, w.CheckSHA, w.CheckDueMS = d.Version, d.SHA, now.UnixMilli()
	}
	// A task owner explicitly waiting for the next verifier is a new
	// handoff, not an automatically chained subscription.
	if w.SourceRunID != "" && w.Target.Kind != "task" {
		chain, err := deliveryChain(tx, w.SourceEventID)
		if err != nil {
			return err
		}
		if slices.Contains(chain, w.Key) || len(chain) >= 8 {
			return invalid("recursive wakeup or chain limit")
		}
		w.Lineage = chain
	}
	return nil
}

func (s *Store) PauseWakeup(key string, revision int64) (Wakeup, error) {
	return s.setWakePaused(key, revision, true)
}
func (s *Store) ResumeWakeup(key string, revision int64) (Wakeup, error) {
	return s.setWakePaused(key, revision, false)
}

func (s *Store) setWakePaused(key string, revision int64, pause bool) (w Wakeup, err error) {
	err = s.transaction(func(tx *sql.Tx) error {
		c, err := wakeControl(tx)
		if err != nil {
			return err
		}
		w, err = get[Wakeup](tx, "wakeup", key)
		if err != nil {
			return err
		}
		if w.Revision != revision || !recurring(w) || w.State != "armed" && w.State != "paused" {
			return ErrConflict
		}
		if pause == (w.State == "paused") {
			return nil
		}
		now := s.clock()
		if pause {
			if err := withdrawSubscription(tx, w); err != nil {
				return err
			}
			w.State = "paused"
		} else {
			w.State = "armed"
			if isProbe(w) {
				w.CheckDueMS = now.UnixMilli()
				w.CheckState = "unknown"
			}
		}
		if err := put(tx, "wakeup", w.Key, w); err != nil {
			return err
		}
		if !pause && c.Status == "active" {
			return evaluateWakeup(tx, &w, now)
		}
		return nil
	})
	if err == nil {
		s.signal()
	}
	return
}

// A pause or revision change stops unclaimed deliveries. Already claimed turns
// retain their lease and finish against the original evidence.
func withdrawSubscription(tx *sql.Tx, w Wakeup) error {
	rs, err := list[WakeupReceipt](tx, "wakeup_receipt", "AND data->>'key'=? AND data->>'revision'=? AND data->>'state'='pending' AND data->>'leader_id' IS NULL", w.Key, w.Revision)
	if err != nil {
		return err
	}
	for _, r := range rs {
		e, err := get[Entry](tx, "event", r.EventID)
		if err != nil {
			return err
		}
		if e.State != "pending" {
			continue
		}
		e.State, e.Error = "suppressed", "订阅已暂停、取消或更新"
		if err = put(tx, "event", e.ID, e); err != nil {
			return err
		}
	}
	return nil
}

func validReceiptRevision(w Wakeup, r WakeupReceipt) bool {
	if w.Revision != r.Revision || w.Key != r.Key {
		return false
	}
	if recurring(w) {
		return w.State == "armed" || w.State == "fired" || w.State == "expired"
	}
	return w.State == "fired" && w.ReceiptID == r.ID
}

func deliveryChain(tx *sql.Tx, eventID string) ([]string, error) {
	if eventID == "" {
		return nil, nil
	}
	e, err := get[Entry](tx, "event", eventID)
	if err != nil {
		return nil, err
	}
	id := receiptIn(e)
	if id == "" {
		return nil, nil
	}
	r, err := get[WakeupReceipt](tx, "wakeup_receipt", id)
	if err != nil {
		return nil, err
	}
	if len(r.Lineage) == 0 {
		return []string{r.Key}, nil
	}
	return r.Lineage, nil
}

// Only trust the producer identified by a managed document or an internal
// execution. Data supplied in signal payloads cannot set the lineage.
func causalChain(tx *sql.Tx, w Wakeup, observed map[string]any) ([]string, error) {
	chain := slices.Clone(w.Lineage)
	var eventID string
	if path, _ := observed["path"].(string); path != "" {
		d, err := get[Document](tx, "doc", path)
		if err != nil {
			return nil, err
		}
		if d.Source != "" && d.Source != "user" {
			run, err := get[Run](tx, "run", d.Source)
			if err != nil && !errors.Is(err, ErrMissing) {
				return nil, err
			}
			eventID = run.EventID
		}
	} else if id, _ := observed["signal_id"].(string); id != "" {
		signal, err := get[Signal](tx, "signal", id)
		if err != nil {
			return nil, err
		}
		eventID = signal.OriginEventID
	} else {
		eventID, _ = observed["event_id"].(string)
	}
	links, err := deliveryChain(tx, eventID)
	if err != nil {
		return nil, err
	}
	for _, k := range links {
		if !slices.Contains(chain, k) {
			chain = append(chain, k)
		}
	}
	if slices.Contains(chain, w.Key) || len(chain) >= 8 {
		return nil, nil
	}
	return append(chain, w.Key), nil
}

// The check summary can vary on each poll. Only its business fingerprint
// denotes a new result. Files are keyed by content, not project revision.
func conditionKey(w Wakeup, facts map[string]any) string {
	c := w.Trigger.Condition
	if c != nil {
		switch c.Type {
		case "check":
			return fingerprint([]string{c.CheckID, w.CheckSHA, w.CheckFingerprint})
		case "file":
			return fingerprint([]any{c.Path, facts["sha256"], facts["deleted"]})
		}
	}
	return fingerprint(facts)
}

func matchCondition(tx *sql.Tx, w *Wakeup, reason string, facts map[string]any, now time.Time) error {
	if isProbe(*w) {
		if w.CheckState != "true" && w.CheckState != "false" {
			return nil
		}
		if w.Baseline == "awaiting-check" {
			w.Baseline = ""
			if reason != "" {
				w.Baseline = conditionKey(*w, facts)
			}
			if err := put(tx, "wakeup", w.Key, *w); err != nil {
				return err
			}
		}
	}
	if reason == "" {
		if w.Baseline == "" && !w.LastMatched {
			return nil
		}
		w.Baseline, w.LastMatched, w.LastMatchKey = "", false, ""
		return put(tx, "wakeup", w.Key, *w)
	}
	key := conditionKey(*w, facts)
	if key == w.Baseline {
		if !w.LastMatched && w.Mode == "edge" {
			w.LastMatched = true
			return put(tx, "wakeup", w.Key, *w)
		}
		return nil
	}
	if w.LastMatched && (w.Mode == "edge" || key == w.LastMatchKey) {
		return nil
	}
	w.LastMatched, w.LastMatchKey, w.Baseline = true, key, ""
	return deliverWakeup(tx, w, reason, "condition/"+key, facts, now)
}

// Consecutive, unclaimed Chat deliveries of the same revision may share a
// single event. Every hit still has a distinct, queryable receipt.
func mergeChat(tx *sql.Tx, w Wakeup, r *WakeupReceipt) (bool, error) {
	if !recurring(w) || w.Target.Kind != "chat" || w.ReceiptID == "" || r.Reason == "timeout" {
		return false, nil
	}
	last, err := get[WakeupReceipt](tx, "wakeup_receipt", w.ReceiptID)
	if err != nil {
		return false, err
	}
	if last.State != "pending" || last.Revision != w.Revision || last.RunID != "" {
		return false, nil
	}
	e, err := get[Entry](tx, "event", last.EventID)
	if err != nil {
		return false, err
	}
	if e.State != "pending" || e.LastRun != "" || e.Attempts != 0 || e.Type != "wakeup.fired" {
		return false, nil
	}
	batch, _ := e.Payload["wakeups"].([]any)
	if len(batch) >= 16 {
		return false, nil
	}
	if len(batch) == 0 {
		batch = []any{e.Payload["wakeup"]}
	}
	r.LeaderID, r.EventID = receiptIn(e), e.ID
	e.Payload["wakeups"] = append(batch, payload(*r))
	return true, put(tx, "event", e.ID, e)
}

func trackBatch(tx *sql.Tx, e Entry, leader string, now time.Time) error {
	if err := trackReceipt(tx, e, leader, now); err != nil {
		return err
	}
	if e.Type != "wakeup.fired" || e.Payload["wakeups"] == nil {
		return nil
	}
	siblings, err := list[WakeupReceipt](tx, "wakeup_receipt", "AND data->>'leader_id'=?", leader)
	if err != nil {
		return err
	}
	for _, r := range siblings {
		if err := trackReceipt(tx, e, r.ID, now); err != nil {
			return err
		}
	}
	return nil
}

func nextDelivery(w *Wakeup, now time.Time) int64 {
	if w.Cooldown == 0 {
		return 0
	}
	ready := max(now.UnixMilli(), w.NextDeliveryMS)
	w.NextDeliveryMS = ready + w.Cooldown*1000
	return ready
}

func markTriggered(w *Wakeup, r WakeupReceipt) {
	w.ReceiptID, w.Fires, w.LastFired = r.ID, r.Sequence, &r.At
	if !recurring(*w) || w.Fires >= w.MaxFires || r.Reason == "timeout" {
		w.State = "fired"
	}
}

func checkTriggerKey(w Wakeup, key string) string {
	if recurring(w) && w.Trigger.Kind == "until" {
		return fmt.Sprintf("%s/%d", key, w.Fires+1)
	}
	return key
}

func observedKey(w Wakeup, facts map[string]any) string {
	if isProbe(w) {
		w.CheckFingerprint, _ = facts["fingerprint"].(string)
	}
	return conditionKey(w, facts)
}

// Ready slots enforce normal cooldown. A project may also be offline past
// several slots. Recheck the last real start before dispatching a backlog.
func deferWakeDelivery(tx *sql.Tx, e Entry, now time.Time) (bool, error) {
	if e.Type != "wakeup.fired" || e.State != "pending" {
		return false, nil
	}
	id := receiptIn(e)
	if id == "" {
		return false, nil
	}
	r, err := get[WakeupReceipt](tx, "wakeup_receipt", id)
	if errors.Is(err, ErrMissing) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	w, err := get[Wakeup](tx, "wakeup", r.Key)
	if err != nil {
		return false, err
	}
	if !recurring(w) || w.Cooldown <= 0 || w.LastStartedMS == 0 || !validReceiptRevision(w, r) {
		return false, nil
	}
	after := w.LastStartedMS + w.Cooldown*1000
	if now.UnixMilli() >= after {
		return false, nil
	}
	e.Ready = after
	return true, put(tx, "event", e.ID, e)
}
