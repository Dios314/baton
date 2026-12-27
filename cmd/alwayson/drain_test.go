package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDrainOnlyOnLocalCLIEntry(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	h := withLocalAgents(ok, ok)
	for _, tc := range []struct {
		path, peer, host string
		want             int
	}{
		{"/api/daemon/drain", "127.0.0.1:80", "localhost", 404},
		{"/api/daemon/resume", "10.0.0.1:80", "localhost", 404},
		{"/cli/api/daemon/drain", "10.0.0.1:80", "localhost", 404},
		{"/cli/api/daemon/resume", "127.0.0.1:80", "example.org", 404},
		{"/cli/api/daemon/drain", "[::1]:80", "[::1]:8787", 204},
	} {
		r := httptest.NewRequest("POST", tc.path, nil)
		r.RemoteAddr, r.Host = tc.peer, tc.host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatal(tc, w.Code)
		}
	}
}
