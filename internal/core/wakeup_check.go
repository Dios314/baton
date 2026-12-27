package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Only the Bash host implements this capability. A check gets immutable
// document references and a reader, never a model session or writable Tools.
type wakeCheckRunner interface {
	RunWakeCheck(context.Context, Script, []Document, func(Document) (string, error)) (string, error)
}

const MaxWakeCheckOutput = 16 << 10

type wakeCheckAttempt struct {
	rule    Wakeup
	project Control
	script  Script
	problem string
	files   []Document
	limit   time.Duration
	expires time.Time
}

type wakeCheckResult struct {
	state, key, problem, summary string
}

// A Store has an exclusive lock on its project directory. Serialize checks
// even when a manual check moves the due time during an outstanding call.
var runningWakeChecks sync.Map // *Store -> struct{}

func (s *Store) stepWakeCheck(ctx context.Context, agent Agent) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, busy := runningWakeChecks.LoadOrStore(s, struct{}{}); busy {
		return false, nil
	}
	defer runningWakeChecks.Delete(s)

	var attempt wakeCheckAttempt
	err := s.transaction(func(tx *sql.Tx) error {
		return attempt.claim(tx, s.clock())
	})
	if err != nil || attempt.rule.Key == "" {
		return false, err
	}
	if attempt.limit == 0 {
		return true, nil // the deadline was processed during selection
	}
	result := attempt.run(ctx, agent, s.read)
	return true, s.transaction(func(tx *sql.Tx) error {
		now := s.clock()
		if ctx.Err() != nil {
			result = wakeCheckResult{problem: "检查上下文已结束，结果已丢弃"}
		}
		w, err := attempt.record(tx, result, now)
		if err != nil || w == nil {
			return err
		}
		return evaluateWakeup(tx, w, now)
	})
}

func (a *wakeCheckAttempt) claim(tx *sql.Tx, now time.Time) error {
	c, err := control(tx)
	if err != nil || c.Status != "active" || c.Owner != "" {
		return err
	}
	rules, err := list[Wakeup](tx, "wakeup", `AND data->>'state'='armed'
		AND data->>'$.trigger.kind'='until' AND data->>'$.trigger.condition.type'='check'
		AND data->>'check_due_ms'<=? ORDER BY data->>'check_due_ms',seq LIMIT 1`, now.UnixMilli())
	if err != nil || len(rules) == 0 {
		return err
	}
	w := rules[0]
	if w.Deadline != nil && !now.Before(*w.Deadline) {
		a.rule = w
		return evaluateWakeup(tx, &w, now)
	}
	a.project = c
	a.limit = 30 * time.Second
	if w.Deadline != nil {
		a.limit = min(a.limit, w.Deadline.Sub(now))
	}
	a.script, a.problem, err = wakeCheckScript(tx, w)
	if err != nil {
		return err
	}
	if a.script.ID != "" {
		a.limit = min(a.limit, time.Duration(a.script.Timeout)*time.Second)
		a.files, err = list[Document](tx, "doc", "AND (data->>'deleted') IS NOT 1 ORDER BY id")
		if err != nil {
			return err
		}
	}
	// Reserve this occurrence, independently of the rule deadline. A manual
	// reschedule supersedes the token. A crash leaves a bounded retry delay.
	a.expires = now.Add(a.limit)
	w.CheckDueMS = a.expires.Add(5 * time.Second).UnixMilli()
	a.rule = w
	return put(tx, "wakeup", w.Key, w)
}

// Missing, changed and unpublished scripts are observations of unknown, not
// instructions to run a replacement or to start a build/repair session.
func wakeCheckScript(tx *sql.Tx, w Wakeup) (Script, string, error) {
	d, err := activeScript(tx, w.Trigger.Condition.CheckID)
	switch {
	case errors.Is(err, ErrMissing):
		return Script{}, "检查脚本不存在", nil
	case errors.Is(err, ErrConflict):
		return Script{}, "检查脚本已停用或配置无效", nil
	case err != nil:
		return Script{}, "", err
	case d.AutoRepair:
		return Script{}, "检查脚本启用了自动修复", nil
	case d.SHA == "":
		return Script{}, "检查脚本尚未发布", nil
	case d.Version != w.CheckVersion || d.SHA != w.CheckSHA:
		return Script{}, "检查脚本版本已变更，请更新规则", nil
	}
	doc, err := get[Document](tx, "doc", d.Path)
	if errors.Is(err, ErrMissing) || err == nil && (doc.Deleted || doc.Path != d.Path || doc.SHA != d.SHA) {
		return Script{}, "检查脚本文件缺失或与发布版本不一致", nil
	}
	return d, "", err
}

func (a *wakeCheckAttempt) run(ctx context.Context, agent Agent, read func(Document) (string, error)) wakeCheckResult {
	if a.problem != "" {
		return wakeCheckResult{problem: a.problem}
	}
	runner, ok := agent.(wakeCheckRunner)
	if !ok {
		return wakeCheckResult{problem: "执行器不支持 Bash 检查"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.limit)
	defer cancel()
	out, err := runner.RunWakeCheck(ctx, a.script, a.files, read)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return wakeCheckResult{problem: "Bash 检查超时"}
	case errors.Is(err, context.Canceled):
		return wakeCheckResult{problem: "Bash 检查已取消"}
	case errors.Is(err, ErrUnavailable):
		return wakeCheckResult{problem: "Bash 不可用"}
	case errors.Is(err, ErrInvalidResult):
		return wakeCheckResult{problem: "检查输出超过限制"}
	case err != nil:
		return wakeCheckResult{problem: "检查材料读取失败或 Bash 执行失败"}
	}
	return parseWakeCheck(out)
}

// Require one unambiguous object. In particular, do not accept a second
// state overriding an earlier one. Never persist free-form output or stderr.
func parseWakeCheck(out string) wakeCheckResult {
	bad := wakeCheckResult{problem: "检查输出必须是包含合法 state 的单个 JSON 对象"}
	if len(out) > MaxWakeCheckOutput || !utf8.ValidString(out) {
		return bad
	}
	dec := json.NewDecoder(strings.NewReader(out))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return bad
	}
	fields := make(map[string]string)
	for dec.More() {
		k, err := dec.Token()
		if err != nil || k != "state" && k != "fingerprint" && k != "summary" {
			return bad
		}
		name := k.(string)
		if _, found := fields[name]; found {
			return bad
		}
		v, err := dec.Token()
		value, ok := v.(string)
		if err != nil || !ok {
			return bad
		}
		fields[name] = value
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return bad
	}
	if _, err := dec.Token(); err != io.EOF {
		return bad
	}
	switch state := fields["state"]; state {
	case "true", "false":
		key, summary := fields["fingerprint"], fields["summary"]
		if len(key) > 256 || len(summary) > 1024 || strings.IndexFunc(key+summary, unicode.IsControl) >= 0 {
			return bad
		}
		if key == "" {
			key = state
		}
		return wakeCheckResult{state: state, key: key, summary: summary}
	case "unknown":
		return wakeCheckResult{problem: "检查脚本返回 unknown"}
	default:
		return bad
	}
}

func (a *wakeCheckAttempt) record(tx *sql.Tx, result wakeCheckResult, now time.Time) (*Wakeup, error) {
	c, err := control(tx)
	if err != nil || c.Status != "active" || c.Owner != "" || c.ID != a.project.ID || c.Epoch != a.project.Epoch {
		return nil, err
	}
	prev := a.rule
	w, err := get[Wakeup](tx, "wakeup", prev.Key)
	if errors.Is(err, ErrMissing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cond := w.Trigger.Condition
	if w.State != "armed" || w.Revision != prev.Revision || w.CheckDueMS != prev.CheckDueMS ||
		w.CheckVersion != prev.CheckVersion || w.CheckSHA != prev.CheckSHA ||
		w.Trigger.Kind != "until" || cond == nil || cond.Type != "check" || cond.CheckID != prev.Trigger.Condition.CheckID {
		return nil, nil
	}
	if w.Deadline != nil && !now.Before(*w.Deadline) {
		return &w, nil // only the timeout policy can win
	}
	d, problem, err := wakeCheckScript(tx, w)
	if err != nil {
		return nil, err
	}
	if problem != "" {
		result = wakeCheckResult{problem: problem}
	} else if d != a.script || c.Revision != a.project.Revision {
		result = wakeCheckResult{problem: "检查期间脚本或项目材料已变更，结果已丢弃"}
	} else if !now.Before(a.expires) {
		result = wakeCheckResult{problem: "Bash 检查超时，结果已丢弃"}
	}
	seconds := cond.Interval
	if seconds == 0 {
		seconds = 60
	}
	seconds = max(5, min(86400, seconds))
	w.CheckedAt = &now
	w.CheckState, w.CheckFingerprint, w.LastError = result.state, result.key, result.problem
	switch result.state {
	case "true", "false":
		w.CheckFailures = 0
		w.CheckSummary = "条件未满足"
		if result.state == "true" {
			w.CheckSummary = "条件已满足"
		}
		if result.summary != "" {
			w.CheckSummary = result.summary
		}
	default:
		w.CheckState, w.CheckFingerprint, w.CheckSummary = "unknown", "", "检查结果未知"
		w.CheckFailures = max(1, w.CheckFailures+1)
		seconds = min(86400, seconds<<min(6, w.CheckFailures))
	}
	w.CheckDueMS = now.Add(time.Duration(seconds) * time.Second).UnixMilli()
	return &w, put(tx, "wakeup", w.Key, w)
}

func (s *Store) scheduleProbe(ctx context.Context, agent Agent) (bool, error) {
	worked, err := s.stepWakeCheck(ctx, agent)
	if worked {
		s.preferWork.Store(true)
	}
	return worked, err
}
