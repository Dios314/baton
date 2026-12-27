package main

import (
	"strings"
	"testing"
)

func TestProjectOverviewCommands(t *testing.T) {
	const reply = `{"project_id":"p","tasks":{"ready":3},"env_keys":["NAME"],"usage":{"tokens":12}}`
	check := func(args, project string) {
		t.Helper()
		got, calls := exchange(t, "", strings.Fields(args), reply)
		want := request{"GET", "/cli/api/projects/" + project + "/overview", "", ""}
		if got != (output{0, reply, ""}) || calls[0] != want {
			t.Fatalf("%s: %+v %+v", args, got, calls)
		}
	}
	check("project overview p", "p")
	check("context --project p", "p")
	setSession(t, "AO_", "old", "old-thread", "old-run")
	check("project overview", "old")
	check("context --project", "old")
	setSession(t, "BATON_", "p", "thread", "run")
	for _, args := range []string{"project overview", "context --project"} {
		check(args, "p")
		check(args+" other", "other")
	}
}

func TestProjectOverviewUsage(t *testing.T) {
	for _, prefix := range []string{"project overview", "context --project"} {
		for _, suffix := range []string{"", " ../p", " p q", " --thread", " p --run r", " p --thread t"} {
			args := prefix + suffix
			if got, _ := exchange(t, "", strings.Fields(args)); got.code != 2 || got.out != "" {
				t.Fatalf("%s: %+v", args, got)
			}
		}
	}
	setSession(t, "BATON_", "p", "t", "r")
	for _, args := range []string{"context --project --run r", "context p --project", "project overview --project"} {
		if got, _ := exchange(t, "", strings.Fields(args)); got.code != 2 || got.out != "" {
			t.Fatalf("%s: %+v", args, got)
		}
	}
}

func TestOverviewAndTaskVerificationHelp(t *testing.T) {
	got := invoke("", "--help")
	if got.code != 0 || got.diag != "" {
		t.Fatal(got)
	}
	for _, text := range []string{
		"project overview [PROJECT]", "context --project [PROJECT]",
		"context [PROJECT] [--thread NAME] [--run ID]",
		"[--verify SCRIPT]", "[--verify SCRIPT | --clear-verify]",
	} {
		if !strings.Contains(got.out, text) {
			t.Errorf("帮助缺少 %q", text)
		}
	}
}
