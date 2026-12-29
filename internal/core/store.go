// Package core implements the persistent, per-project runtime. No conversation
// handle is stored here. Processes and model sessions can be replaced freely.
package core

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"alwayson/internal/logbook"

	_ "github.com/mattn/go-sqlite3"
)

var (
	ErrMissing       = errors.New("not found")
	ErrConflict      = errors.New("version or idempotency conflict")
	ErrInvalid       = errors.New("invalid input")
	ErrFenced        = errors.New("run no longer owns the project")
	ErrUnavailable   = errors.New("agent unavailable")
	ErrInvalidResult = errors.New("invalid session result")
	ErrPaused        = errors.New("project inactive")
	identifier       = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9._-]{0,63}$`)
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}
func ID(prefix string) string {
	var b [12]byte
	rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}
func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func fingerprint(v any) string  { b, _ := json.Marshal(v); return digest(b) }

type Project struct {
	ID        string   `json:"project_id"`
	Format    int      `json:"format_version"`
	Title     string   `json:"title"`
	Revision  int64    `json:"revision"`
	Timezone  string   `json:"timezone"`
	Mode      string   `json:"mode"`
	ReadOrder []string `json:"read_order"`
}

type Control struct {
	Project
	Agent  string `json:"agent,omitempty"`
	Status string `json:"status"`
	Epoch  int64  `json:"epoch"`
	Owner  string `json:"owner,omitempty"`
	Until  int64  `json:"lease_until_ms,omitempty"`
}

type Store struct {
	gate        *DrainGate
	workEnabled atomic.Bool
	preferWork  atomic.Bool // one ordinary turn after a due condition check
	db          *sql.DB
	dir         string
	lock        *os.File
	now         func() time.Time
	wake        chan struct{}
	logWarning  sync.Once
	renderMu    sync.Mutex
	activeMu    sync.Mutex
	sessionMu   sync.Mutex
	session     *session
	activeID    string
	stopRun     func()
}

// Records are discriminated JSON documents, so export can use the same format
// as storage. Only scheduling and deduplication need secondary indexes.
const schema = `
CREATE TABLE IF NOT EXISTS records(
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 kind TEXT NOT NULL, id TEXT NOT NULL, data TEXT NOT NULL CHECK(json_valid(data)),
 UNIQUE(kind,id)
);
CREATE UNIQUE INDEX IF NOT EXISTS source_key ON records(data->>'source',data->>'source_event_id') WHERE kind='event';
CREATE UNIQUE INDEX IF NOT EXISTS question_key ON records(data->>'thread_id',data->>'$.request.key') WHERE kind='question';
CREATE INDEX IF NOT EXISTS queue ON records(kind,data->>'state',seq);
CREATE INDEX IF NOT EXISTS threads ON records(kind,data->>'thread_id',seq);
CREATE INDEX IF NOT EXISTS due ON records(kind,data->>'state',data->>'due_ms');
PRAGMA user_version=1;
`

func openStore(dir string) (*Store, error) {
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root := filepath.Join(path, ".runtime")
	if err = os.MkdirAll(filepath.Join(root, "objects"), 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(root, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("directory already active: %w", err)
	}
	uri := url.URL{Scheme: "file", Path: filepath.Join(root, "state.sqlite"), RawQuery: "_busy_timeout=5000&_journal_mode=WAL&_synchronous=FULL&_txlock=immediate"}
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		lock.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, dir: path, lock: lock, now: time.Now, wake: make(chan struct{}, 1), gate: new(DrainGate)}
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err == nil && version > 1 {
		err = invalid("unsupported database version %d", version)
	}
	if err == nil && version == 0 {
		_, err = db.Exec(schema)
	}
	if err == nil {
		_, err = db.Exec(wakeSchema)
	}
	if err == nil {
		err = logbook.Init(db)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return errors.Join(s.db.Close(), s.lock.Close()) }
func (s *Store) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *Store) clock() time.Time { return s.now().UTC() }

type reader interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}

// The original request fingerprint is private storage metadata. It survives
// edits and restarts without becoming part of history, API responses or turns.
type storedEntry struct {
	*Entry
	ChatInputHash string `json:"chat_input_hash,omitempty"`
}

// Preserve arbitrary JSON numbers (for example 64-bit IDs) through event
// deduplication, cold reads and delivery to the script's standard input.
func decodeRecord(data []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if e, ok := dst.(*Entry); ok {
		record := storedEntry{Entry: e}
		if err := decoder.Decode(&record); err != nil {
			return err
		}
		e.chatInputHash = record.ChatInputHash
		return nil
	}
	return decoder.Decode(dst)
}

func get[T any](q reader, kind, id string) (v T, err error) {
	var raw []byte
	err = q.QueryRow("SELECT data FROM records WHERE kind=? AND id=?", kind, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrMissing
	}
	if err == nil {
		err = decodeRecord(raw, &v)
	}
	return
}

// tail is always a static SQL fragment. All values are bound as parameters.
func list[T any](q reader, kind, tail string, args ...any) ([]T, error) {
	rows, err := q.Query("SELECT data FROM records WHERE kind=? "+tail, append([]any{kind}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []T{}
	for rows.Next() {
		var raw []byte
		var v T
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = decodeRecord(raw, &v); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}

func put[T any](tx *sql.Tx, kind, id string, v T) error {
	return putRecord(tx, kind, id, v, "")
}

// Preserve the typed cause at settlement, before only the localized error
// message remains in the stored run.
func putRecord[T any](tx *sql.Tx, kind, id string, v T, reason string) error {
	value := any(v)
	if e, ok := value.(Entry); ok && e.chatInputHash != "" {
		value = storedEntry{&e, e.chatInputHash}
	}
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err = wakeChange(tx, kind, id, v); err != nil {
		return err
	}
	// Look up only the affected key. Map the old value through the same
	// metadata projection as the new one, including status-based records.
	var old []byte
	err = tx.QueryRow("SELECT data FROM records WHERE kind=? AND id=?", kind, id).Scan(&old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if bytes.Equal(old, b) {
		return nil
	}
	e := logFact(kind, id, v)
	if e.Kind == "" {
		e.Kind = kind
	}
	if reason != "" && (e.Reason == "" || e.Reason == "failed") {
		e.Reason = reason
	}
	e.Action = "create"
	if err == nil {
		e.Action = "update"
		if e.State != "" {
			var prior T
			if err = decodeRecord(old, &prior); err != nil {
				return err
			}
			e.Previous = factState(kind, prior)
			if r, ok := any(v).(Run); ok && kind == "run" && e.State == e.Previous {
				if r.State == "running" && r.External && !factRecord[Run](prior).External {
					e.Action = "launch"
				}
				if r.End != nil && r.UsageReported {
					e.Action = "usage"
				}
			}
		}
	}
	if _, err = tx.Exec("INSERT INTO records(kind,id,data) VALUES(?,?,?) ON CONFLICT(kind,id) DO UPDATE SET data=excluded.data", kind, id, string(b)); err != nil {
		return err
	}
	return logbook.Append(tx, e)
}
func (s *Store) transaction(fn func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	if err = flushWakeChanges(tx, s.clock()); err != nil {
		return err
	}
	return tx.Commit()
}
func control(q reader) (Control, error) { return get[Control](q, "meta", "project") }
func save(tx *sql.Tx, c Control) error  { return put(tx, "meta", "project", c) }
func (s *Store) Info() (Control, error) { return control(s.db) }

func New(dir, id, title, goal, zone string) (*Store, error) {
	if zone == "" {
		zone = "UTC"
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return nil, invalid("timezone")
	}
	if !identifier.MatchString(id) || strings.TrimSpace(title) == "" {
		return nil, invalid("project_id or title")
	}
	if fi, e := os.Lstat(dir); e == nil {
		if !fi.IsDir() {
			return nil, ErrConflict
		}
		items, e := os.ReadDir(dir)
		if e != nil {
			return nil, e
		}
		if len(items) != 0 {
			return nil, ErrConflict
		}
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	s, err := openStore(dir)
	if err != nil {
		return nil, err
	}
	c := Control{Project: Project{id, 1, title, 1, zone, "privileged", []string{"AGENTS.md", "goal.md", "memory/index.md"}}, Status: "active"}
	err = s.transaction(func(tx *sql.Tx) error {
		if _, e := control(tx); !errors.Is(e, ErrMissing) {
			if e != nil {
				return e
			}
			return ErrConflict
		}
		if e := seedEventLogs(tx); e != nil {
			return e
		}
		if e := save(tx, c); e != nil {
			return e
		}
		for path, text := range map[string]string{
			"AGENTS.md": "先读取 goal.md、memory/index.md 和本轮的 Baton Skill。缺少业务决定时使用 \"$BATON_CLI_PATH\" question ask，只依据已确认的答复行动。未提供客户端时按启动说明提问。\n",
			"goal.md":   goal, "memory/index.md": "# 项目记忆\n",
		} {
			doc, e := s.stage(path, text, "init")
			if e != nil {
				return e
			}
			if e = s.install(tx, doc, 1); e != nil {
				return e
			}
		}
		return nil
	})
	if err == nil {
		err = s.render()
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}
