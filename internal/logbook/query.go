package logbook

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var ErrInvalid = errors.New("invalid log query")

type filter struct {
	name  string
	value *string
}

// Only filters defines column names, never request parameters.
func (f filter) expr() string { return "data->>'" + f.name + "'" }

func (q *Query) filters() []filter {
	return []filter{
		{"state", &q.State}, {"reason", &q.Reason}, {"event_type", &q.EventType},
		{"level", &q.Level}, {"kind", &q.Kind}, {"action", &q.Action},
		{"project_id", &q.ProjectID}, {"object_id", &q.ObjectID}, {"thread_id", &q.ThreadID},
		{"event_id", &q.EventID}, {"run_id", &q.RunID}, {"task_id", &q.TaskID},
		{"wakeup_id", &q.WakeupID}, {"receipt_id", &q.ReceiptID}, {"question_id", &q.QuestionID},
		{"script_id", &q.ScriptID}, {"timer_id", &q.TimerID}, {"work_id", &q.WorkID}, {"request_id", &q.RequestID},
	}
}

// time.Parse also accepts comma fractions, single-digit hours and +24:00.
var sinceFormat = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

// Parse accepts a single nonempty value for each supported query parameter.
func Parse(v url.Values) (Query, error) {
	var q Query
	fields := q.filters()
	for key, values := range v {
		if len(values) != 1 || values[0] == "" {
			return Query{}, ErrInvalid
		}
		s := values[0]
		switch key {
		case "after", "before", "limit":
			n, err := strconv.ParseUint(s, 10, 63)
			if err != nil || (n == 0 && key != "after") {
				return Query{}, ErrInvalid
			}
			switch key {
			case "after":
				after := int64(n)
				q.After = &after
			case "before":
				q.Before = int64(n)
			case "limit":
				if n > 500 {
					return Query{}, ErrInvalid
				}
				q.Limit = int(n)
			}
		case "since":
			if !sinceFormat.MatchString(s) {
				return Query{}, ErrInvalid
			}
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				return Query{}, ErrInvalid
			}
			q.Since = t.UTC()
		default:
			i := slices.IndexFunc(fields, func(f filter) bool { return f.name == key })
			if i < 0 {
				return Query{}, ErrInvalid
			}
			*fields[i].value = s
		}
	}
	if err := q.validate(); err != nil {
		return Query{}, err
	}
	return q, nil
}

func (q *Query) validate() error {
	if q.Limit == 0 {
		q.Limit = 100
	}
	if q.Limit < 1 || q.Limit > 500 || q.Before < 0 || (q.After != nil && (*q.After < 0 || q.Before != 0)) {
		return ErrInvalid
	}
	q.Since = q.Since.UTC()
	if q.Since.Year() < 0 || q.Since.Year() > 9999 {
		return ErrInvalid
	}
	for _, f := range q.filters() {
		s := *f.value
		if s == "" {
			continue
		}
		switch f.name {
		case "level":
			if !validLevel(s) {
				return ErrInvalid
			}
		case "kind", "action", "reason", "state", "event_type":
			if !safeToken(s, machineName) {
				return ErrInvalid
			}
		default:
			if !safeToken(s, identifier) {
				return ErrInvalid
			}
		}
	}
	return nil
}

func (q Query) selectPage() (string, []any) {
	stmt := "SELECT seq,data FROM baton_logs WHERE 1"
	var args []any
	order := " DESC"
	if q.After != nil {
		stmt += " AND seq>?"
		args = append(args, *q.After)
		order = " ASC"
	} else if q.Before != 0 {
		stmt += " AND seq<?"
		args = append(args, q.Before)
	}
	if !q.Since.IsZero() {
		stmt += " AND data->>'at'>=?"
		args = append(args, q.Since.Format(timestamp))
	}
	for _, f := range q.filters() {
		if *f.value == "" {
			continue
		}
		if strings.HasSuffix(f.name, "_id") {
			// Match the partial index predicate even for bound parameters.
			stmt += " AND " + f.expr() + " <> ''"
		}
		stmt += " AND " + f.expr() + "=?"
		args = append(args, *f.value)
	}
	return stmt + " ORDER BY seq" + order + " LIMIT ?", append(args, q.Limit+1)
}

// Read uses one snapshot for the unfiltered bounds and the filtered page.
func Read(ctx context.Context, db *sql.DB, q Query) (Page, error) {
	if err := q.validate(); err != nil {
		return Page{}, err
	}
	if err := Prune(ctx, db); err != nil {
		return Page{}, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Page{}, err
	}
	defer tx.Rollback()
	p := Page{Items: []Entry{}}
	// Separate min/max lookups let SQLite seek to each end of the primary key.
	const bounds = `SELECT coalesce((SELECT min(seq) FROM baton_logs),0),
		coalesce((SELECT max(seq) FROM baton_logs),0),
		coalesce((SELECT seq FROM sqlite_sequence WHERE name='baton_logs'),0),
		(SELECT last_deleted FROM baton_log_usage)`
	var high, lastDeleted int64
	if err = tx.QueryRowContext(ctx, bounds).Scan(&p.Oldest, &p.Latest, &high, &lastDeleted); err != nil {
		return Page{}, err
	}
	stmt, args := q.selectPage()
	rows, err := tx.QueryContext(ctx, stmt, args...)
	if err != nil {
		return Page{}, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(p.Items) == q.Limit {
			p.More = true
			break
		}
		var seq int64
		var data []byte
		if err = rows.Scan(&seq, &data); err != nil {
			return Page{}, err
		}
		var e Entry
		if err = json.Unmarshal(data, &e); err != nil {
			return Page{}, err
		}
		e.Seq = seq
		p.Items = append(p.Items, e)
	}
	if err = rows.Err(); err != nil {
		return Page{}, err
	}
	if q.After == nil {
		slices.Reverse(p.Items)
	}
	if len(p.Items) > 0 {
		p.Next = p.Items[len(p.Items)-1].Seq
	} else if q.After != nil {
		p.Next = max(*q.After, high)
	} else if q.Before == 0 {
		p.Next = high
	}
	// Only report holes crossed by this page. A filter can skip retained
	// rows, and a deleted tail can extend beyond the last surviving seq.
	if q.After != nil && p.Next-*q.After > int64(len(p.Items)) {
		p.Gap = *q.After < p.Oldest-1 || p.Next > p.Latest
		// The common case has no deletions past the cursor. In particular,
		// a sparse filter must not scan the entire retained log on a miss.
		if !p.Gap && *q.After < lastDeleted {
			const span = "SELECT count(*) FROM baton_logs WHERE seq>? AND seq<=?"
			var kept int64
			if err = tx.QueryRowContext(ctx, span, *q.After, p.Next).Scan(&kept); err != nil {
				return Page{}, err
			}
			p.Gap = kept != p.Next-*q.After
		}
	}
	return p, nil
}
