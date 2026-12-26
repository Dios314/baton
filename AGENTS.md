# Baton 仓库协作

本仓库的修改通过 Baton（接力）平台派发给 CodeBuddy，默认使用 `deepseek-v4.1-flash` 和 `max` 推理强度。把候选源码与验证记录交付到项目受管文件，用平台 Bash 按 [自举流程](docs/SELFHOST.md) 验收。Codex（如 `gpt-6.3-astra` 和 `max`）仍受支持，可由项目或宿主显式选择。

会话临时目录随本轮结束而清理，只有提交的受管材料会传给下一轮。宿主仓库和 Git 历史需另行授权导入。不要读取或泄露凭据，也不要把密钥写入快照、日志或回复。

交互界面只用 Bubble Tea TUI，保留 CLI 和 HTTP API。`web/` 仅作历史留档，不修改、不构建、不运行、不测试。用 `make all` 构建，`make e2e` 验证命令行、恢复与终端交互。

Baton 优先让 Agent 管理开发。新增操作应支持命令行和 HTTP API，内置 Skill 写清当前项目、重试语义、完成凭证与交接方式。TUI 复用这些操作。

## 终端排版

所有键值详情、侧栏和任务卡都复用 fieldRow 或 fieldBlock，采用固定宽度标签列（fixed-width label column）。按 ansi.StringWidth 计算终端显示格数，标签左对齐占 8 格，留 2 格后显示值。新标签控制在 8 格内。多行值按值列续行。表格交给 Bubbles 或 Lip Gloss 管理列宽。修改布局时要覆盖中英文混排、长文本和窄屏回归测试。

优先复用 Bubble Tea、Bubbles、Lip Gloss 和 Huh 的开源组件。
