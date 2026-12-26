package main

import "testing"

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
