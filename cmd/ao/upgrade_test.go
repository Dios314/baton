package main

import "testing"

func TestUpgradeCLIRejectsRemoteAndSessions(t *testing.T) {
	t.Setenv("BATON_API", "")
	t.Setenv("AO_API", "")
	for _, args := range [][]string{
		{"--api", defaultAPI, "daemon", "upgrade", "--from", "dir"},
		{"daemon", "upgrade"}, {"daemon", "upgrade", "--from", "dir", "--timeout", "0s"},
		{"daemon", "upgrade", "--from", "dir", "--timeout", "25h"},
	} {
		if result := invoke("", args...); result.code != 2 {
			t.Fatal(result)
		}
	}
	t.Setenv("BATON_RUN_ID", "run-1")
	if result := invoke("", "daemon", "upgrade", "--from", "dir"); result.code != 2 {
		t.Fatal(result)
	}
}
