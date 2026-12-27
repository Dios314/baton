package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	drainBusy  = `{"draining":true,"active":2,"drained":false}`
	drainReady = `{"draining":true,"active":0,"drained":true}`
	drainOff   = `{"draining":false,"active":0,"drained":false}`
)

func TestDrainCommands(t *testing.T) {
	for _, tc := range []struct{ command, method, path, response string }{
		{"drain", "POST", "/daemon/drain", drainBusy},
		{"drain-status", "GET", "/daemon/drain", drainReady},
		{"resume", "POST", "/daemon/resume", drainOff},
	} {
		got, calls := exchange(t, "", []string{"daemon", tc.command}, tc.response)
		if got.code != 0 || got.out != tc.response || calls[0].uri != "/cli/api"+tc.path || calls[0].method != tc.method || calls[0].body != "" {
			t.Fatal(got, calls)
		}
	}
	args := []string{"daemon", "drain", "--timeout", "3s"}
	got, calls := exchange(t, "", args, drainBusy, drainReady)
	if got.code != 0 || got.out != drainReady || calls[0].method != "POST" || calls[1].method != "GET" || calls[1].uri != "/cli/api/daemon/drain" {
		t.Fatal(got, calls)
	}
	for _, invalid := range []string{drainOff, `{"drained":true}`, `{"draining":true,"active":5,"drained":true}`} {
		got, _ := exchange(t, "", args, drainBusy, invalid)
		if got.code != 1 || got.out != "" {
			t.Fatal(got)
		}
	}
	got = invoke("", "daemon", "--help")
	for _, want := range []string{"daemon drain [--timeout 30s]", "daemon drain-status", "daemon resume", "daemon restart"} {
		if got.code != 0 || !strings.Contains(got.out, want) {
			t.Fatal(want)
		}
	}
}

func TestDrainExplicitAPIAndTimeout(t *testing.T) {
	var writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/drain" {
			t.Error(r.URL.Path)
		}
		if r.Method == "POST" {
			writes.Add(1)
			io.WriteString(w, drainBusy)
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	start := time.Now()
	got := invoke("", "--api", server.URL+"/api", "daemon", "drain", "--timeout", "400ms")
	if got.code != 1 || got.out != "" || !strings.Contains(got.diag, "超时") || writes.Load() != 1 || time.Since(start) > 3*time.Second {
		t.Fatal(got, writes.Load())
	}
	got = invoke("", "daemon", "drain", "--api", server.URL+"/api")
	if got.code != 0 || got.out != drainBusy || writes.Load() != 2 {
		t.Fatal(got)
	}
}

func TestDrainRejectsInvalidArguments(t *testing.T) {
	for _, args := range []string{
		"daemon drain --timeout 0s", "daemon drain --timeout -1s", "daemon drain --timeout 5",
		"daemon resume --timeout 1s", "daemon drain-status x", "daemon drain --api http://external.invalid/api",
		"--api https://external.invalid/api daemon resume", "daemon drain --api file:///tmp",
		"daemon drain --api http://user@localhost", "daemon drain --api http://localhost/?q=x",
		"--api http://127.0.0.1:8080/api daemon restart",
	} {
		got, _ := exchange(t, "", strings.Fields(args))
		if got.code != 2 || got.out != "" {
			t.Fatal(args, got)
		}
	}
}
