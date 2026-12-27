# Baton 仓库协作

本仓库的自举开发由 Baton（接力）平台派发给 Codex（`codex`），默认使用 `gpt-6.3-astra`，推理强度为 `max`。将候选源码和验证记录交付到项目受管文件，由平台 Bash 按[自举流程](docs/SELFHOST.md)独立验收。此约定仅适用于自举项目，普通项目沿用原配置。

派发前用 `baton agents` 和 `baton models codex` 核对执行器、模型和强度。创建自举项目时指定 `--agent codex`。项目空闲时用 `baton profile tune` 启用配置，通过 `--revision` 传入当前项目版本，再用 `baton profile inspect` 预检。

未绑定项目目录时，会话临时目录随本轮结束而清理，只有提交的受管材料会传给下一轮。宿主仓库和 Git 历史需另行授权导入。不要读取或泄露凭据，也不要把密钥写入快照、日志或回复。

主界面使用 Bubble Tea TUI，保留 CLI 和 HTTP API。可选的浏览器客户端限于 Chat 单页，位于 `chat-ui/` 和 `cmd/baton-chat/`，复用 React、Ant Design 和 Ant Design X，使用 `make chat-test` 验收。`web/` 仅作历史留档，不修改、不构建、不运行、不测试。用 `make all` 构建，`make e2e` 验证命令行、恢复与终端交互。

Baton 优先让 Agent 管理开发。新增操作应支持命令行和 HTTP API，内置 Skill 写清当前项目、重试语义、完成凭证与交接方式。TUI 复用这些操作。

## 任务交接

新开发工作由 Chat 或 CLI 用 `baton task add` 派发。任务状态、依赖和运行回执保存在项目 SQLite。收到 `task.pick` 后先 `baton task claim`，核对已有修改、测试和副作用，再按验收要求开发。用 `baton task complete "$BATON_TASK_ID"` 完成，遇到决策用 `baton question ask`。不要创建额外任务清单或要求提交检查点。

## 终端排版

所有键值详情、侧栏和任务卡都复用 fieldRow 或 fieldBlock，采用固定宽度标签列（fixed-width label column）。按 ansi.StringWidth 计算终端显示格数，标签左对齐占 8 格，留 2 格后显示值。新标签控制在 8 格内。多行值按值列续行。表格交给 Bubbles 或 Lip Gloss 管理列宽。修改布局时要覆盖中英文混排、长文本和窄屏回归测试。

优先复用 Bubble Tea、Bubbles、Lip Gloss 和 Huh 的开源组件。
