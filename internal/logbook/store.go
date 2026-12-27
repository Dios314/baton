package logbook

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// Fixed-width UTC timestamps sort chronologically, including fractional seconds.
const timestamp = "2006-01-02T15:04:05.000000000Z"

const schema = `
CREATE TABLE IF NOT EXISTS baton_logs (
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 data TEXT NOT NULL CHECK (json_valid(data))
);
CREATE INDEX IF NOT EXISTS baton_logs_at ON baton_logs(data->>'at');
DROP TRIGGER IF EXISTS baton_logs_trim;`

// Init shares the project's database without changing its schema version.
func Init(db *sql.DB) error {
	return initWithLimit(db, maxProjectLogBytes)
}

func initWithLimit(db *sql.DB, limit int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(schema + retentionSchema); err != nil {
		return err
	}
	if err = retain(tx, time.Now(), limit); err != nil {
		return err
	}
	for _, f := range (&Query{}).filters() {
		// The column names come exclusively from the fixed list in filters.
		stmt := "CREATE INDEX IF NOT EXISTS baton_logs_" + f.name + " ON baton_logs(" + f.expr() + ",seq)"
		if strings.HasSuffix(f.name, "_id") {
			stmt += " WHERE " + f.expr() + " <> ''"
		}
		if _, err = tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Open creates the system log in a directory dedicated to this database.
func Open(dir string) (*sql.DB, error) {
	if dir == "" {
		return nil, os.ErrInvalid
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, os.ErrInvalid
	}
	if err = os.Chmod(root, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(root, "activity.sqlite")
	// Only open newly created files here. Closing an extra descriptor on a
	// live SQLite database can release process-wide advisory locks.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err == nil {
		if err = file.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	// Do not follow symlinks or silently leave a pre-existing WAL readable.
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		name := path + suffix
		info, err := os.Lstat(name)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !info.Mode().IsRegular() || !ok || stat.Nlink != 1 {
			return nil, os.ErrInvalid
		}
		if err = os.Chmod(name, 0600); err != nil {
			return nil, err
		}
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "_busy_timeout=5000&_journal_mode=WAL&_synchronous=FULL"}
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if err = initWithLimit(db, maxSystemLogBytes); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

var (
	machineName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,63}$`)
	identifier  = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,127}$`)
	modelName   = regexp.MustCompile(`^([a-zA-Z0-9][a-zA-Z0-9_-]*/)?[a-zA-Z0-9][a-zA-Z0-9_.@:-]*$`)
	credential  = regexp.MustCompile(`(?i)(^|/)(sk-(proj-|ant-)?[a-z0-9_-]{10,}|gh[pousr]_|github_pat_|xox[baprs]-|AKIA[A-Z0-9]{16}|AIza[A-Za-z0-9_-]{30})`)
	methodName  = regexp.MustCompile(`^(GET|HEAD|POST|PUT|PATCH|DELETE|CONNECT|OPTIONS|TRACE|OTHER)$`)
)

// Match registered ServeMux templates verbatim. A syntactically plausible
// path segment can still be a project name, file name or webhook secret.
var systemRoutes = strings.Fields(`/health /logs /agents /agents/models /agents/quota /skill /projects
 /imports /workspace /daemon/drain /daemon/resume /chat/sessions`)
var projectRoutes = strings.Fields(`logs export overview status context agent pause resume activate
 workspace images images/{image} chat chat/sessions chat/sessions/{thread}
 signals webhooks/{source} runtime runtime/{kind} runtime/env/reveal
 events events/{event} events/{event}/retry threads/{thread}
 questions questions/{qid} questions/{qid}/answer questions/{qid}/dismiss
 runs runs/{run} runs/{run}/draft runs/{run}/actions runs/{run}/operations
 scripts scripts/{name} scripts/{name}/versions scripts/{name}/versions/{version}
 tasks tasks/claim tasks/{task} tasks/{task}/wait tasks/{task}/{action}
 work work/{key} work/{key}/execution timers timers/{timer}
 wakeups wakeups/{key} wakeups/{key}/receipts wakeups/{key}/explain
 wakeups/{key}/cancel wakeups/{key}/check wakeups/{key}/pause wakeups/{key}/resume
 outbox operations operations/{op}/reconcile file files memories/{key}`)

func validRoute(route string) bool {
	path := strings.TrimPrefix(route, "/cli/api")
	if path == route {
		path = strings.TrimPrefix(path, "/api")
	}
	if tail, ok := strings.CutPrefix(path, "/projects/{id}/"); ok {
		return slices.Contains(projectRoutes, tail)
	}
	return slices.Contains(systemRoutes, path)
}

func validLevel(level string) bool {
	return level == "info" || level == "warn" || level == "error"
}

// Callers supply only structured identifiers and fixed action/state codes.
// Reject recognizable credential formats even if they fit the token syntax.
func safeToken(s string, syntax *regexp.Regexp) bool {
	return len(s) <= 200 && syntax.MatchString(s) && !credential.MatchString(s)
}

func (e *Entry) normalize() {
	e.At = e.At.UTC()
	if e.At.IsZero() || e.At.Year() < 0 || e.At.Year() > 9999 {
		e.At = time.Now().UTC()
	}
	if !validLevel(e.Level) {
		e.Level = "info"
	}
	if !safeToken(e.Kind, machineName) {
		e.Kind = "unknown"
	}
	if !safeToken(e.Action, machineName) {
		e.Action = "unknown"
	}
	for _, p := range []*string{
		&e.ProjectID, &e.ObjectID, &e.ThreadID, &e.EventID, &e.RunID, &e.TaskID,
		&e.WakeupID, &e.ReceiptID, &e.QuestionID, &e.ScriptID, &e.TimerID, &e.WorkID, &e.RequestID,
	} {
		if *p != "" && !safeToken(*p, identifier) {
			*p = ""
		}
	}
	for _, p := range []*string{&e.EventType, &e.State, &e.Previous, &e.Agent, &e.Effort, &e.Phase, &e.Outcome} {
		if *p != "" && !safeToken(*p, machineName) {
			*p = ""
		}
	}
	switch e.Reason {
	case "time", "event", "condition_met", "blocked", "cancelled", "timeout", "expired", "superseded",
		"retry", "retry_limit", "attempts_exhausted", "lease_expired", "interrupted", "shutdown",
		"failed", "error", "invalid", "unavailable", "conflict", "not_found", "forbidden", "unauthorized",
		"exit_code", "nonzero_exit", "verification_failed", "dismissed", "paused", "suppressed",
		"retry_exhausted", "lease_lost", "fenced", "agent_error", "script_failed", "canceled", "panic",
		"auth", "config", "network", "rate_limit", "quota", "cli", "unknown_operation",
		"internal", "client_error", "method_not_allowed", "restart", "script_exit", "render_failed",
		"manual_retry", "script_repair", "deferred", "check_retry", "wakeup_error", "reminder",
		"verify_pending", "verify_passed", "verify_blocked", "verify_retry", "wakeup_resume",
		"done", "answered", "unknown", "withdrawn", "stalled", "budget_exhausted", "frozen",
		"wait_question", "wait_wakeup", "fired", "disabled":
	default:
		e.Reason = ""
	}
	if !safeToken(e.Model, modelName) {
		e.Model = ""
	}
	if !methodName.MatchString(e.Method) {
		e.Method = ""
	}
	// Request.Pattern may also contain the registered HTTP method.
	if method, route, ok := strings.Cut(e.Route, " "); ok && methodName.MatchString(method) {
		e.Route = route
	}
	if e.Route != "unmatched" && !validRoute(e.Route) {
		e.Route = ""
	}
	if e.Status < 100 || e.Status > 599 {
		e.Status = 0
	}
}

// Append writes one entry in the caller's project transaction.
func Append(tx *sql.Tx, e Entry) error {
	return appendWithLimit(tx, e, maxProjectLogBytes)
}

// Only the database assigns sequence numbers. A fixed UTC representation
// makes the indexed JSON timestamp sortable across subsecond boundaries.
func appendWithLimit(tx *sql.Tx, e Entry, limit int64) error {
	e.normalize()
	e.Seq = 0
	data, err := json.Marshal(struct {
		Entry
		At string `json:"at"`
	}{e, e.At.Format(timestamp)})
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO baton_logs(data) VALUES(?)", string(data)); err != nil {
		return err
	}
	return retain(tx, time.Now(), limit)
}

// Write commits one standalone project entry.
func Write(db *sql.DB, e Entry) error {
	return writeWithLimit(db, e, maxProjectLogBytes)
}

// WriteSystem commits one entry to the system database opened by Open.
func WriteSystem(db *sql.DB, e Entry) error {
	return writeWithLimit(db, e, maxSystemLogBytes)
}

func writeWithLimit(db *sql.DB, e Entry, limit int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = appendWithLimit(tx, e, limit); err != nil {
		return err
	}
	return tx.Commit()
}
