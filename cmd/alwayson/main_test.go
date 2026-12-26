package main

import (
	"alwayson/internal/agent"

	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestListenNetwork(t *testing.T) {
	for _, tc := range []struct {
		addr    string
		demo    bool
		network string
	}{
		{"127.0.0.1:8787", false, "tcp"},
		{"[::1]:8787", false, "tcp"},
		{"0.0.0.0:8787", true, "tcp4"},
		{"0.0.0.0:8787", false, ""},
		{":8787", true, ""},
		{"invalid", true, ""},
	} {
		got, err := listenNetwork(tc.addr, tc.demo)
		if got != tc.network || (err != nil) != (tc.network == "") {
			t.Errorf("%s demo=%t: %q, %v", tc.addr, tc.demo, got, err)
		}
	}
}

func TestDistinctProjectRoots(t *testing.T) {
	root := t.TempDir()
	preview, local := filepath.Join(root, "preview"), filepath.Join(root, "cli")
	if err := separateRoots(preview, local); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(preview, alias); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{root, preview, alias, filepath.Join(alias, "nested")} {
		if err := separateRoots(preview, path); err == nil {
			t.Fatal("accepted overlapping roots", path)
		}
	}
}

func TestLocalAgentsAreSeparate(t *testing.T) {
	status := func(code int) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/agents" {
				t.Error("incorrect API mount", r.URL.Path)
			}
			w.WriteHeader(code)
		})
	}
	handler := withLocalAgents(status(204), status(200))
	for _, c := range []struct {
		peer, host, path string
		want             int
	}{
		{"10.1.1.2:2000", "10.1.1.3:8787", "/api/agents", 204},
		{"127.0.0.1:2000", "127.0.0.1:8787", "/api/agents", 204},
		{"127.0.0.1:2000", "127.0.0.1:8787", "/cli/api/agents", 200},
		{"[::1]:2000", "localhost:8787", "/cli/api/agents", 200},
		{"10.1.1.2:2000", "localhost:8787", "/cli/api/agents", 404},
		{"127.0.0.1:2000", "untrusted.test", "/cli/api/agents", 404},
	} {
		r := httptest.NewRequest("GET", c.path, nil)
		r.RemoteAddr = c.peer
		r.Host = c.host
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%+v got %d", c, w.Code)
		}
	}
}

func TestLegacyDaemonWithoutClient(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("ALWAYSON_AO_BIN", "")
	h := new(agent.Host)
	if err := configureClient(h, "http://127.0.0.1:8787/api"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALWAYSON_AO_BIN", filepath.Join(t.TempDir(), "missing"))
	if err := configureClient(h, "http://127.0.0.1:8787/api"); err == nil {
		t.Fatal("bad explicit override silently ignored")
	}
}
