package main

import "testing"

func TestLoopbackConfig(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "localhost:8790", "[::1]:8080"} {
		if _, err := localAddr(addr, true); err != nil {
			t.Error(addr, err)
		}
	}
	for _, addr := range []string{":0", "0.0.0.0:80", "[::]:80", "example.org:1", "127.0.0.1:65536", "127.0.0.1:http"} {
		if _, err := localAddr(addr, true); err == nil {
			t.Error("allowed listener", addr)
		}
	}
	for raw, want := range map[string]string{
		defaultAPI + "/":            defaultAPI,
		"http://localhost:8787/api": "http://127.0.0.1:8787/api",
		"http://[::1]:9000/cli/api": "http://[::1]:9000/cli/api",
	} {
		if got, err := apiBase(raw); err != nil || got != want {
			t.Errorf("%s: got %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{
		"http://127.0.0.1.evil/api", "http://192.168.0.1/api", "http://127.0.0.1:0/api",
		"http://user@localhost/api", "file:///api", "http://localhost/other/api",
		defaultAPI + "?x=1", defaultAPI + "#foo", defaultAPI + "/../api", "http://localhost/%61pi",
	} {
		if _, err := apiBase(raw); err == nil {
			t.Error("allowed upstream", raw)
		}
	}
}
