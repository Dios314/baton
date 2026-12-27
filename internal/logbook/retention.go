package logbook

import (
	"context"
	"database/sql"
	"time"
)

const (
	maxLogAge                = 30 * 24 * time.Hour
	maxProjectLogBytes int64 = 1 << 30
	maxSystemLogBytes  int64 = 5 << 30
	pruneBatch               = 512
	hasExpired               = "EXISTS(SELECT 1 FROM baton_logs WHERE data->>'at' < ?)"
)

// The scalar subquery runs only when upgrading a database without a counter.
// Keep it in the same transaction as the rows, including bulk deletes.
const retentionSchema = `
CREATE TABLE IF NOT EXISTS baton_log_usage (
 id INTEGER PRIMARY KEY CHECK(id=1),
 bytes INTEGER NOT NULL CHECK(bytes>=0),
 last_deleted INTEGER NOT NULL DEFAULT 0
);
INSERT INTO baton_log_usage(id,bytes)
 SELECT 1,(SELECT coalesce(sum(length(CAST(data AS BLOB))),0) FROM baton_logs)
 WHERE NOT EXISTS (SELECT 1 FROM baton_log_usage);
CREATE TRIGGER IF NOT EXISTS baton_logs_insert_bytes AFTER INSERT ON baton_logs BEGIN
 UPDATE baton_log_usage SET bytes=bytes+length(CAST(NEW.data AS BLOB));
END;
CREATE TRIGGER IF NOT EXISTS baton_logs_delete_bytes AFTER DELETE ON baton_logs BEGIN
 UPDATE baton_log_usage SET bytes=bytes-length(CAST(OLD.data AS BLOB)),
  last_deleted=max(last_deleted, OLD.seq);
END;
CREATE TRIGGER IF NOT EXISTS baton_logs_update_bytes AFTER UPDATE OF data ON baton_logs BEGIN
 UPDATE baton_log_usage SET bytes=bytes-length(CAST(OLD.data AS BLOB))+length(CAST(NEW.data AS BLOB));
END;`

func cutoff(now time.Time) string {
	return now.UTC().Add(-maxLogAge).Format(timestamp)
}

// Prune avoids taking a write lock on an idle database. Probe outside a
// transaction so concurrent readers never have to upgrade a read snapshot.
func Prune(ctx context.Context, db *sql.DB) error {
	before := cutoff(time.Now())
	var expired bool
	if err := db.QueryRowContext(ctx, "SELECT "+hasExpired, before).Scan(&expired); err != nil || !expired {
		return err
	}
	return deleteExpired(ctx, db, before)
}

func deleteExpired(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, before string) error {
	// Each batch seeks to the start of the time index. No OFFSET or sort
	// of the remaining history, even when many rows expire together.
	const stmt = `DELETE FROM baton_logs WHERE seq IN (
		SELECT seq FROM baton_logs WHERE data->>'at' < ? ORDER BY data->>'at',seq LIMIT ?
	)`
	for {
		result, err := db.ExecContext(ctx, stmt, before, pruneBatch)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n < pruneBatch {
			return err
		}
	}
}

// retain runs after acquiring the write lock. Evict by event time, even
// when the entry just appended is older than everything already stored.
func retain(tx *sql.Tx, now time.Time, limit int64) error {
	before := cutoff(now)
	var total int64
	var expired bool
	if err := tx.QueryRow("SELECT bytes,"+hasExpired+" FROM baton_log_usage", before).Scan(&total, &expired); err != nil {
		return err
	}
	if expired {
		if err := deleteExpired(context.Background(), tx, before); err != nil {
			return err
		}
		if total <= limit {
			return nil
		}
		if err := tx.QueryRow("SELECT bytes FROM baton_log_usage").Scan(&total); err != nil {
			return err
		}
	}
	for total > limit {
		rows, err := tx.Query(`SELECT length(CAST(data AS BLOB)) FROM baton_logs
			ORDER BY data->>'at',seq LIMIT ?`, pruneBatch)
		if err != nil {
			return err
		}
		n := 0
		for total > limit && rows.Next() {
			var size int64
			if err = rows.Scan(&size); err != nil {
				rows.Close()
				return err
			}
			total -= size
			n++
		}
		if err = rows.Close(); err != nil {
			return err
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if n == 0 {
			return sql.ErrNoRows
		}
		if _, err = tx.Exec(`DELETE FROM baton_logs WHERE seq IN (
			SELECT seq FROM baton_logs ORDER BY data->>'at',seq LIMIT ?
		)`, n); err != nil {
			return err
		}
	}
	return nil
}
