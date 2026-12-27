package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type Operation struct {
	ID      string         `json:"operation_id"`
	Thread  string         `json:"thread_id"`
	Key     string         `json:"key"`
	RunID   string         `json:"run_id"`
	Args    map[string]any `json:"args"`
	State   string         `json:"state"`
	Receipt string         `json:"receipt,omitempty"`
	At      time.Time      `json:"at"`
}

type Connector func(context.Context, Operation) (string, error)

// V1 always uses the host's privileges. The runtime checks input integrity
// and run ownership independently of this policy.
type Privileged struct{}

func (Privileged) Allow(string) error { return nil }

type Tools struct {
	taskClaimed bool
	submitted   bool
	s           *Store
	token       Run
	connector   Connector
	policy      Privileged
	docs        map[string]Document
	schedules   []Schedule
	cancels     map[string]int64
}

// Native CLIs can execute their own tools outside the runtime's operation
// ledger. Fence the launch and persist the replay policy before exec.
func (t *Tools) BeginExternal() error {
	return t.s.transaction(func(tx *sql.Tx) error {
		if _, err := t.s.guard(tx, t.token); err != nil {
			return err
		}
		t.token.External = true
		return put(tx, "run", t.token.ID, t.token)
	})
}

func (t *Tools) Read(path string) (string, error) {
	if err := t.policy.Allow("read_file"); err != nil {
		return "", err
	}
	if d, ok := t.docs[path]; ok {
		return t.s.read(d)
	}
	_, v, err := t.s.File(path)
	return v, err
}

// Candidate returns only an explicitly staged script. A previous project file
// cannot pass the build step just because the provider reported success.
func (t *Tools) Candidate(path string) (string, error) {
	d, ok := t.docs[path]
	if !ok || d.Source != t.token.ID || len(t.docs) != 1 {
		return "", invalid("expected only the requested script")
	}
	return t.s.read(d)
}
func (t *Tools) Write(path, content string) error {
	if err := t.policy.Allow("write_file"); err != nil {
		return err
	}
	if _, replacing := t.docs[path]; !replacing && len(t.docs) >= maxChanges {
		return invalid("staging limit")
	}
	d, err := t.s.stage(path, content, t.token.ID)
	if err != nil {
		return err
	}
	t.docs[path] = d
	return nil
}
func (t *Tools) Follow(sch Schedule) error {
	if err := t.policy.Allow("set_timer"); err != nil {
		return err
	}
	if sch.Every != 0 || sch.Daily != "" || !sch.Due.After(t.s.clock()) || len(t.schedules) >= 10 {
		return invalid("only future one-shot follow-ups allowed")
	}
	t.schedules = append(t.schedules, sch)
	return nil
}
func (t *Tools) Cancel(id string, version int64) error {
	if err := t.policy.Allow("cancel_timer"); err != nil {
		return err
	}
	t.cancels[id] = version
	return nil
}

func (t *Tools) Execute(ctx context.Context, key string, args map[string]any) (string, error) {
	if err := t.policy.Allow("invoke"); err != nil {
		return "", err
	}
	if t.connector == nil {
		return "", invalid("connector unavailable")
	}
	if strings.TrimSpace(key) == "" || args == nil {
		return "", invalid("operation key and args required")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s := t.s
	op := Operation{ID: fingerprint([]string{t.token.ProjectID, t.token.Thread, key}), Thread: t.token.Thread, RunID: t.token.ID, Key: key, Args: args, State: "started", At: s.clock()}
	err := s.transaction(func(tx *sql.Tx) error {
		if _, e := s.guard(tx, t.token); e != nil {
			return e
		}
		prev, e := get[Operation](tx, "operation", op.ID)
		switch {
		case errors.Is(e, ErrMissing):
			return put(tx, "operation", op.ID, op)
		case e != nil:
			return e
		case fingerprint(prev.Args) != fingerprint(args):
			return ErrConflict
		case prev.State != "succeeded":
			return ErrUnknown
		default:
			op = prev
			return nil
		}
	})
	if err != nil || op.State == "succeeded" {
		return op.Receipt, err
	}
	// Persist the receipt even if the lease was lost during the external call.
	result, err := t.connector(ctx, op)
	if err == nil && strings.TrimSpace(result) == "" {
		err = errors.New("missing tool receipt")
	}
	if err != nil {
		op.State = "unknown"
	} else {
		op.State = "succeeded"
		op.Receipt = result
	}
	if e := s.transaction(func(tx *sql.Tx) error { return put(tx, "operation", op.ID, op) }); e != nil {
		return "", errors.Join(ErrUnknown, e)
	}
	if err != nil {
		return "", errors.Join(ErrUnknown, err)
	}
	return result, nil
}

func (s *Store) Operations() ([]Operation, error) {
	return list[Operation](s.db, "operation", "ORDER BY seq DESC")
}

// Reconcile only records an observed result. It never repeats an external write.
func (s *Store) Reconcile(id, receipt string) error {
	if strings.TrimSpace(receipt) == "" {
		return invalid("receipt required")
	}
	return s.transaction(func(tx *sql.Tx) error {
		c, e := control(tx)
		if e != nil {
			return e
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		op, e := get[Operation](tx, "operation", id)
		if e != nil {
			return e
		}
		if op.State != "unknown" {
			return ErrConflict
		}
		op.State = "succeeded"
		op.Receipt = receipt
		return put(tx, "operation", id, op)
	})
}
func (t *Tools) checkpoint(a Ask) error {
	if err := a.Validate(); err != nil {
		return err
	}
	if _, err := t.Read(a.Resume.Work); errors.Is(err, ErrMissing) {
		data, err := json.Marshal(a)
		if err != nil {
			return err
		}
		return t.Write(a.Resume.Work, string(data))
	} else {
		return err
	}
}
