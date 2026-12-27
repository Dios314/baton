package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"alwayson/internal/agent"
	"alwayson/internal/httpapi"
	"alwayson/internal/logbook"
)

func TestDaemonLogIsolationAndRestart(t *testing.T) {
	open := func(root string) *httpapi.Service {
		t.Helper()
		s, err := httpapi.New(root, agent.Demo{}, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		s.EnableSystemLogs()
		return s
	}
	root := t.TempDir()
	preview, cli := open(root), open(t.TempDir())
	h := preview.LogRequests(withLocalAgents(preview.Handler(""), cli.Handler("")))
	request := func(path string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "http://localhost"+path, nil)
		r.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("X-Request-ID") == "" {
			t.Fatalf("%s: status %d", path, w.Code)
		}
		return w
	}
	entries := func(prefix string) []logbook.Entry {
		t.Helper()
		var page logbook.Page
		if err := json.Unmarshal(request(prefix+"/api/logs", 200).Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page.Items
	}
	id := request("/cli/api/health", 200).Header().Get("X-Request-ID")
	request("/api/daemon/drain", 404)
	if rows := entries("/cli"); len(rows) != 2 || rows[0].Kind != "daemon" || rows[0].Action != "start" ||
		rows[1].RequestID != id || rows[1].Route != "/api/health" {
		t.Fatal("unexpected CLI timeline", rows)
	}
	if rows := entries(""); len(rows) != 2 || rows[1].Status != 404 {
		t.Fatal("unexpected preview timeline", rows)
	}
	preview.Close()
	h = open(root).Handler("")
	if rows := entries(""); len(rows) != 4 || rows[2].Action != "stop" || rows[3].Action != "start" || rows[2].Seq >= rows[3].Seq {
		t.Fatal("missing lifecycle", rows)
	}
}
