package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"alwayson/internal/logbook"
)

func TestLogsCLI(t *testing.T) {
	const page = `{"items":[],"next":23,"more":false,"oldest":1,"latest":23,"gap":false}`
	check := func(args, path string) {
		t.Helper()
		got, calls := exchange(t, "", strings.Fields(args), page)
		if got.code != 0 || got.diag != "" || calls[0] != (request{"GET", "/cli/api" + path, "", ""}) {
			t.Fatalf("%s: %+v %+v", args, got, calls)
		}
		equalJSON(t, got.out, page)
	}
	setSession(t, "AO_", "old", "thread", "run")
	check("logs", "/projects/old/logs")
	setSession(t, "BATON_", "current", "thread", "run")
	check("logs", "/projects/current/logs")
	check("logs other --before 30", "/projects/other/logs?before=30")
	check("logs --system", "/logs")
	check("logs --system other --kind http", "/logs?kind=http&project_id=other")
	check("logs other --system", "/logs?project_id=other")
	check("logs --system --project other", "/logs?project_id=other")
	check("logs p --event ev --run r --task t --thread th --script sc --wakeup w --receipt rc "+
		"--timer tm --question q --work wk --object o --request req --kind task --action create "+
		"--level warn --since 2026-12-27T15:04:05+08:00 --after=0 --limit 500",
		"/projects/p/logs?action=create&after=0&event_id=ev&kind=task&level=warn&limit=500&object_id=o"+
			"&question_id=q&receipt_id=rc&request_id=req&run_id=r&script_id=sc&since=2026-12-27T15%3A04%3A05%2B08%3A00"+
			"&task_id=t&thread_id=th&timer_id=tm&wakeup_id=w&work_id=wk")
}

func TestLogsPageMetadata(t *testing.T) {
	const page = `{"items":[{"seq":9007199254740993,"at":"2026-12-27T00:00:00Z","level":"info","kind":"run","action":"finish","exit_code":0}],"next":9007199254740993,"more":true,"oldest":2,"latest":9007199254740995,"gap":false}`
	reply := strings.Replace(page, `"exit_code":0`, `"exit_code":0,"stdout":"private"`, 1)
	got, _ := exchange(t, "", []string{"logs", "p"}, reply)
	if got.code != 0 || got.diag != "" {
		t.Fatal(got)
	}
	equalJSON(t, got.out, page)
}

func TestLogsUsage(t *testing.T) {
	for _, args := range []string{
		"logs", "logs ../bad", "logs p other", "logs --system ../bad",
		"logs p --project q", "logs p --event", "logs p --task --follow",
		"logs --system --request=", "logs p --after 0 --after 2", "logs p --unknown",
		"daemon logs", // 旧命令仍拒绝 API 覆盖。
	} {
		got, _ := exchange(t, "", strings.Fields(args))
		if got.code != 2 || got.out != "" {
			t.Fatalf("%s: %+v", args, got)
		}
	}
	for _, args := range [][]string{{"--help"}, {"logs", "--help"}} {
		got := invoke("", args...)
		for _, want := range []string{"logs [PROJECT]", "--system", "--after", "--before", "--follow", "NDJSON", "Ctrl+C", "30 天", "每个项目上限 1 GiB", "系统日志上限 5 GiB"} {
			if got.code != 0 || !strings.Contains(got.out, want) {
				t.Errorf("帮助缺少 %s", want)
			}
		}
	}
}

func TestLogsFollowPages(t *testing.T) {
	got, calls := exchange(t, "", strings.Fields("logs --system p --follow --after 0 --limit 2 --level warn"),
		`{"items":[{"seq":4,"payload":"private"},{"seq":6}],"gap":true,"oldest":4,"latest":20,"next":6,"more":true}`,
		`{"items":[{"seq":8},{"seq":12}],"latest":20,"next":12,"more":true}`,
		`{"items":[{"seq":12}],"next":12,"more":true}`)
	if got.code != 1 || !strings.Contains(got.diag, "gap") || !strings.Contains(got.diag, "递增") ||
		strings.Contains(got.out, "private") || strings.Contains(got.out, "gap") {
		t.Fatal(got)
	}
	for i, after := range []string{"0", "6", "12"} {
		want := "/cli/api/logs?after=" + after + "&level=warn&limit=2&project_id=p"
		if calls[i] != (request{"GET", want, "", ""}) {
			t.Fatal(calls)
		}
	}
	lines := strings.Split(strings.TrimSuffix(got.out, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatal(got.out)
	}
	for i, seq := range []int64{4, 6, 8, 12} {
		var e logbook.Entry
		if err := json.Unmarshal([]byte(lines[i]), &e); err != nil || e.Seq != seq {
			t.Fatalf("第 %d 条 %q", i+1, lines[i])
		}
	}
}

type logTransport func(*http.Request) (*http.Response, error)

func (f logTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLogsFollowBackoffAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		steps := []struct {
			query string
			at    time.Duration
			body  string
		}{
			{"before=8", 0, `{"items":[{"seq":7}],"next":7,"more":true}`},
			{"after=7", 0, `{"items":[],"next":10,"latest":10}`},
			{"after=10", 250 * time.Millisecond, `{"items":[],"next":10,"latest":10}`},
			{"after=10", 750 * time.Millisecond, `{"items":[{"seq":13}],"next":13}`},
			{"after=13", time.Second, `{"items":[],"next":13}`},
		}
		transport := logTransport(func(r *http.Request) (*http.Response, error) {
			if len(steps) == 0 || r.URL.RawQuery != steps[0].query || time.Since(start) != steps[0].at {
				t.Fatalf("意外轮询 %s at %v", r.URL.RawQuery, time.Since(start))
			}
			body := steps[0].body
			steps = steps[1:]
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		var out bytes.Buffer
		c := client{base: defaultAPI, http: &http.Client{Transport: transport}, out: &out, diag: io.Discard}
		time.AfterFunc(1100*time.Millisecond, cancel)
		err := c.readLogs(ctx, "/logs", url.Values{"before": {"8"}}, 0, true)
		if err != nil || len(steps) != 0 || time.Since(start) != 1100*time.Millisecond || bytes.Count(out.Bytes(), []byte("\n")) != 2 {
			t.Fatal(err, steps, time.Since(start), out.String())
		}
	})
}

func TestLogsCancelDuringRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	transport := logTransport(func(r *http.Request) (*http.Response, error) {
		cancel()
		if r.Context().Err() != context.Canceled {
			t.Fatal("HTTP 请求未收到中止信号")
		}
		return nil, context.Canceled
	})
	c := client{base: defaultAPI, http: &http.Client{Transport: transport}, out: io.Discard, diag: io.Discard}
	if err := c.readLogs(ctx, "/logs", url.Values{}, 0, true); err != nil {
		t.Fatal(err)
	}
}

func TestLogsStopOnError(t *testing.T) {
	for _, body := range []string{
		`{"error":"private"}`, `{"items":[{"seq":1}],"next":2,"more":true}`,
		`{"items":[],"next":0,"more":true}`, `{"items":[{"seq":1},{"seq":1}],"next":1}`,
	} {
		got, _ := exchange(t, "", []string{"logs", "p", "--follow"}, body)
		if got.code != 1 || got.out != "" || strings.Contains(got.diag, "private") {
			t.Fatal(got)
		}
	}
}

func TestLogsNoReplayOrErrorEcho(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{403, `{"error":"private"}`, "HTTP 403"},
		{200, `{"items":[{"seq":1}],"next":1,"more":true}`, "输出日志失败"},
	} {
		calls := 0
		transport := logTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls > 1 || r.Method != "GET" || r.Body != nil {
				t.Fatal("请求重复或有请求体")
			}
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		reader, writer := io.Pipe()
		reader.Close()
		c := client{base: defaultAPI, http: &http.Client{Transport: transport}, out: writer, diag: io.Discard}
		err := c.readLogs(t.Context(), "/logs", url.Values{"after": {"0"}}, 0, true)
		writer.Close()
		if calls != 1 || err == nil || err.Error() != tc.want {
			t.Fatal(calls, err)
		}
	}
}

func TestLogsFollowExpiredEmptyPage(t *testing.T) {
	got, calls := exchange(t, "", strings.Fields("logs p --follow --after 8"),
		`{"items":[],"gap":true,"oldest":0,"latest":0,"next":17}`,
		`{"items":[{"seq":18}],"gap":false,"oldest":18,"latest":18,"next":18,"more":true}`,
		`{"items":[{"seq":18}],"next":18}`)
	if len(calls) != 3 || calls[1].uri != "/cli/api/projects/p/logs?after=17" || calls[2].uri != "/cli/api/projects/p/logs?after=18" ||
		strings.Count(got.diag, "gap") != 1 || strings.Count(got.out, `"seq":18`) != 1 {
		t.Fatal(got, calls)
	}
}
