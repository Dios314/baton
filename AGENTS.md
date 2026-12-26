# Baton 仓库协作

本仓库的修改通过 Baton（接力）平台派发给 CodeBuddy，默认使用 `deepseek-v4.1-flash` 和 `max` 推理强度。把候选源码与验证记录交付到项目受管文件，用平台 Bash 按 [自举流程](docs/SELFHOST.md) 验收。Codex（如 `gpt-6.3-astra` 和 `max`）仍受支持，可由项目或宿主显式选择。

会话临时目录随本轮结束而清理，只有提交的受管材料会传给下一轮。宿主仓库和 Git 历史需另行授权导入。不要读取或泄露凭据，也不要把密钥写入快照、日志或回复。

交互界面只用 Bubble Tea TUI，保留 CLI 和 HTTP API。`web/` 仅作历史留档，不修改、不构建、不运行、不测试。用 `make all` 构建，`make e2e` 验证命令行、恢复与终端交互。
