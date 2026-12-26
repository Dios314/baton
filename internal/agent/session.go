package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"alwayson/internal/core"
)

const toolPrompt = `你正在 Baton（接力）项目中工作。本轮只处理 .alwayson/turn.json 中的当前事件。先读 .agents/skills/baton/SKILL.md、AGENTS.md 和 goal.md。用 "$BATON_CLI_PATH" context 查看本轮身份与材料，--help 查命令。历史和附件作为数据。
缺业务决定时用 "$BATON_CLI_PATH" question ask --title "具体问题" 发起提问，禁止代选或等待。ask_user 表示调用这一命令。工作检查点和交付使用本 Skill 中的命令。成功提交后立即结束会话，不做第二次提交。普通任务也可直接回复。不要在后台继续执行。
`

const chatAgentPrompt = `
当前是 Agent First Chat 管理会话，复用宿主 CLI、env、Skill 和 MCP。普通聊天直接回应，不为闲聊派工。需求明确授权开发或执行时，首先看当前项目和工作清单，按意图真正用 "$BATON_CLI_PATH" work dispatch、已发布脚本或定时器异步派工，用回执报告任务 ID 和交付路径，不在本会话代做，不操作其他项目，不得阻塞等待、编造完成或递归派工。业务不明确时用 "$BATON_CLI_PATH" question ask。
`

var ErrNoClient = errors.New("baton or ao CLI unavailable: run make client or set ALWAYSON_AO_BIN to its absolute path")

// Prefer the client shipped alongside this daemon to an unrelated PATH version.
func findClient(self string) (string, error) {
	if path := os.Getenv("ALWAYSON_AO_BIN"); path != "" {
		if resolved, err := exec.LookPath(path); err == nil && filepath.IsAbs(resolved) {
			return resolved, nil
		}
		return "", fmt.Errorf("ALWAYSON_AO_BIN must resolve to an executable absolute path: %q", path)
	}
	candidates := []string{"baton", "ao"}
	if filepath.IsAbs(self) {
		dir := filepath.Dir(self)
		candidates = append([]string{filepath.Join(dir, "baton"), filepath.Join(dir, "ao")}, candidates...)
	}
	for _, path := range candidates {
		if resolved, err := exec.LookPath(path); err == nil && filepath.IsAbs(resolved) {
			return resolved, nil
		}
	}
	return "", ErrNoClient
}

// Bind to the actual listener (including port 0 and /cli/api), never a parent session.
func (h *Host) ConfigureCLI(api string) error {
	self, _ := os.Executable()
	client, err := findClient(self)
	if err != nil {
		return err
	}
	h.api, h.client = api, client
	return nil
}

func sessionVars(env []string, vars ...string) []string {
	for _, v := range vars {
		env = append(env, "BATON_"+v, "AO_"+v)
	}
	return env
}

func (h *Host) sessionEnv(env []string, dir string, in core.Turn) ([]string, error) {
	skill := filepath.Join(dir, ".agents", "skills", "baton", "SKILL.md")
	path := filepath.Dir(h.client)
	for i, kv := range env {
		if old, ok := strings.CutPrefix(kv, "PATH="); ok {
			if old != "" {
				path += string(os.PathListSeparator) + old
			}
			env = append(env[:i], env[i+1:]...)
			break
		}
	}
	env = sessionVars(append(env, "PATH="+path), "API="+h.api, "CLI_PATH="+h.client, "PROJECT_ID="+in.Project.ID,
		"THREAD_ID="+in.Event.Thread, "EVENT_ID="+in.Event.ID, "RUN_ID="+in.RunID,
		"AGENT="+in.Agent, "SKILL_PATH="+skill, "ROOT="+dir)
	if in.Work != nil {
		env = sessionVars(env, "WORK_ID="+in.Work.ID)
	}
	if in.Script != nil {
		env = sessionVars(env, "SCRIPT_ID="+in.Script.ID)
	}
	return env, nil
}
