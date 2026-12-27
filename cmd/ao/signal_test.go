package main

import (
	"strings"
	"testing"
)

func TestSignalCLI(t *testing.T) {
	setSession(t, "BATON_", "p", "chat", "r")
	for _, tc := range []struct{ args, input, project, body string }{
		{"signal list", "", "p", ""},
		{"signal list other", "", "other", ""},
		{"signal emit --source ci --type build.completed --key build-1024 --data -",
			`{"success":true,"id":123456789123456789}`, "p",
			`{"source":"ci","type":"build.completed","source_event_id":"build-1024","payload":{"success":true,"id":123456789123456789}}`},
		{"signal emit other --source ci --type ok --key k", "", "other",
			`{"source":"ci","type":"ok","source_event_id":"k","payload":{}}`},
	} {
		t.Run(tc.args, func(t *testing.T) {
			reply, method := "[]", "GET"
			if tc.body != "" {
				reply, method = `{"signal_id":"sig-1"}`, "POST"
			}
			got, calls := exchange(t, tc.input, strings.Fields(tc.args), reply)
			r := calls[0]
			uri := "/cli/api/projects/" + tc.project + "/signals"
			if method == "POST" && tc.project == "p" {
				uri += "?run_id=r"
			}
			if got != (output{0, reply, ""}) || r.method != method || r.uri != uri {
				t.Fatal(got, r)
			}
			if tc.body != "" {
				equalJSON(t, r.body, tc.body)
			} else if r.body != "" {
				t.Fatal(r)
			}
		})
	}
}

func TestSignalCLIUsage(t *testing.T) {
	setSession(t, "BATON_", "p", "chat", "r")
	const emit = "signal emit --source ci --type build.completed "
	for _, args := range []string{"signal", "signal list ../p", "signal list p extra", "signal list --source ci",
		"signal emit --type build.completed --key k", "signal emit --source ci --key k",
		emit, emit + "--key k --data []", emit + "--key k --data null", emit + "--key k --target chat",
		emit + "--key k --source ../x", emit + "--key k --type ../x",
	} {
		got, _ := exchange(t, "", strings.Fields(args))
		if got.code != 2 || got.out != "" {
			t.Fatal(args, got)
		}
	}
	got := invoke("", "signal", "--help")
	if got.code != 0 || !strings.Contains(got.out, "signal emit") || !strings.Contains(got.out, "signal list") {
		t.Fatal(got)
	}
}
