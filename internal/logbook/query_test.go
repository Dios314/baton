package logbook

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseLogQuery(t *testing.T) {
	q, err := Parse(nil)
	if err != nil || q != (Query{Limit: 100}) {
		t.Fatalf("defaults %+v: %v", q, err)
	}
	raw := "after=0&limit=500&level=error&since=2026-05-04T01:02:03.123456789%2B08:00&kind=event&action=queue"
	v, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	q, err = Parse(v)
	zero := int64(0)
	want := Query{After: &zero, Limit: 500, Level: "error", Kind: "event", Action: "queue", Since: time.Date(2026, 5, 3, 17, 2, 3, 123456789, time.UTC)}
	if err != nil || !reflect.DeepEqual(q, want) {
		t.Fatalf("got %+v: %v, want %+v", q, err, want)
	}
	for _, raw := range []string{
		"other=1", "after=", "before=0", "after=0&before=1", "after=1&after=1", "after=-1",
		"after=9223372036854775808", "before=-1", "after=%2B1", "before=1.5", "limit=0", "limit=-2", "limit=501",
		"limit=%201", "limit=10&limit=20", "since=2026-01-01", "since=2026-01-01T00:00:00",
		"since=2026-01-01T00:00:00%2B24:00", "since=2026-02-30T00:00:00Z", "since=2026-01-01T00:00:00,1Z",
		"level=INFO", "level=warning", "level=error+", "kind=", "action=run%0A", "task_id=../x", "object_id=%00",
		"thread_id=" + strings.Repeat("t", 500), "kind=1%27+OR+1=1", "request_id=x&request_id=y",
	} {
		v, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = Parse(v); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted %q: %v", raw, err)
		}
	}
	if _, err = Parse(url.Values{"level": nil}); !errors.Is(err, ErrInvalid) {
		t.Fatal("missing value")
	}
}

func TestDirectQueryValidation(t *testing.T) {
	db := testDB(t)
	neg, zero := int64(-1), int64(0)
	for _, q := range []Query{{Limit: -1}, {Limit: 501}, {Before: -2}, {After: &neg}, {After: &zero, Before: 2},
		{Level: "debug"}, {Kind: "bad kind"}, {Action: "bad\r"}, {RunID: "x' OR 1=1 --"}} {
		if _, err := Read(t.Context(), db, q); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted %+v: %v", q, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Read(ctx, db, Query{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read: %v", err)
	}
}

func TestLogPagination(t *testing.T) {
	db := testDB(t)
	p := readPage(t, db, Query{})
	b, err := json.Marshal(p)
	if err != nil || !strings.Contains(string(b), `"items":[]`) || p.More || p.Next != 0 || p.Gap || p.Latest != 0 || p.Oldest != 0 {
		t.Fatalf("empty: %s %v", b, err)
	}
	for i := 1; i <= 7; i++ {
		kind := "run"
		if i%2 == 0 {
			kind = "event"
		}
		if err = Write(db, Entry{Kind: kind, Action: "start"}); err != nil {
			t.Fatal(err)
		}
	}
	zero, two, four, future := int64(0), int64(2), int64(4), int64(90)
	for _, tc := range []struct {
		q    Query
		seq  []int64
		next int64
		more bool
	}{
		{Query{Limit: 3}, []int64{5, 6, 7}, 7, true},
		{Query{Limit: 3, Before: 5}, []int64{2, 3, 4}, 4, true},
		{Query{Limit: 3, Before: 4}, []int64{1, 2, 3}, 3, false},
		{Query{Before: 1}, nil, 0, false},
		{Query{Limit: 2, After: &zero}, []int64{1, 2}, 2, true},
		{Query{Limit: 3, After: &two}, []int64{3, 4, 5}, 5, true},
		{Query{Limit: 3, After: &four}, []int64{5, 6, 7}, 7, false},
		{Query{Limit: 2, Kind: "event"}, []int64{4, 6}, 6, true},
		{Query{Limit: 2, Kind: "event", Before: 6}, []int64{2, 4}, 4, false},
		{Query{Limit: 2, Kind: "event", After: &two}, []int64{4, 6}, 6, false},
		{Query{Kind: "task", After: &two}, nil, 7, false},
		{Query{After: &future}, nil, 90, false},
	} {
		p := readPage(t, db, tc.q)
		var seq []int64
		for _, e := range p.Items {
			seq = append(seq, e.Seq)
		}
		if p.Items == nil || !slices.Equal(seq, tc.seq) || p.Next != tc.next || p.More != tc.more || p.Oldest != 1 || p.Latest != 7 || p.Gap {
			t.Errorf("%+v got %+v", tc.q, p)
		}
	}
}

func TestAllLogFilters(t *testing.T) {
	db := testDB(t)
	at := time.Now().UTC().Truncate(time.Second).Add(100 * time.Nanosecond)
	e := Entry{Level: "warn", Kind: "http", Action: "request", State: "failed", Reason: "rate_limit", EventType: "task.pick", ProjectID: "p", ObjectID: "o", ThreadID: "th", EventID: "e", RunID: "r",
		TaskID: "t", WakeupID: "wa", ReceiptID: "rc", QuestionID: "q", ScriptID: "s", TimerID: "ti", WorkID: "w", RequestID: "req"}
	for _, entry := range []Entry{{At: at, Kind: "task", Action: "start"}, e} {
		if err := Write(db, entry); err != nil {
			t.Fatal(err)
		}
	}
	v, err := url.ParseQuery("level=warn&kind=http&action=request&state=failed&reason=rate_limit&event_type=task.pick&project_id=p&object_id=o&thread_id=th&event_id=e&run_id=r&task_id=t&wakeup_id=wa&receipt_id=rc&question_id=q&script_id=s&timer_id=ti&work_id=w&request_id=req")
	if err != nil {
		t.Fatal(err)
	}
	for k, value := range v {
		q, err := Parse(url.Values{k: value})
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		if p := readPage(t, db, q); len(p.Items) != 1 || p.Next != 2 {
			t.Errorf("filter %s: %+v", k, p)
		}
	}
	q, err := Parse(v)
	if err != nil {
		t.Fatal(err)
	}
	if p := readPage(t, db, q); len(p.Items) != 1 || p.Next != 2 {
		t.Fatalf("combined %+v", p)
	}
	q.ProjectID = "other"
	if p := readPage(t, db, q); len(p.Items) != 0 {
		t.Fatalf("cross-project match %+v", p)
	}
	for _, delta := range []time.Duration{-1, 1, 0} {
		if err = Write(db, Entry{At: at.Add(delta), Kind: "script", Action: "start"}); err != nil {
			t.Fatal(err)
		}
	}
	q = Query{Kind: "script", Since: at.In(time.FixedZone("offset", 3600))}
	if p := readPage(t, db, q); len(p.Items) != 2 || p.Items[0].Seq != 4 || p.Next != 5 {
		t.Fatalf("since %+v", p)
	}
}

func TestExpiryFollowCursors(t *testing.T) {
	db := testDB(t)
	expired := logJSON(time.Now().Add(-31 * 24 * time.Hour))
	if _, err := db.Exec("INSERT INTO baton_logs(data) VALUES(?),(?)", expired, expired); err != nil {
		t.Fatal(err)
	}
	if p := readPage(t, db, Query{}); len(p.Items) != 0 || p.Next != 2 || p.Gap || p.Oldest != 0 || p.Latest != 0 {
		t.Fatalf("empty tail: %+v", p)
	}
	checkUsage(t, db, 0)
	after := int64(0)
	q := Query{After: &after, Limit: 1}
	if p := readPage(t, db, q); !p.Gap || p.Next != 2 || p.More {
		t.Fatalf("all expired: %+v", p)
	}
	after = 2
	if p := readPage(t, db, q); p.Gap || p.Next != after {
		t.Fatalf("repeated warning: %+v", p)
	}
	for _, kind := range []string{"keep", "expired", "other", "keep", "expired"} {
		e := Entry{Kind: kind}
		if kind == "expired" {
			e.At = time.Now().Add(-31 * 24 * time.Hour)
		}
		if err := Write(db, e); err != nil {
			t.Fatal(err)
		}
	}
	if p := readPage(t, db, Query{Kind: "absent"}); p.Next != 7 || p.Gap {
		t.Fatalf("empty filtered tail: %+v", p)
	}
	q.Kind = "keep"
	for _, tc := range []struct {
		next      int64
		gap, more bool
	}{
		{3, false, true}, {6, true, false}, {7, true, false}, {7, false, false},
	} {
		p := readPage(t, db, q)
		if p.Next != tc.next || p.Gap != tc.gap || p.More != tc.more {
			t.Fatalf("after %d: %+v", after, p)
		}
		after = p.Next
	}
	if err := Write(db, Entry{Kind: "keep"}); err != nil {
		t.Fatal(err)
	}
	if p := readPage(t, db, q); p.Gap || len(p.Items) != 1 || p.Next != 8 {
		t.Fatalf("resume: %+v", p)
	}
}
