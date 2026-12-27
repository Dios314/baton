package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type quotaTaskHost struct {
	taskHost
	discover func(context.Context, string, string) ([]Capability, error)
}

func (h quotaTaskHost) Discover(ctx context.Context, kind, provider string) ([]Capability, error) {
	return h.discover(ctx, kind, provider)
}

func providerTaskHost(t *testing.T, kind string) taskHost {
	t.Helper()
	return taskHost{func(in Turn, tools *Tools) (Output, error) {
		check(t, tools.BeginExternal())
		defer tools.BindSession(t.Context(), in, nil)()
		_, err := tools.s.ClaimTask(TaskClaim{RunID: in.RunID})
		check(t, err)
		return Output{}, fmt.Errorf("codex: %w", &ProviderFailure{Kind: kind})
	}}
}

func TestProviderPermanentBlockAndReopen(t *testing.T) {
	for _, kind := range []string{FailureAuth, FailureConfig} {
		t.Run(kind, func(t *testing.T) {
			s, _ := taskFixture(t)
			ok, err := s.Step(t.Context(), providerTaskHost(t, kind), nil)
			if !ok || err == nil {
				t.Fatal(ok, err)
			}
			v := currentTask(t, s, "blocked")
			messages, err := s.Messages()
			check(t, err)
			if v.RunID != "" || v.FailureKind != kind || v.ReadyMS != 0 || v.Misses != 0 || v.TransientFailures != 0 ||
				len(messages) != 1 || messages[0].EventID != v.LastEvent || !strings.Contains(messages[0].Text, v.Error) {
				t.Fatal(v, messages)
			}
			v, err = s.ActTask(v.ID, "reopen", TaskAction{Version: v.Version})
			check(t, err)
			if v.Status != "todo" || v.FailureKind != "" || v.Error != "" || v.ReadyMS != 0 {
				t.Fatal(v)
			}
		})
	}
}

func TestProviderTransientBudgetSurvivesClaimsAndMisses(t *testing.T) {
	s, now := taskFixture(t)
	// Successful exits without completion consume only the original budget.
	for range 2 {
		ok, err := s.Step(t.Context(), taskHost{func(Turn, *Tools) (Output, error) { return Output{Outcome: "silent"}, nil }}, nil)
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		v := currentTask(t, s, "todo")
		*now = time.UnixMilli(v.ReadyMS)
	}
	for i := 1; i <= transientFailureLimit; i++ {
		kind := FailureNetwork
		if i == 2 {
			kind = FailureRateLimit
		}
		ok, err := s.Step(t.Context(), providerTaskHost(t, kind), nil)
		if !ok || err == nil {
			t.Fatal(ok, err)
		}
		if i == transientFailureLimit {
			break
		}
		v := currentTask(t, s, "todo")
		if v.TransientFailures != i || v.FailureKind != kind || v.Misses != 2 ||
			v.ReadyMS != now.Add(30*time.Second<<(i-1)).UnixMilli() {
			t.Fatal(i, v)
		}
		checkStoredTaskIDs(t, s, true)
		*now = time.UnixMilli(v.ReadyMS)
	}
	v := currentTask(t, s, "blocked")
	messages, err := s.Messages()
	check(t, err)
	if v.TransientFailures != transientFailureLimit || v.Misses != 2 || v.ReadyMS != 0 || len(messages) != 1 {
		t.Fatal(v, messages)
	}
	v, err = s.ActTask(v.ID, "reopen", TaskAction{Version: v.Version})
	check(t, err)
	if v.Misses != 0 || v.TransientFailures != 0 || v.FailureKind != "" {
		t.Fatal(v)
	}
}

func TestProviderQuotaDiscoveryAndRecovery(t *testing.T) {
	s, now := taskFixture(t)
	reset := now.Add(2 * time.Hour)
	calls := 0
	h := quotaTaskHost{providerTaskHost(t, FailureQuota), func(ctx context.Context, kind, name string) ([]Capability, error) {
		calls++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 2*time.Second || name != "codex" || kind != "quota" || s.db.Stats().InUse != 0 {
			t.Fatal("probe must run outside SQLite with a short timeout", kind, name, deadline)
		}
		return []Capability{{AgentInfo: AgentInfo{Name: name}, Status: "partial", Quotas: []QuotaWindow{
			{Group: "codex", Window: "5h", ResetsAt: &reset},
		}}}, nil
	}}
	ok, err := s.Step(t.Context(), h, nil)
	if !ok || err == nil || calls != 1 {
		t.Fatal(ok, err, calls)
	}
	v := currentTask(t, s, "todo")
	if v.ReadyMS != reset.UnixMilli() || v.FailureKind != FailureQuota || v.Misses != 0 || v.TransientFailures != 1 {
		t.Fatal(v)
	}
	*now = reset.Add(-time.Millisecond)
	checkStoredTaskIDs(t, s, true)
	*now = reset
	r, closeSession := leaseTask(t, s)
	defer closeSession()
	done, err := s.ActTask(v.ID, "complete", TaskAction{RunID: r.ID})
	check(t, err)
	if done.TransientFailures != 0 || done.FailureKind != "" || done.Status != "done" {
		t.Fatal(done)
	}
}

func TestProviderQuotaWindowSelection(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	soon, later, other := now.Add(time.Hour), now.Add(24*time.Hour), now.Add(48*time.Hour)
	past, distant := now.Add(-time.Minute), now.Add(30*24*time.Hour)
	run := Run{Agent: "agy", Model: "gemini-neon"}
	rows := []Capability{{AgentInfo: AgentInfo{Name: "agy"}, Status: "ok", Quotas: []QuotaWindow{
		{Group: "Gemini Neon Pro", Window: "weekly", ResetsAt: &other},
		{Group: "group 1", Window: "weekly", ResetsAt: &other},
		{Group: "Gemini Neon", Window: "weekly", Remaining: 0.1, ResetsAt: &other},
		{Group: "Gemini Neon", Window: "weekly", ResetsAt: &past},
		{Group: "Gemini Neon", Window: "weekly", ResetsAt: &distant},
		{Group: "Gemini Neon", Window: "weekly"},
		{Group: "Gemini Neon", Window: "5h", ResetsAt: &later},
		{Group: "Gemini Neon", Window: "monthly", ResetsAt: &other},
	}}, {AgentInfo: AgentInfo{Name: "codex"}, Status: "ok", Quotas: []QuotaWindow{
		{Group: "Gemini Neon", Window: "weekly", ResetsAt: &other},
	}}}
	if got := exhaustedReset(rows, run, now); !got.IsZero() {
		t.Fatal(got)
	}
	rows[0].Quotas = append(rows[0].Quotas,
		QuotaWindow{Group: "Gemini Neon, Gemini Carbon", Window: "weekly", ResetsAt: &later},
		QuotaWindow{Group: "Gemini Neon", Window: "5h", ResetsAt: &soon})
	if got := exhaustedReset(rows, run, now); !got.Equal(later) {
		t.Fatal(got)
	}
}

func TestProviderQuotaFallbackBounded(t *testing.T) {
	s, now := taskFixture(t)
	calls := 0
	h := quotaTaskHost{providerTaskHost(t, FailureRateLimit), func(context.Context, string, string) ([]Capability, error) {
		calls++
		return nil, errors.New("private probe failure")
	}}
	for i := 1; i <= transientFailureLimit; i++ {
		_, err := s.Step(t.Context(), h, nil)
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal(err)
		}
		if i < transientFailureLimit {
			v := currentTask(t, s, "todo")
			if v.ReadyMS != now.Add(30*time.Second<<(i-1)).UnixMilli() || strings.Contains(v.Error, "private") {
				t.Fatal(v)
			}
			*now = time.UnixMilli(v.ReadyMS)
		}
	}
	currentTask(t, s, "blocked")
	if calls != transientFailureLimit-1 {
		t.Fatal(calls)
	}
}

func TestProviderUnknownOperationWins(t *testing.T) {
	s, _ := taskFixture(t)
	h := quotaTaskHost{taskHost{func(in Turn, tools *Tools) (Output, error) {
		check(t, tools.BeginExternal())
		defer tools.BindSession(t.Context(), in, nil)()
		_, err := s.ClaimTask(TaskClaim{RunID: in.RunID})
		check(t, err)
		if _, err = tools.Execute(t.Context(), "order", map[string]any{"id": 1}); !errors.Is(err, ErrUnknown) {
			t.Fatal(err)
		}
		return Output{}, &ProviderFailure{Kind: FailureQuota}
	}}, func(context.Context, string, string) ([]Capability, error) {
		t.Fatal("unexpected quota probe")
		return nil, nil
	}}
	_, err := s.Step(t.Context(), h, func(context.Context, Operation) (string, error) { return "", errors.New("lost") })
	if err == nil {
		t.Fatal("expected error")
	}
	v := currentTask(t, s, "blocked")
	if v.FailureKind != failureOperation || v.TransientFailures != 0 || v.ReadyMS != 0 || !strings.Contains(v.Error, "未核实") {
		t.Fatal(v)
	}
	if _, err = s.ActTask(v.ID, "reopen", TaskAction{Version: v.Version}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func TestProviderBackoffSnapshotAndOrdinaryMissLimit(t *testing.T) {
	s, now := taskFixture(t)
	if _, err := s.Step(t.Context(), providerTaskHost(t, FailureNetwork), nil); err == nil {
		t.Fatal("expected failure")
	}
	before := currentTask(t, s, "todo")
	check(t, s.Control("pause"))
	data, err := s.Export()
	check(t, err)
	dst, err := Import(t.TempDir(), data)
	check(t, err)
	defer dst.Close()
	dst.now = func() time.Time { return *now }
	dst.EnableWork(true)
	check(t, dst.Control("activate"))
	v := currentTask(t, dst, "todo")
	if v.FailureKind != FailureNetwork || v.ReadyMS != before.ReadyMS || v.TransientFailures != 1 {
		t.Fatal(v)
	}
	for i := 1; i <= taskMissLimit; i++ {
		*now = time.UnixMilli(v.ReadyMS)
		ok, err := dst.Step(t.Context(), taskHost{func(Turn, *Tools) (Output, error) {
			return Output{Outcome: "silent"}, nil
		}}, nil)
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		v, err = dst.Task("one")
		check(t, err)
		if v.Misses != i || v.FailureKind != "" || v.TransientFailures != 1 || (v.Status == "blocked") != (i == taskMissLimit) {
			t.Fatal(v)
		}
	}
}
