package core

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ProviderFailure carries only a category, never a subprocess diagnostic.
// Only typed failures from a provider can opt a task into transient retries.
type ProviderFailure struct {
	Kind string `json:"kind"`
}

const (
	FailureAuth      = "auth"
	FailureConfig    = "config"
	FailureNetwork   = "network"
	FailureRateLimit = "rate_limit"
	FailureQuota     = "quota"
	FailureCLI       = "cli"
	failureOperation = "unknown_operation"

	transientFailureLimit = 5
	quotaProbeTimeout     = 2 * time.Second
)

func (f *ProviderFailure) Error() string {
	switch f.Kind {
	case FailureAuth:
		return "底座认证失败，请重新登录或检查凭据"
	case FailureConfig:
		return "底座配置不可用，请检查执行器、模型和参数"
	case FailureNetwork:
		return "底座网络连接失败"
	case FailureRateLimit:
		return "底座请求受限"
	case FailureQuota:
		return "底座额度不足"
	default:
		return "底座 CLI 执行失败"
	}
}

type taskFailure struct {
	kind  string
	reset time.Time
}

// Never persist wrapper text from a provider or an unresolved connector.
func (f taskFailure) message(fallback string) string {
	switch f.kind {
	case "":
		return fallback
	case failureOperation:
		return "存在未核实的外部操作，请核实后重新打开"
	default:
		return (&ProviderFailure{Kind: f.kind}).Error()
	}
}

type quotaDiscoverer interface {
	Discover(context.Context, string, string) ([]Capability, error)
}

func (s *Store) taskFailure(ctx context.Context, agent Agent, run Run, cause error) taskFailure {
	if run.TaskID == "" {
		return taskFailure{}
	}
	var failure *ProviderFailure
	switch {
	case errors.Is(cause, ErrUnknown):
		return taskFailure{kind: failureOperation}
	case errors.Is(cause, ErrUnavailable):
		return taskFailure{kind: FailureConfig}
	case !errors.As(cause, &failure) || failure == nil:
		return taskFailure{}
	}
	switch failure.Kind {
	case FailureAuth, FailureConfig, FailureNetwork:
		return taskFailure{kind: failure.Kind}
	case FailureQuota, FailureRateLimit:
		return taskFailure{kind: failure.Kind, reset: s.quotaReset(ctx, agent, run)}
	default:
		return taskFailure{kind: FailureCLI}
	}
}

func (s *Store) quotaReset(ctx context.Context, agent Agent, run Run) time.Time {
	host, ok := agent.(quotaDiscoverer)
	if !ok || (run.Agent != "codex" && run.Agent != "agy") || ctx.Err() != nil {
		return time.Time{}
	}
	// Skip probes for fenced runs, unresolved writes and exhausted budgets.
	// Release SQLite before calling the host. Settlement rechecks ownership
	// and the operation ledger even if the probe failed or timed out.
	err := s.transaction(func(tx *sql.Tx) error {
		if _, err := s.guard(tx, run); err != nil {
			return err
		}
		t, err := get[Task](tx, "task", run.TaskID)
		if err != nil {
			return err
		}
		if t.TransientFailures >= transientFailureLimit-1 {
			return ErrConflict
		}
		return checkOperations(tx, run.EventID)
	})
	if err != nil {
		return time.Time{}
	}
	probe, cancel := context.WithTimeout(ctx, quotaProbeTimeout)
	defer cancel()
	rows, err := host.Discover(probe, "quota", run.Agent)
	if err != nil || probe.Err() != nil {
		return time.Time{}
	}
	return exhaustedReset(rows, run, s.clock())
}

// Both windows can constrain the same model. Wait for the last exhausted
// window, ignoring stale, missing and implausibly distant reset times.
func exhaustedReset(rows []Capability, run Run, now time.Time) time.Time {
	var reset time.Time
	for _, row := range rows {
		if row.Name != run.Agent || (row.Status != "ok" && row.Status != "partial") {
			continue
		}
		for _, q := range row.Quotas {
			if q.Remaining != 0 || q.ResetsAt == nil || !q.ResetsAt.After(now) || !matchesQuota(run, q.Group) {
				continue
			}
			var span time.Duration
			switch q.Window {
			case "5h":
				span = 5 * time.Hour
			case "weekly":
				span = 7 * 24 * time.Hour
			default:
				continue
			}
			if !q.ResetsAt.After(now.Add(span)) && q.ResetsAt.After(reset) {
				reset = *q.ResetsAt
			}
		}
	}
	return reset
}

func matchesQuota(run Run, group string) bool {
	if run.Agent == "codex" {
		return group == "codex" || group == ""
	}
	if run.Agent != "agy" || run.Model == "" || run.Model == run.Agent {
		return false
	}
	// agy reports comma-separated display names, e.g. "Gemini Neon"
	// for gemini-neon. Never infer a match from a substring or group index.
	normalize := func(s string) string {
		return strings.ToLower(strings.Join(strings.Fields(s), "-"))
	}
	for _, model := range strings.Split(group, ",") {
		if normalize(model) == normalize(run.Model) {
			return true
		}
	}
	return false
}

func (t *Task) clearFailure() {
	t.FailureKind, t.TransientFailures = "", 0
}

// A claim alone is not progress. Changing failure categories cannot renew
// either budget. Only completion, an explicit wait or human recovery does.
func (t *Task) retryAfter(f taskFailure, now time.Time) {
	t.FailureKind, t.Error = f.kind, f.message(t.Error)
	switch f.kind {
	case failureOperation, FailureAuth, FailureConfig:
		// Explicit recovery required.
	case FailureNetwork, FailureRateLimit, FailureQuota:
		t.TransientFailures++
		if t.TransientFailures < transientFailureLimit {
			ready := now.Add(30 * backoff(t.TransientFailures))
			if f.reset.After(ready) {
				ready = f.reset.Add(time.Millisecond - 1)
			}
			t.ReadyMS = ready.UnixMilli()
			return
		}
		t.Error += "，已达重试上限，请核实后重新打开"
	default:
		t.Misses++
		if t.Misses < taskMissLimit {
			t.ReadyMS = now.Add(backoff(t.Misses)).UnixMilli()
			return
		}
	}
	t.Status, t.ResumeReceiptID, t.ReadyMS = "blocked", "", 0
}
