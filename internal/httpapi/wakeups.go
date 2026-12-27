package httpapi

import (
	"net/http"
	"strings"

	"alwayson/internal/core"
)

func usesWakeCheck(t core.WakeupTrigger) bool {
	return t.Condition != nil && t.Condition.Type == "check"
}

func wakeupRoutes(route func(string, string, handler), bash bool) {
	route("GET", "wakeups", func(_ *http.Request, p *core.Store) (any, error) {
		rules, err := p.Wakeups()
		if rules == nil {
			rules = []core.Wakeup{}
		}
		return rules, err
	})
	route("GET", "wakeups/{key}", func(r *http.Request, p *core.Store) (any, error) {
		return p.Wakeup(r.PathValue("key"))
	})
	route("GET", "wakeups/{key}/receipts", func(r *http.Request, p *core.Store) (any, error) {
		receipts, err := p.WakeupReceipts(r.PathValue("key"))
		if receipts == nil {
			receipts = []core.WakeupReceipt{}
		}
		return receipts, err
	})
	route("GET", "wakeups/{key}/explain", func(r *http.Request, p *core.Store) (any, error) {
		return p.ExplainWakeup(r.PathValue("key"))
	})

	save := func(p *core.Store, spec core.WakeupSpec, revision int64) (any, error) {
		if strings.TrimSpace(spec.Key) == "" || strings.TrimSpace(spec.Instruction) == "" ||
			spec.Target.TaskID != "" || spec.MaxFires < 0 || spec.MaxFires > 1000 || spec.Cooldown < 0 {
			return nil, core.ErrInvalid
		}
		switch spec.Mode {
		case "", "once":
			if spec.MaxFires > 1 || spec.Cooldown != 0 {
				return nil, core.ErrInvalid
			}
		case "repeat":
			if spec.Trigger.Kind != "on" && spec.Trigger.Kind != "until" {
				return nil, core.ErrInvalid
			}
		case "edge":
			if spec.Trigger.Kind != "until" {
				return nil, core.ErrInvalid
			}
		default:
			return nil, core.ErrInvalid
		}
		switch spec.Target.Kind {
		case "chat":
			if spec.Target.ScriptID != "" {
				return nil, core.ErrInvalid
			}
		case "script":
			if strings.TrimSpace(spec.Target.ScriptID) == "" {
				return nil, core.ErrInvalid
			}
		default: // Only WaitTask can create a task target.
			return nil, core.ErrInvalid
		}
		if !bash && (spec.Target.Kind == "script" || usesWakeCheck(spec.Trigger)) {
			return nil, core.ErrUnavailable
		}
		return p.SaveWakeup(spec, revision)
	}
	route("POST", "wakeups", func(r *http.Request, p *core.Store) (any, error) {
		spec, err := decode[core.WakeupSpec](r)
		if err != nil {
			return nil, err
		}
		return save(p, spec, 0)
	})
	route("PUT", "wakeups/{key}", func(r *http.Request, p *core.Store) (any, error) {
		in, err := decode[struct {
			core.WakeupSpec
			Revision int64 `json:"revision"`
		}](r)
		if err != nil {
			return nil, err
		}
		if in.Revision < 1 || in.Key != r.PathValue("key") {
			return nil, core.ErrInvalid
		}
		return save(p, in.WakeupSpec, in.Revision)
	})
	for _, action := range []string{"cancel", "check", "pause", "resume"} {
		route("POST", "wakeups/{key}/"+action, func(r *http.Request, p *core.Store) (any, error) {
			in, err := decode[struct {
				Revision int64 `json:"revision"`
			}](r)
			if err != nil {
				return nil, err
			}
			if in.Revision < 1 {
				return nil, core.ErrInvalid
			}
			key := r.PathValue("key")
			switch action {
			case "cancel":
				return p.CancelWakeup(key, in.Revision)
			case "pause":
				return p.PauseWakeup(key, in.Revision)
			}
			// Checking or resuming can run a check or enqueue a script.
			if !bash {
				rule, err := p.Wakeup(key)
				if err != nil {
					return nil, err
				}
				if rule.Target.Kind == "script" || usesWakeCheck(rule.Trigger) {
					return nil, core.ErrUnavailable
				}
			}
			if action == "resume" {
				return p.ResumeWakeup(key, in.Revision)
			}
			return p.CheckWakeup(key, in.Revision)
		})
	}
}

func taskWaitHandler(bash bool) handler {
	return func(r *http.Request, p *core.Store) (any, error) {
		in, err := decode[core.TaskWait](r)
		if err != nil {
			return nil, err
		}
		hasTrigger := in.Trigger != (core.WakeupTrigger{})
		hasScript := strings.TrimSpace(in.RunScript) != ""
		if strings.TrimSpace(in.RunID) == "" || strings.TrimSpace(in.Instruction) == "" ||
			hasScript == hasTrigger || in.RunScript != "" && !hasScript {
			return nil, core.ErrInvalid
		}
		if !bash && (hasScript || usesWakeCheck(in.Trigger)) {
			return nil, core.ErrUnavailable
		}
		// The store verifies the lease and commits the wait and optional
		// script invocation as one run action, including replay handling.
		return p.WaitTask(r.PathValue("task"), in)
	}
}
