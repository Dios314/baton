package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func makeFIFO(path string) error { return syscall.Mkfifo(path, 0600) }

func TestRuntimeListsAndInspect(t *testing.T) {
	const p = "/cli/api/projects/demo/runtime"
	for _, tc := range []struct{ cmd, uri string }{
		{"env list demo", p + "/env"},
		{"skill list demo", p + "/skill"},
		{"mcp list demo", p + "/mcp"},
		{"profile list demo", p + "/profile"},
		{"profile inspect demo", p + "/inspect"},
		{"profile inspect demo work", p + "/inspect?profile=work"},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			got, calls := exchange(t, "", strings.Fields(tc.cmd), "{}")
			if got != (output{0, "{}", ""}) || calls[0].method != "GET" || calls[0].uri != tc.uri {
				t.Fatalf("结果 %+v %+v", got, calls)
			}
		})
	}
}

func TestRuntimeWrites(t *testing.T) {
	const p = "/cli/api/projects/demo"
	for _, tc := range []struct{ cmd, body string }{
		{"env set demo KEY value", `{"op":"env.set","name":"KEY","value":"value"}`},
		{"env set demo KEY value --revision 4", `{"op":"env.set","name":"KEY","value":"value","revision":4}`},
		{"env unset demo KEY", `{"op":"env.unset","name":"KEY"}`},
		{"env unset demo KEY --revision 2", `{"op":"env.unset","name":"KEY","revision":2}`},
		{"skill remove demo report", `{"op":"skill.remove","name":"report"}`},
		{"mcp remove demo search --revision 3", `{"op":"mcp.remove","name":"search","revision":3}`},
		{"mcp add demo search {\"command\":\"npx\",\"n\":9007199254740993}", `{"op":"mcp.add","name":"search","value":{"command":"npx","n":9007199254740993}}`},
		{"mcp add demo search -", `{"op":"mcp.add","name":"search","value":{"a":1}}`},
		{"skill bind demo work report", `{"op":"skill.bind","name":"report","profile":"work"}`},
		{"skill unbind demo work report --revision 5", `{"op":"skill.unbind","name":"report","profile":"work","revision":5}`},
		{"mcp bind demo work search", `{"op":"mcp.bind","name":"search","profile":"work"}`},
		{"mcp unbind demo work search --revision 6", `{"op":"mcp.unbind","name":"search","profile":"work","revision":6}`},
		{"profile put demo work {\"model\":\"m\"}", `{"op":"profile.put","name":"work","value":{"model":"m"}}`},
		{"profile put demo work - --revision 7", `{"op":"profile.put","name":"work","value":{"a":1},"revision":7}`},
		{"profile use demo work", `{"op":"profile.use","name":"work"}`},
		{"profile clear demo", `{"op":"profile.clear"}`},
		{"profile clear demo --revision 8", `{"op":"profile.clear","revision":8}`},
		{"profile remove demo work", `{"op":"profile.remove","name":"work"}`},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			input := `{"a":1}`
			if !strings.HasSuffix(tc.cmd, " -") && !strings.Contains(tc.cmd, " - ") {
				input = ""
			}
			got, calls := exchange(t, input, strings.Fields(tc.cmd), "{}")
			if got.code != 0 || calls[0].method != "POST" || calls[0].uri != p+"/runtime" || calls[0].mime != "application/json" {
				t.Fatalf("结果 %+v %+v", got, calls)
			}
			equalJSON(t, calls[0].body, tc.body)
		})
	}
}

func TestRuntimeRejectsDuplicateOptionsAndInvalidEnvKeys(t *testing.T) {
	dir := writeSkill(t, map[string]string{"SKILL.md": "test"})
	for _, args := range [][]string{
		{"env", "set", "p", "--revision", "2", "K", "v", "-revision=3"},
		{"env", "replace", "p", "{}", "-revision=4", "--revision", "4"},
		{"profile", "clear", "p", "--revision=2", "--revision=3"},
		{"skill", "install", "p", "--name", "first", dir, "-name=second"},
		{"skill", "install", "p", dir, "-version=1", "--version", "2"},
		{"env", "set", "p", "9KEY", "v"},
		{"env", "unset", "p", "BAD.KEY"},
		{"env", "set", "p", "BAD-KEY", "v"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			got, _ := exchange(t, "", args)
			if got.code != 2 || got.out != "" || got.diag == "" {
				t.Fatalf("无效参数应在请求前被拒绝，结果 %+v", got)
			}
		})
	}
}

func TestEnvSetLiteralValues(t *testing.T) {
	for _, value := range []string{"", "--revision=9", "-h", "--help"} {
		t.Run(value, func(t *testing.T) {
			args := []string{"env", "set", "demo", "_KEY", "-revision=4"}
			if value != "" {
				args = append(args, "--")
			}
			got, calls := exchange(t, "", append(args, value), "{}")
			if got != (output{0, "{}", ""}) {
				t.Fatalf("环境变量写入失败，退出码 %d", got.code)
			}
			equalJSON(t, calls[0].body, `{"op":"env.set","name":"_KEY","revision":4,"value":"`+value+`"}`)
		})
	}
}

func writeSkill(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "my-skill")
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestSkillInstall(t *testing.T) {
	dir := writeSkill(t, map[string]string{
		"SKILL.md":            "---\nname: demo\n---\n你好\n",
		"references/a.md":     "参考资料",
		"scripts/deep/run.sh": "echo ok\n",
	})
	got, calls := exchange(t, "", []string{"skill", "install", "demo", dir}, "{}")
	want := `{"op":"skill.install","name":"my-skill","value":{"version":"","files":{"SKILL.md":"---\nname: demo\n---\n你好\n","references/a.md":"参考资料","scripts/deep/run.sh":"echo ok\n"}}}`
	if got.code != 0 || calls[0].method != "POST" || calls[0].uri != "/cli/api/projects/demo/runtime" {
		t.Fatalf("安装 %+v %+v", got, calls)
	}
	equalJSON(t, calls[0].body, want)

	got, calls = exchange(t, "", []string{"skill", "install", "demo", dir, "--name", "custom", "--version", "1.2.0", "--revision", "3"}, "{}")
	want = `{"op":"skill.install","name":"custom","revision":3,"value":{"version":"1.2.0","files":{"SKILL.md":"---\nname: demo\n---\n你好\n","references/a.md":"参考资料","scripts/deep/run.sh":"echo ok\n"}}}`
	if got.code != 0 {
		t.Fatalf("安装 %+v", got)
	}
	equalJSON(t, calls[0].body, want)
}

func TestSkillInstallRejects(t *testing.T) {
	base := t.TempDir()
	mk := func(name string) string {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	// Missing SKILL.md.
	got, _ := exchange(t, "", []string{"skill", "install", "demo", mk("empty")})
	if got.code == 0 {
		t.Fatal("缺少 SKILL.md 应失败")
	}
	// Invalid UTF-8.
	bad := mk("badutf8")
	if err := os.WriteFile(filepath.Join(bad, "SKILL.md"), []byte{0xff, 0xfe}, 0600); err != nil {
		t.Fatal(err)
	}
	got, _ = exchange(t, "", []string{"skill", "install", "demo", bad})
	if got.code == 0 || !strings.Contains(got.diag, "UTF-8") {
		t.Fatalf("无效 UTF-8 %+v", got)
	}
	// Oversized total content.
	big := mk("big")
	if err := os.WriteFile(filepath.Join(big, "SKILL.md"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(big, "more.txt"), []byte(strings.Repeat("a", skillLimit)), 0600); err != nil {
		t.Fatal(err)
	}
	got, _ = exchange(t, "", []string{"skill", "install", "demo", big})
	if got.code == 0 || !strings.Contains(got.diag, "1 MiB") {
		t.Fatalf("超量 %+v", got)
	}
	// Exactly 1 MiB is allowed.
	okDir := mk("limit")
	if err := os.WriteFile(filepath.Join(okDir, "SKILL.md"), []byte(strings.Repeat("a", skillLimit)), 0600); err != nil {
		t.Fatal(err)
	}
	got, _ = exchange(t, "", []string{"skill", "install", "demo", okDir}, "{}")
	if got.code != 0 {
		t.Fatalf("恰好 1 MiB %+v", got)
	}
	// Symlink inside directory.
	linkDir := mk("link")
	if err := os.WriteFile(filepath.Join(linkDir, "SKILL.md"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(linkDir, "leak.txt")); err != nil {
		t.Fatal(err)
	}
	got, _ = exchange(t, "", []string{"skill", "install", "demo", linkDir})
	if got.code == 0 || !strings.Contains(got.diag, "符号链接") {
		t.Fatalf("符号链接 %+v", got)
	}
	// Symlink as the skill directory itself.
	dst := mk("real")
	if err := os.WriteFile(filepath.Join(dst, "SKILL.md"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	rootLink := filepath.Join(base, "rootlink")
	if err := os.Symlink(dst, rootLink); err != nil {
		t.Fatal(err)
	}
	got, _ = exchange(t, "", []string{"skill", "install", "demo", rootLink})
	if got.code == 0 {
		t.Fatal("目录符号链接应失败")
	}
	// Special file (FIFO) inside directory.
	fifoDir := mk("fifo")
	if err := os.WriteFile(filepath.Join(fifoDir, "SKILL.md"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := makeFIFO(filepath.Join(fifoDir, "pipe")); err == nil {
		got, _ = exchange(t, "", []string{"skill", "install", "demo", fifoDir})
		if got.code == 0 {
			t.Fatal("特殊文件应失败")
		}
	}
}

func TestRuntimeUsageDoesNotSend(t *testing.T) {
	for _, args := range [][]string{
		{"env", "list", "p", "extra"},
		{"env", "list", "p", "--revision", "1"},
		{"env", "set", "p", "KEY"},
		{"env", "set", "p", "../bad", "v"},
		{"env", "set", "p", "KEY", "v", "--revision", "0"},
		{"env", "set", "p", "KEY", "v", "--revision", "-1"},
		{"env", "set", "p", "KEY", "v", "--revision", "private"},
		{"env", "set", "p", "KEY", "v", "--unknown", "x"},
		{"env", "unset", "p"},
		{"mcp", "add", "p", "search", "[]"},
		{"mcp", "add", "p", "search", "null"},
		{"mcp", "add", "p", "search", `{"a":`},
		{"mcp", "add", "p", "../bad", "{}"},
		{"profile", "put", "p", "work", `"text"`},
		{"skill", "bind", "p", "work"},
		{"skill", "bind", "p", "../work", "s"},
		{"skill", "install", "p", "."}, // invalid default basename? "." is invalid
		{"skill", "install", "p", "/missing/dir"},
		{"skill", "install", "p", "dir", "--name", "../bad"},
		{"skill", "install", "p", "dir", "--version", ""},
		{"profile", "inspect", "p", "../bad"},
		{"profile", "inspect", "p", "work", "--revision", "1"},
		{"profile", "clear", "p", "extra"},
		{"profile", "remove", "p"},
	} {
		got, _ := exchange(t, "", args)
		if got.code == 0 || got.out != "" || got.diag == "" || strings.Contains(got.diag, "private") {
			t.Fatalf("无效参数 %q 结果 %+v", args, got)
		}
	}
	if !strings.Contains(help, "env list") || !strings.Contains(help, "profile inspect") || !strings.Contains(help, "skill install") || !strings.Contains(help, "skill show") {
		t.Fatal("帮助缺少新命令或 skill show")
	}
}
