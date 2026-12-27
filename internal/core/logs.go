package core

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"alwayson/internal/logbook"
)

// PruneLogs expires idle project logs independently of the business scheduler.
func (s *Store) PruneLogs(ctx context.Context) error {
	return logbook.Prune(ctx, s.db)
}

// Logs scopes queries to this database. Project IDs are not duplicated on disk.
func (s *Store) Logs(ctx context.Context, q logbook.Query) (logbook.Page, error) {
	var project string
	if err := s.db.QueryRowContext(ctx, "SELECT data->>'project_id' FROM records WHERE kind='meta' AND id='project'").Scan(&project); err != nil {
		return logbook.Page{}, err
	}
	if q.ProjectID != "" && q.ProjectID != project {
		return logbook.Page{}, logbook.ErrInvalid
	}
	q.ProjectID = ""
	page, err := logbook.Read(ctx, s.db, q)
	for i := range page.Items {
		page.Items[i].ProjectID = project
	}
	return page, err
}

// RecordLog is for independent observations outside a records transaction.
func (s *Store) RecordLog(e logbook.Entry) error {
	e.ProjectID = ""
	err := logbook.Write(s.db, e)
	if err != nil {
		s.logWarning.Do(func() { slog.Error("project_log.write_failed") })
	}
	return err
}

// Keep the migration marker separate from both exported records and the
// bounded timeline. Retention must never cause snapshots to be replayed.
func seedEventLogs(tx *sql.Tx) error {
	if _, err := tx.Exec("CREATE TABLE IF NOT EXISTS project_log_seed (id INTEGER PRIMARY KEY CHECK(id=1))"); err != nil {
		return err
	}
	result, err := tx.Exec("INSERT OR IGNORE INTO project_log_seed VALUES(1)")
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	rows, err := tx.Query(`SELECT id,data FROM records WHERE seq IN (
		SELECT seq FROM records WHERE kind='event' ORDER BY seq DESC LIMIT 100
	) ORDER BY seq`)
	if err != nil {
		return err
	}
	return logRestoredRows[Entry](tx, rows, "event", "")
}

// RETURNING identifies exactly the rows reset by recovery. Keep the SQL
// update so fields unknown to this version survive a restart.
func recoverRecords[T any](tx *sql.Tx, kind, from, to string) error {
	rows, err := tx.Query(`UPDATE records SET data=json_set(data,'$.state',?)
		WHERE kind=? AND data->>'state'=? RETURNING id,data`, to, kind, from)
	if err != nil {
		return err
	}
	return logRestoredRows[T](tx, rows, kind, from)
}

// Retain only the projections until the cursor closes, not the input payloads.
func logRestoredRows[T any](tx *sql.Tx, rows *sql.Rows, kind, previous string) error {
	defer rows.Close()
	var facts []logbook.Entry
	for rows.Next() {
		var id string
		var data []byte
		var value T
		if err := rows.Scan(&id, &data); err != nil {
			return err
		}
		if err := decodeRecord(data, &value); err != nil {
			return err
		}
		e := logFact(kind, id, value)
		e.Action = "snapshot"
		if previous != "" {
			e.Action, e.Previous, e.Reason = "update", previous, "restart"
		}
		facts = append(facts, e)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range facts {
		if err := logbook.Append(tx, e); err != nil {
			return err
		}
	}
	return nil
}

func logFailureReason(err error) string {
	var reason string
	var provider *ProviderFailure
	switch {
	case errors.Is(err, ErrUnknown):
		reason = failureOperation
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.Is(err, context.Canceled):
		reason = "cancelled"
	case errors.Is(err, ErrFenced):
		reason = "fenced"
	case errors.Is(err, ErrUnavailable):
		reason = "unavailable"
	case errors.Is(err, ErrConflict):
		reason = "conflict"
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrInvalidResult):
		reason = "invalid"
	case errors.Is(err, ErrScriptExit):
		reason = "script_exit"
	case errors.As(err, &provider) && provider != nil:
		switch provider.Kind {
		case FailureAuth, FailureConfig, FailureNetwork, FailureRateLimit, FailureQuota:
			reason = provider.Kind
		default:
			reason = FailureCLI
		}
	}
	return reason
}

func (s *Store) logBackgroundError(kind string, err error) {
	reason := logFailureReason(err)
	if reason == "" {
		reason = "internal"
	}
	_ = s.RecordLog(logbook.Entry{Kind: kind, Action: "error", Level: "error", Reason: reason})
}
