package tui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alwayson/internal/agent"
	"alwayson/internal/httpapi"
)

// TestTerminal exercises a real PTY and the compiled executable against a
// temporary HTTP service. The user's running service is never contacted.
func TestTerminal(t *testing.T) {
	if os.Getenv("ALWAYSON_TUI_TEST") != "1" {
		t.Skip("run make tui-e2e with tmux installed")
	}
	service, err := httpapi.New(t.TempDir(), agent.Demo{}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	server := httptest.NewServer(service.Handler(""))
	defer server.Close()
	socket := t.TempDir() + "/tmux"
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "tmux", append([]string{"-S", socket, "-f", "/dev/null"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %s %v", args, out, err)
		}
		return string(out)
	}
	terminalBinary := "../../bin/baton-tui"
	launch := func(api string, args ...string) {
		cmd := []string{"new-session", "-d", "-x", "90", "-y", "26", "-s", "test", "env", "-u", "NO_COLOR", "TERM=xterm-256color", "BATON_API=" + api, terminalBinary}
		run(append(cmd, args...)...)
	}
	launch(server.URL+"/wrong/api", "-server", server.URL)
	defer exec.Command("tmux", "-S", socket, "kill-session", "-t", "test").Run()
	wait := func(needle string) {
		t.Helper()
		for deadline := time.Now().Add(6 * time.Second); ; time.Sleep(60 * time.Millisecond) {
			got := run("capture-pane", "-p")
			if strings.Contains(got, needle) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("missing %q in terminal\n%s", needle, got)
			}
		}
	}
	press := func(keys ...string) {
		run(append([]string{"send-keys"}, keys...)...)
		time.Sleep(120 * time.Millisecond)
	}
	choose := func(nav bool, label string) {
		t.Helper()
		if nav {
			press("Home")
		} else {
			press("Tab")
		}
		for range 19 {
			screen := run("capture-pane", "-p")
			rows := strings.Split(strings.TrimSuffix(screen, "\n"), "\n")
			row := rows[len(rows)-1]
			if nav {
				row = rows[1]
			}
			if strings.Contains(row, "›"+label) {
				press("Enter")
				return
			}
			press("Right")
		}
		t.Fatalf("missing selectable action %q\n%s", label, run("capture-pane", "-p"))
	}
	wait("从一个项目开始")
	choose(false, "新建项目")
	wait("项目名称")
	press("采购", "Enter")
	press("核对运费", "Enter")
	wait("报价演示")
	choose(false, "报价演示")
	// The empty-state hint also contains the shortcut. Wait for the
	// question itself before trying to open the form.
	wait("对照表采用哪种报价口径")
	choose(false, "回答")
	wait("只计货款 8800 元")
	press("Escape")
	wait("回答")
	choose(true, "问题")
	wait("回答")
	press("Enter")
	wait("只计货款 8800 元")
	press("Enter")
	wait("请先选择一项")
	press("Down", "Down", "Enter")
	wait("已按「只计货款」写入 8800 元")
	choose(true, "Outbox")
	wait("投递状态")
	wait("已投递")
	press("Enter")
	wait("Outbox · 通知详情")
	wait("local/")
	run("resize-window", "-x", "46", "-y", "17")
	wait("本地项目动态")
	press("Escape")
	wait("投递状态")
	run("resize-window", "-x", "90", "-y", "26")
	choose(true, "文件")
	wait("artifacts/comparison.csv")
	press("Enter")
	wait("T42,只计货款,8800,8800,350")
	run("resize-window", "-x", "46", "-y", "17")
	wait("CSV 原文")
	press("Escape")
	wait("文件")
	choose(true, "线程")
	wait("对话线程")
	choose(false, "新建线程")
	wait("线程名")
	press("second", "Enter")
	wait("# second")
	press("Enter")
	press("独立线程", "Enter")
	wait("离线演示已收到")
	if strings.Contains(run("capture-pane", "-p"), "只计货款") {
		t.Error("cross-thread message leak")
	}
	run("resize-window", "-x", "98", "-y", "28")
	choose(true, "唤醒")
	wait("还没有跟进")
	choose(false, "新建定时")
	wait("多久后提醒")
	press("Enter")
	press("明天核对", "Enter")
	wait("明天核对")
	choose(false, "取消")
	wait("取消跟进")
	choose(false, "确认")
	wait("已取消")
	choose(true, "分段")
	wait("暂无长程任务")
	choose(false, "新建分段")
	wait("任务目标")
	press("整理报告", "Enter")
	press("Enter")
	press("Enter")
	press("Enter")
	wait("已完成")
	press("Enter")
	wait("DEMO_COMPLETE")
	press("Escape")
	wait("新建分段")
	closeClient := func() {
		press("End", "Enter")
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if exec.Command("tmux", "-S", socket, "has-session", "-t", "test").Run() != nil {
				return
			}
		}
		t.Fatal("terminal did not exit")
	}
	closeClient()
	// The terminal offers the installed provider names, never an arbitrary command.
	binary := filepath.Join(t.TempDir(), "fake")
	catalog := filepath.Join(t.TempDir(), "models")
	t.Setenv("TEST_CATALOG_PATH", catalog)
	t.Setenv("ALWAYSON_CODEX_MODEL", "")
	updateCatalog := func(s string) {
		if err := os.WriteFile(catalog, []byte(s+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	updateCatalog("first-discovery")
	if err := os.WriteFile(binary, []byte(`#!/bin/sh
case "$1" in
 app-server)
  while IFS= read -r msg; do
   case "$msg" in
    *'"method":"initialize"'*) echo '{"id":1,"result":{}}' ;;
    *'"method":"initialized"'*) : ;;
    *'"method":"model/list"'*)
      read -r id < "$TEST_CATALOG_PATH"
      printf '{"id":2,"result":{"data":[{"id":"%s","supportedReasoningEfforts":[{"reasoningEffort":"future"}]}]}}\n' "$id" ;;
    *'"method":"account/rateLimits/read"'*)
     echo '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":25,"windowDurationMins":300},"secondary":{"usedPercent":69,"windowDurationMins":10080}}}}' ;;
    *) exit 1;;
   esac
  done ;;
 usage) echo '{"status":"SUCCESS","command":{"data":{"groups":[{"description":"Models within this group: Fixture","buckets":[{"window":"weekly","remaining_fraction":0.34}]}]}}}' ;;
 *) echo '{"type":"result","subtype":"success","result":"native reply"}' ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"CODEX", "CLAUDE", "QODERCLI", "CODEBUDDY", "AGY"} {
		t.Setenv("ALWAYSON_"+n+"_BIN", binary)
	}
	host, err := agent.NewHost("codex", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	cli, err := httpapi.New(t.TempDir(), host, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	local := httptest.NewServer(http.StripPrefix("/cli", cli.Handler("")))
	defer local.Close()
	socket = t.TempDir() + "/tmux"
	terminalBinary = "../../bin/baton"
	launch(local.URL + "/cli/api/")
	defer exec.Command("tmux", "-S", socket, "kill-session", "-t", "test").Run()
	wait("从一个项目开始")
	choose(false, "新建项目")
	wait("项目名称")
	press("真实入口", "Enter")
	press("测试项目", "Enter")
	wait("项目已创建")
	wait("仪表盘")
	wait("环境变量")
	choose(false, "环境变量")
	wait("已锁定")
	press("Enter")
	wait("已解锁")
	choose(false, "新增")
	wait("新增变量")
	press("STAGE", "Enter")
	press("preview-session")
	press("Enter")
	wait("未保存")
	wait("STAGE")
	if strings.Contains(run("capture-pane", "-p"), "preview-session") {
		t.Fatal("new value was visible before explicit reveal")
	}
	choose(false, "保存")
	wait("已保存")
	press("Escape")
	wait("仪表盘")
	choose(false, "环境变量")
	wait("已锁定")
	wait("STAGE")
	press("Enter")
	wait("已解锁")
	choose(false, "显示")
	wait("preview-session")
	choose(false, "隐藏")
	choose(false, "删除")
	wait("确认")
	choose(false, "确认")
	wait("未保存")
	choose(false, "保存")
	wait("已保存")
	press("Escape")
	wait("仪表盘")
	choose(false, "额度")
	wait("75.0%")
	wait("31.0%")
	wait("Fixture")
	press("Escape")
	choose(false, "项目配置")
	wait("选择配置方式")
	press("Down", "Enter")
	wait("自定义底座")
	press("Enter")
	wait("first-discovery")
	updateCatalog("second-discovery")
	choose(false, "重新读取")
	wait("second-discovery")
	press("Down", "Enter")
	wait("模型支持")
	wait("future")
	choose(false, "上一步")
	wait("模型 ID")
	choose(false, "上一步")
	wait("自定义底座")
	press("Escape")
	choose(true, "对话")
	wait("写消息")
	// The fake returns a Claude result, so Codex must reject it. Switch
	// provider before retrying the same event, without submitting a new one.
	press("Enter")
	press("hello", "Enter")
	choose(true, "运行")
	wait("失败")
	choose(false, "项目配置")
	wait("选择配置方式")
	press("Down", "Enter")
	wait("自定义底座")
	wait("qodercli")
	wait("codebuddy")
	wait("agy")
	press("Down", "Enter")
	wait("自定义配置")
	press("Enter", "Enter")
	wait("更新并启用")
	choose(false, "确认")
	wait("项目配置已更新")
	choose(false, "重试")
	wait("已核实外部操作")
	choose(false, "确认")
	wait("已请求重试")
	choose(true, "对话")
	wait("native reply")
	choose(true, "首页")
	wait("仪表盘")
	choose(false, "新对话")
	wait("用 Chat 管理当前项目")
	press("session-proof")
	choose(false, "会话配置")
	wait("当前会话")
	press("Down", "Down", "Enter")
	wait("自定义底座")
	press("Enter")
	wait("模型 ID")
	press("End", strings.Repeat("\x7f", 40), "terminal-probe", "Enter", "Down", "Enter")
	wait("terminal-probe")
	wait("session-proof")
	press("Enter")
	wait("native reply")
	choose(true, "会话")
	wait("历史会话")
	wait("session-proof")
	wait("claude")
	closeClient()
	socket = t.TempDir() + "/tmux"
	launch(local.URL+"/cli/api", "resume")
	defer exec.Command("tmux", "-S", socket, "kill-session", "-t", "test").Run()
	wait("session-proof")
	press("Enter")
	wait("native reply")
	wait("session-proof")
	wait("terminal-probe")
	choose(false, "新对话")
	wait("用 Chat 管理当前项目")
	if strings.Contains(run("capture-pane", "-p"), "session-proof") {
		t.Fatal("new chat retained history")
	}
	press("/resume", "Enter")
	wait("历史会话")
	wait("session-proof")
	choose(true, "首页")
	wait("仪表盘")
	choose(false, "暂停")
	wait("暂停项目")
	choose(false, "确认")
	wait("项目已暂停")
	choose(true, "分段")
	wait("新建分段")
	choose(false, "新建分段")
	wait("任务目标")
	press("manual-work", "Enter", "Enter", "done", "Enter", "Enter")
	wait("新任务")
	press("Down", "Enter")
	wait("manual-work")
	choose(false, "执行配置")
	wait("当前任务")
	press("Up", "Enter")
	wait("下一轮生效")
	press("Enter")
	wait("跟随项目")
	press("Escape")
	closeClient()

	// Use a recorded chat payload and the compiled TUI to exercise the
	// private diagram renderer, source toggle, and terminal width changes.
	markdown := "## 项目进展\n\n```mermaid\nflowchart LR\n派工 --> 执行 --> 检查点 --> 验收\n```\n\n**验收中**"
	chatServer := chatTestServer(t, &chatCapture{}, true, map[string]string{"main": "主线程", "chat": markdown}, nil, false)
	defer chatServer.Close()
	socket = t.TempDir() + "/tmux"
	terminalBinary = "../../bin/baton-tui"
	launch(chatServer.URL + "/api")
	defer exec.Command("tmux", "-S", socket, "kill-session", "-t", "test").Run()
	wait("仪表盘")
	choose(true, "对话")
	wait("主线程")
	choose(true, "Chat")
	wait("►")
	wait("验收中")
	choose(false, "原文")
	wait("flowchart LR")
	wait("**验收中**")
	choose(false, "预览")
	wait("►")
	run("resize-window", "-x", "36", "-y", "26")
	wait("图形过宽")
	run("resize-window", "-x", "112", "-y", "26")
	wait("►")
	closeClient()
}
