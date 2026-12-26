package main

import "testing"

func TestServerFromEnv(t *testing.T) {
	for _, tc := range []struct{ baton, ao, want string }{
		{"", "", "http://127.0.0.1:8787/cli"},
		{"", "http://localhost:1234/api/", "http://localhost:1234"},
		{"https://example.test/cli/api", "http://localhost:1234/api", "https://example.test/cli"},
		{"https://example.test/api/proxy/api/", "", "https://example.test/api/proxy"},
		{"invalid", "http://localhost:1234/api", "invalid"},
	} {
		t.Setenv("BATON_API", tc.baton)
		t.Setenv("AO_API", tc.ao)
		if got := serverFromEnv(); got != tc.want {
			t.Errorf("BATON_API=%q AO_API=%q: got %q, want %q", tc.baton, tc.ao, got, tc.want)
		}
	}
}
