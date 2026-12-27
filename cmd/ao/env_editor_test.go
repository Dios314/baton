package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEnvRevealRequiresOptIn(t *testing.T) {
	t.Setenv("BATON_PROJECT_ID", "demo")
	for _, args := range []string{
		"env reveal demo",
		"env reveal --show-values",
		"env reveal demo --show-values=false",
		"env reveal demo --show-values=private",
		"env reveal demo -- --show-values",
		"env reveal demo --show-values extra",
		"env reveal demo --show-values --revision 1",
		"env list demo --show-values",
	} {
		got, _ := exchange(t, "", strings.Fields(args))
		if got.code != 2 || got.out != "" || got.diag == "" || strings.Contains(got.diag, "private") {
			t.Fatalf("错误参数 %q 未被安全拒绝", args)
		}
	}
	const reply = `{"project_id":"demo","revision":8,"active":"dev","items":{"STAGE":"test","API_KEY":"${secret.DOCS}"},"profile_keys":["STAGE"]}`
	for _, opt := range []string{"--show-values", "--show-values=true"} {
		got, calls := exchange(t, "", []string{"env", "reveal", "demo", opt}, reply)
		r := calls[0]
		if got != (output{0, reply, ""}) || r.method != "POST" || r.uri != "/cli/api/projects/demo/runtime/env/reveal" || r.mime != "application/json" {
			t.Fatalf("显式查看失败，退出码 %d，路由 %s %s", got.code, r.method, r.uri)
		}
		equalJSON(t, r.body, "{}")
	}
}

func TestEnvReplace(t *testing.T) {
	const values = `{"STAGE":"  开发\n环境  ","API_KEY":"${secret.DOCS}","EMPTY":""}`
	for _, tc := range []struct {
		name, stdin, value, revision, receipt string
		args                                  []string
	}{
		{"参数", "", values, "8", "9", []string{values, "--revision", "8"}},
		{"标准输入", "  " + values + "\n", values, "9007199254740993", "9007199254740994", []string{"--revision=9007199254740993", "-"}},
		{"清空", "", "{}", "1", "9", []string{"--revision", "1", "--", "{}"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := `{"ok":true,"revision":` + tc.receipt + "}\n"
			got, calls := exchange(t, tc.stdin, append([]string{"env", "replace", "demo"}, tc.args...), reply)
			r := calls[0]
			if got != (output{0, reply, ""}) || r.method != "POST" || r.uri != "/cli/api/projects/demo/runtime" || r.mime != "application/json" {
				t.Fatalf("替换失败，退出码 %d，路由 %s %s", got.code, r.method, r.uri)
			}
			equalJSON(t, r.body, `{"op":"env.replace","revision":`+tc.revision+`,"value":`+tc.value+`}`)
		})
	}
}

func TestEnvReplaceRejectsInvalidInput(t *testing.T) {
	for _, args := range [][]string{
		{"{}"}, {"--revision", "1"}, {"{}", "--revision"},
		{"{}", "--revision=0"}, {"{}", "--revision", "-1"}, {"{}", "--revision=private"},
		{"{}", "--revision=9223372036854775808"}, {"{}", "--revision=2", "private"},
		{"{}", "--revision=2", "--show-values"},
	} {
		got, _ := exchange(t, "", append([]string{"env", "replace", "demo"}, args...))
		if got.code != 2 || got.out != "" || got.diag == "" || strings.Contains(got.diag, "private") {
			t.Fatal("参数错误时应在发请求前退出且不回显输入")
		}
	}
	for _, input := range []string{
		"", "null", "[]", `"private"`, `{"K":"private"`, `{} {}`,
		`{"private":null}`, `{"private":1}`, `{"private":false}`,
		`{"BAD.KEY":"private"}`,
		`{"K":["private"]}`, `{"K":{"A":"private"}}`, `{"K":"private","K":"other"}`,
	} {
		got, _ := exchange(t, input, []string{"env", "replace", "demo", "-", "--revision", "2"})
		if got.code == 0 || got.out != "" || got.diag == "" || strings.Contains(got.diag, "private") {
			t.Fatal("无效 JSON 输入应在发请求前被拒绝且不回显内容")
		}
	}
}

func TestEnvEditorNoEcho(t *testing.T) {
	const values = `{"K":"private"}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":"invalid value private"}`)
	}))
	defer s.Close()
	t.Setenv("BATON_API", s.URL)
	for _, args := range [][]string{
		{"env", "set", "demo", "K", "private"},
		{"env", "unset", "demo", "K"},
		{"env", "reveal", "demo", "--show-values"},
		{"env", "replace", "demo", values, "--revision", "1"},
	} {
		got := invoke("", args...)
		if got.code != 1 || got.out != "" || !strings.Contains(got.diag, "HTTP 409") || strings.Contains(got.diag, "private") {
			t.Error("错误信息应保留状态码并隐藏服务端回显")
		}
	}
}

func TestEnvReplaceReceipt(t *testing.T) {
	args := []string{"env", "replace", "demo", `{"K":"private"}`, "--revision", "4"}
	got, _ := exchange(t, "", args, `{"ok":true,"revision":4,"value":{"K":"private"}}`)
	if got.code != 0 || got.diag != "" || strings.Contains(got.out, "private") {
		t.Fatal("替换成功时应仅输出回执")
	}
	equalJSON(t, got.out, `{"ok":true,"revision":4}`)
	for _, reply := range []string{`{"error":"private"}`, `{"ok":false,"revision":4}`, `{"ok":true,"revision":3}`, `{"ok":true,"revision":"private"}`, "private"} {
		got, _ := exchange(t, "", args, reply)
		if got.code != 1 || got.out != "" || got.diag == "" || strings.Contains(got.diag, "private") {
			t.Fatal("异常回执不得回显或重试")
		}
	}
}

func TestEnvEditorHelp(t *testing.T) {
	for _, flag := range []string{"--help", "-h"} {
		got, _ := exchange(t, "", []string{"env", "set", "demo", "KEY", flag})
		if got.code != 0 || got.diag != "" || !strings.Contains(got.out, "env set PROJECT KEY VALUE") {
			t.Errorf("未使用 -- 时 %s 应显示帮助", flag)
		}
	}
	got, _ := exchange(t, "", []string{"env", "--help"})
	for _, want := range []string{"env reveal PROJECT --show-values", "env replace PROJECT JSON|- --revision N", "明文", "{} 清空", "标准输入"} {
		if got.code != 0 || got.diag != "" || !strings.Contains(got.out, want) {
			t.Errorf("帮助缺少 %q", want)
		}
	}
}
