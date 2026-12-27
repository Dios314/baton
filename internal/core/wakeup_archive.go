package core

import (
	"encoding/json"
	"strings"
)

// Check both directions after all records, including historical script
// versions, have been restored. Record order does not imply ownership.
func validateWakeupArchive(q reader, project string, events map[string]Entry, rules map[string]Wakeup, receipts map[string]WakeupReceipt) error {
	type selection struct {
		thread, agent string
		execution     Execution
	}
	chats := map[selection]bool{}
	for _, e := range events {
		if e.Type == "user.message" && chatChoice(e) != "" {
			chats[selection{e.Thread, e.ChatAgent, e.Execution}] = true
		}
		if strings.HasPrefix(e.Type, "wakeup.") || e.Source == "scheduler" && e.Type != "timer.due" {
			if e.Type != "wakeup.fired" || e.Source != "scheduler" || e.TaskID != "" || e.WorkID != "" ||
				e.ScriptQuestion != "" || e.RepairRun != "" || !identifier.MatchString(e.Thread) {
				return invalid("reserved wakeup event")
			}
			r, ok := receipts[strings.TrimPrefix(e.Key, "wakeup/")]
			if !ok || e.Key != "wakeup/"+r.ID || r.EventID != e.ID || r.TaskID != "" ||
				(e.ScriptID == "") == (e.ChatAgent == "") || e.ScriptID != "" && e.Execution != (Execution{}) {
				return invalid("unbound wakeup delivery")
			}
		} else if (e.ChatAgent != "" || e.Execution != (Execution{})) && chatChoice(e) == "" {
			return invalid("unexpected chat selection")
		}
	}
	for _, w := range rules {
		if w.Revision < 1 || !identifier.MatchString(w.Thread) || strings.TrimSpace(w.Instruction) == "" ||
			(w.Mode != "" && w.Mode != "once") || w.ExpiresIn < 0 || !validArchivedTrigger(q, events, w) {
			return invalid("wakeup definition %q", w.Key)
		}
		switch w.State {
		case "armed":
			if w.ReceiptID != "" {
				return invalid("armed wakeup has receipt")
			}
		case "fired":
			if w.ReceiptID == "" {
				return invalid("missing wakeup receipt")
			}
		case "cancelled", "expired":
		default:
			return invalid("wakeup state")
		}
		if w.ReceiptID != "" {
			r, ok := receipts[w.ReceiptID]
			if !ok || r.Key != w.Key || r.Revision != w.Revision && w.State != "cancelled" {
				return invalid("wakeup receipt reference")
			}
		}

		src := events[w.SourceEventID]
		if w.SourceEventID != "" && src.ID == "" {
			return invalid("missing wakeup source")
		}
		if w.SourceRunID != "" {
			run, err := get[Run](q, "run", w.SourceRunID)
			if err != nil || run.ID != w.SourceRunID || run.ProjectID != project || events[run.EventID].ID == "" ||
				run.Thread != events[run.EventID].Thread {
				return invalid("wakeup source run")
			}
			if w.Target.Kind == "chat" {
				origin := events[run.EventID]
				if run.Thread != w.Thread || origin.ID != src.ID || chatChoice(origin) == "" {
					return invalid("wakeup source chat")
				}
			}
		}
		if w.Target.Kind != "chat" && (w.ChatAgent != "" || w.Execution != (Execution{})) ||
			w.Target.Kind != "script" && (w.ScriptVersion != 0 || w.ScriptSHA != "" || w.Target.ScriptID != "") ||
			w.Target.Kind != "task" && w.Target.TaskID != "" {
			return invalid("mixed wakeup targets")
		}
		switch w.Target.Kind {
		case "chat":
			valid := chats[selection{w.Thread, w.ChatAgent, w.Execution}] && chatChoice(src) == w.ChatAgent && src.Execution == w.Execution
			id := w.SourceRunID
			if id == "" {
				id = src.LastRun
			}
			if id != "" {
				r, err := get[Run](q, "run", id)
				if err != nil || r.Thread != w.Thread || r.EventID != src.ID || r.ProjectID != project {
					return invalid("wakeup chat origin")
				}
				var resolved Wakeup
				resolved.bindWakeChat(src, r)
				valid = valid || (resolved.ChatAgent == w.ChatAgent && resolved.Execution == w.Execution)
			}
			if w.ChatAgent == "" || src.Thread != w.Thread || chatChoice(src) == "" || !valid ||
				w.OnTimeout != "" && w.OnTimeout != "wake" && w.OnTimeout != "end" {
				return invalid("wakeup chat selection")
			}
		case "script":
			key := versionKey(Script{ID: w.Target.ScriptID, Version: w.ScriptVersion})
			d, err := get[Script](q, "script_version", key)
			if err != nil || d.Disabled || d.AutoRepair || d.SHA == "" || d.SHA != w.ScriptSHA || w.ScriptVersion < 1 ||
				d.ID != w.Target.ScriptID || d.Version != w.ScriptVersion || w.OnTimeout != "" && w.OnTimeout != "end" {
				return invalid("wakeup script version")
			}
		case "task":
			t, err := get[Task](q, "task", w.Target.TaskID)
			if err != nil || t.ID != w.Target.TaskID || t.Thread != w.Thread ||
				w.OnTimeout != "" && w.OnTimeout != "wake" && w.OnTimeout != "block" {
				return invalid("wakeup task")
			}
		default:
			return invalid("wakeup target")
		}
	}

	type revision struct {
		key     string
		version int64
	}
	seen := map[revision]bool{}
	for _, r := range receipts {
		w, ok := rules[r.Key]
		v := revision{r.Key, r.Revision}
		if !ok || r.Revision < 1 || r.Revision > w.Revision || seen[v] || strings.TrimSpace(r.TriggerKey) == "" ||
			strings.TrimSpace(r.Instruction) == "" || r.At.IsZero() || r.SourceEventID != "" && events[r.SourceEventID].ID == "" {
			return invalid("wakeup receipt identity")
		}
		seen[v] = true
		switch r.State {
		case "pending", "claimed", "consumed", "failed", "withdrawn":
		default:
			return invalid("wakeup receipt state")
		}
		switch r.Reason {
		case "time", "event", "condition_met", "blocked", "cancelled", "timeout":
		default:
			return invalid("wakeup receipt reason")
		}
		e := events[r.EventID]
		current := r.Revision == w.Revision
		if current {
			if w.ReceiptID != r.ID || w.State == "armed" || r.TaskID != w.Target.TaskID ||
				r.Instruction != w.Instruction || r.SourceEventID != w.SourceEventID {
				return invalid("wakeup receipt binding")
			}
			if r.EventID != "" && w.Target.Kind == "script" && (r.Reason == "timeout" || r.Reason == "blocked" || r.Reason == "cancelled") {
				return invalid("invalid script wakeup reason")
			}
			if r.EventID != "" && (e.Thread != w.Thread || e.ScriptID != w.Target.ScriptID || e.ChatAgent != w.ChatAgent || e.Execution != w.Execution) {
				return invalid("wakeup delivery target")
			}
		}
		// Replacing a rule must never make an old notification runnable.
		if !current || w.State != "fired" || r.State == "withdrawn" || r.State == "consumed" {
			if e.State == "pending" || r.State == "pending" || r.State == "claimed" {
				return invalid("inactive wakeup delivery")
			}
		}
		if r.TaskID != "" {
			t, err := get[Task](q, "task", r.TaskID)
			if err != nil || t.ID != r.TaskID || r.EventID != "" && (e.Type != "task.pick" || e.TaskID != t.ID || e.Thread != t.Thread || e.ScriptID != "") {
				return invalid("wakeup task delivery")
			}
		} else if r.EventID == "" {
			if current && w.State == "fired" || r.State == "pending" || r.State == "claimed" {
				return invalid("missing wakeup delivery")
			}
		} else if e.Type != "wakeup.fired" || e.Key != "wakeup/"+r.ID {
			return invalid("wakeup event reference")
		}
		if r.EventID != "" {
			switch e.State {
			case "pending", "failed", "suppressed", "consumed":
			default:
				return invalid("wakeup event state")
			}
			if !matchesArchivedReceipt(e.Payload["wakeup"], r) {
				return invalid("wakeup payload mismatch")
			}
		}
		if r.RunID != "" {
			run, err := get[Run](q, "run", r.RunID)
			if err != nil || run.ID != r.RunID || run.ProjectID != project || run.TaskID != r.TaskID ||
				(current && w.Target.Kind == "script" && (run.ScriptVersion != w.ScriptVersion || run.ScriptSHA != w.ScriptSHA)) ||
				(r.EventID != "" && (run.EventID != e.ID || run.Thread != e.Thread || run.ScriptID != e.ScriptID)) {
				return invalid("wakeup receipt run")
			}
		}
	}
	return nil
}

// The event preserves the observation at enqueue time. The receipt acquires
// delivery and processing metadata later. Compare the immutable evidence.
func matchesArchivedReceipt(raw any, r WakeupReceipt) bool {
	m, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	b, err := json.Marshal(m)
	var initial WakeupReceipt
	if err != nil || decodeRecord(b, &initial) != nil || initial.EventID != "" && initial.EventID != r.EventID {
		return false
	}
	if r.TaskID == "" && (initial.State != "pending" || initial.RunID != "" || initial.ProcessedAt != nil) {
		return false
	}
	r.EventID, r.State, r.RunID, r.ProcessedAt = initial.EventID, initial.State, initial.RunID, initial.ProcessedAt
	return fingerprint(payload(r)) == fingerprint(m)
}

func validArchivedTrigger(q reader, events map[string]Entry, w Wakeup) bool {
	t := w.Trigger
	if t.Match != "" && t.Match != "current" && !(t.Kind == "until" && t.Match == "next") {
		return false
	}
	if t.Kind != "at" && (t.At != nil || t.After != 0) ||
		t.Kind != "on" && (t.Event != "" || t.TaskID != "" || t.ScriptID != "") ||
		t.Kind != "until" && t.Condition != nil {
		return false
	}
	switch t.Kind {
	case "at":
		return t.At != nil && !t.At.IsZero() && t.After == 0 || t.At == nil && t.After > 0
	case "on":
		switch t.Event {
		case "task.done", "task.blocked", "task.cancelled":
			return t.ScriptID == "" && (t.TaskID == "" || identifier.MatchString(t.TaskID))
		case "script.succeeded", "script.failed":
			return t.TaskID == "" && (t.ScriptID == "" || identifier.MatchString(t.ScriptID))
		}
	case "until":
		c := t.Condition
		if c == nil {
			return false
		}
		switch c.Type {
		case "tasks":
			if len(c.IDs) == 0 || c.All != "done" || c.EventID != "" || c.WakeOnBlocked && w.Target.Kind != "chat" {
				return false
			}
			seen := map[string]bool{}
			for _, id := range c.IDs {
				if seen[id] || id == w.Target.TaskID {
					return false
				}
				seen[id] = true
				if task, err := get[Task](q, "task", id); err != nil || task.ID != id {
					return false
				}
			}
			return true
		case "script_event":
			return events[c.EventID].ScriptID != "" && c.All == "terminal" && len(c.IDs) == 0 && !c.WakeOnBlocked
		}
	}
	return false
}
