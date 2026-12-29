package main

import (
	"strings"
	"testing"
)

func TestChatSteerRun(t *testing.T) {
	setSession(t, "BATON_", "p", "other", "run-env")
	const summary = `{"project_id":"p","thread_id":"dev","chat_agent":"codex","execution":{"model":"m"}}`
	const receipt = `{"event_id":"ev-2","state":"pending","steer_run_id":"run-1"}`
	for _, tc := range []struct {
		args    string
		replies []string
		body    string
	}{
		{"chat send --thread dev --text 补充 --key k --steer-run run-1", []string{receipt},
			`{"thread_id":"dev","key":"k","text":"补充","steer_run_id":"run-1"}`},
		{"chat resume p dev --file - --key k --steer-run run-1", []string{summary, receipt},
			`{"thread_id":"dev","key":"k","text":"补充\n","agent":"codex","execution":{"model":"m"},"steer_run_id":"run-1"}`},
		{"chat send --text 排队 --key k", []string{`{"state":"pending"}`},
			`{"thread_id":"chat","key":"k","text":"排队"}`},
		{"chat resume dev --text 排队 --key k", []string{summary, `{"state":"pending"}`},
			`{"thread_id":"dev","key":"k","text":"排队","agent":"codex","execution":{"model":"m"}}`},
	} {
		got, calls := exchange(t, "补充\n", strings.Fields(tc.args), tc.replies...)
		last := calls[len(calls)-1]
		if got != (output{0, tc.replies[len(tc.replies)-1], ""}) || last.method != "POST" || last.uri != "/cli/api/projects/p/chat" {
			t.Fatal(tc.args, got, calls)
		}
		equalJSON(t, last.body, tc.body)
	}
}

func TestChatPull(t *testing.T) {
	const entries = `[{"event_id":"ev-1","payload":{"text":"按含税价计算"},"last_run_id":"run-1"},
 {"event_id":"ev-2","payload":{"text":"保留两位小数"}}]
`
	for _, tc := range []struct{ prefix, project, run, args, target, body, reply string }{
		{"BATON_", "p", "run-1", "chat pull", "p", `{"run_id":"run-1"}`, entries},
		{"AO_", "p", "run-2", "chat pull p", "p", `{"run_id":"run-2"}`, "[]"},
		{"BATON_", "p", "run-2", "chat pull --run run-1", "p", `{"run_id":"run-1"}`, entries},
		{"BATON_", "p", "run-1", "chat pull q --run run-3", "q", `{"run_id":"run-3"}`, "[]"},
		{"BATON_", "", "", "chat pull p --run run-1", "p", `{"run_id":"run-1"}`, entries},
	} {
		t.Run(tc.args, func(t *testing.T) {
			setSession(t, tc.prefix, tc.project, "dev", tc.run)
			got, calls := exchange(t, "", strings.Fields(tc.args), tc.reply)
			r := calls[0]
			if got != (output{0, tc.reply, ""}) || r.method != "POST" || r.uri != "/cli/api/projects/"+tc.target+"/chat/pull" || r.mime != "application/json" {
				t.Fatal(got, calls)
			}
			equalJSON(t, r.body, tc.body)
		})
	}
}

func TestChatQueue(t *testing.T) {
	setSession(t, "BATON_", "p", "other", "run-env")
	const receipt = `{"thread_id":"dev","event_id":"ev-2","images":[{"id":"image"}]}`
	for _, tc := range []struct{ args, project, body string }{
		{"chat queue --thread dev --event ev-2 --action edit --text 替换全文", "p",
			`{"thread_id":"dev","event_id":"ev-2","action":"edit","text":"替换全文"}`},
		{"chat queue p --thread dev --event ev-2 --action edit --file -", "p",
			`{"thread_id":"dev","event_id":"ev-2","action":"edit","text":" 第一行\n第二行\n"}`},
		{"chat queue q --thread dev --event ev-2 --action cancel", "q",
			`{"thread_id":"dev","event_id":"ev-2","action":"cancel"}`},
		{"chat queue --thread dev --event ev-2 --action now --run run-1", "p",
			`{"thread_id":"dev","event_id":"ev-2","action":"now","run_id":"run-1"}`},
	} {
		got, calls := exchange(t, " 第一行\n第二行\n", strings.Fields(tc.args), receipt)
		r := calls[0]
		if got != (output{0, receipt, ""}) || r.method != "POST" || r.uri != "/cli/api/projects/"+tc.project+"/chat/queue" || r.mime != "application/json" {
			t.Fatal(tc.args, got, calls)
		}
		equalJSON(t, r.body, tc.body)
	}
}

func TestChatQueueUsageDoesNotSend(t *testing.T) {
	for _, args := range []string{"chat pull", "chat pull p", "chat pull --run run-1", "chat pull ../bad --run run-1"} {
		got, _ := exchange(t, "", strings.Fields(args))
		if got.code != 2 || got.out != "" {
			t.Fatal(args, got)
		}
	}
	setSession(t, "BATON_", "p", "dev", "run-1")
	const queue = "chat queue --thread dev --event ev-2 --action "
	for _, args := range []string{
		"chat send --text x --steer-run ../bad", "chat resume dev --text x --steer-run=",
		"chat resume dev --steer-run run-1", "chat pull q", "chat pull --run ../bad", "chat pull --thread dev",
		"chat queue --event ev-2 --action cancel", "chat queue --thread dev --action cancel",
		"chat queue --thread ../bad --event e --action cancel", "chat queue --thread dev --event ../e --action now --run r",
		queue + "unknown", queue + "edit", queue + "edit --file -", queue + "edit --text x --file -",
		queue + "edit --text x --run r", queue + "edit --text x --image-id a", queue + "cancel --text x",
		queue + "cancel --run r", queue + "now", queue + "now --run ../bad", queue + "now --run r --text x",
	} {
		got, _ := exchange(t, " \n", strings.Fields(args))
		if got.code != 2 || got.out != "" || got.diag == "" {
			t.Fatal(args, got)
		}
	}
	setSession(t, "AO_", "other", "dev", "stale")
	t.Setenv("BATON_RUN_ID", "")
	if got, _ := exchange(t, "", []string{"chat", "pull"}); got.code != 2 {
		t.Fatal("used a run from another project", got)
	}
}
