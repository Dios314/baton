# Baton（接力）

Baton 是单机多项目运行时，原名 Always-on Agent。Go 服务持续接收事件，按需启动 Codex、Claude Code、Qoder CLI、CodeBuddy 或 agy，默认开发执行器为 CodeBuddy（`deepseek-v4.1-flash`，`max`）。常规任务可以直接由 Bash 执行。后端从项目恢复目标、记忆、工作材料、问题答复和操作回执。Bubble Tea TUI、命令行和可选的[浏览器 Chat](#浏览器-chat) 共用同一套项目和会话。

**版本 0.1.0** · Linux / WSL2 · Go 1.25 + SQLite · Bubble Tea 终端客户端。独立运行，沿用各 CLI 自己的登录状态。

用平台自己的 Bash 执行器从受管源码构建、启动并检验一个独立实例，见[自举验收](docs/SELFHOST.md)。

在真实 CLI 项目中可用 `baton profile inspect PROJECT` 核对会话依赖。配置环境、绑定 Skill 和 MCP、迁移快照见[会话配置](docs/RUNTIME.md)。

## 让 Agent 按任务接力

真实执行器启动时启用 `-long-work`，用 `baton health` 确认 `tasks` 为 true。打开 `baton`，按 `8` 打开 Outbox 查看当前项目最近 100 条通知，按 Enter 查看内容、投递状态与回执。按 `7` 查看任务，按 `n` 创建，也可按 `c` 让 Chat Agent 拆分目标和安排依赖。

```sh
baton task add report --id extract --title '提取报价' --acceptance '保留币种和税率'
baton task add report --id review --title '复核总价' --depends extract
baton task list report
```

任务及进度只保存在各项目的 SQLite。守护进程按依赖、优先级依次提供任务。每轮由新会话用 `task claim` 领取，验证后用 `task complete` 标记完成。退出终端不影响调度。未标完成的任务稍后自动重试，连续三次未完成转为阻塞。提问释放会话，答复后重新领取。

绑定的 Git 仓库保存源码、可选的 `plan.md` 和历史。项目快照保留任务、问答、运行记录和受管材料。迁移时另带仓库并重新绑定。详见[任务命令](docs/CLI.md#项目任务)和[API](docs/API.md#项目任务)。

用 `baton project overview report` 查看任务进度、待办、唤醒、有效环境键名、验收和运行用量。会话内可用 `baton context --project`。任务可选 `--verify verify`，绑定已发布且禁用自动修复的 Bash 脚本。详见[任务恢复、验收与平滑升级](docs/STABILITY.md)。

## 一个用户，一个后台

Linux / WSL2 开启 systemd 用户服务后，构建一次，将 `bin` 的绝对路径加入 PATH，保持二进制位置稳定。默认地址下第一次打开终端界面或执行 `baton init` 时会按需启用用户服务 `batond.service`。后续所有终端复用同一服务。

```sh
make all
export PATH="$PWD/bin:$PATH"
cd /path/to/my-project
baton init
baton
```

在项目根目录或子目录打开仪表盘会选中对应项目。按 `b` 管理目录绑定、`p` 切换项目、`c` 开始聊天、`q` 退出界面。绑定之后 Agent 和业务 Bash 会直接读写当前项目的实际文件。已有项目需显式绑定，命令和服务生命周期详见[本机工作区](docs/CLI.md#本机工作区)。

## 浏览器 Chat

在仓库根目录运行 `make chat`，打开 `http://127.0.0.1:8790`。需要 Node.js 24、npm 和已开启 Chat 的本机 `batond`。首次构建按锁文件安装依赖，后续可以直接运行 `./bin/baton-chat`。退出页面或用 Ctrl+C 停止网页服务，守护进程会继续执行任务。

- 默认连接 `http://127.0.0.1:8787/cli/api`。其他本机端口或单入口实例可用 `BATON_API`，也可运行 `./bin/baton-chat -api http://127.0.0.1:8787/api -addr 127.0.0.1:8791`。请使用启用了真实 Agent 的入口。页面只监听回环地址。
- 左侧搜索或新建项目，选择会话继续聊天，也可以新建会话。输入框下方切换 Agent。Enter 发送，Shift + Enter 换行。刷新或复制会话链接可恢复同一项目的对话。历史范围沿用线程接口，最近 30 条事件和 30 条通知，另含提问。
- 用回形针选择文件，也可以拖放或粘贴。每条最多 8 个非空附件，含最多 4 张图片，每个最多 8 MiB。附件属于项目，同项目的其他 Agent 也可读取。上传新文档时需项目空闲，发生冲突可稍后重试。重试沿用相同附件，已上传的文件在消息发送失败后仍保留。
- 点击回复内的文件卡片或右上角的“产物”查看、复制或下载 `artifacts/` 下的受管文件。当前会话按可见事件的运行 ID 归属，项目全部列出最新版本，包括来自其他任务的产物。受管产物上限为每个 2 MiB UTF-8 文本。
- `make chat-build` 仅构建这个客户端。测试需先在 `chat-ui` 下执行 `npx playwright install chromium`，然后回到仓库根目录运行 `make chat-test`。浏览器验收使用临时守护进程、独立项目和离线执行器。

## 本地运行

需要 Go 1.25、支持 CGO 的 C 编译器和 Make。先构建服务端、命令行和终端界面。以下是手动启动离线演示的独立示例，先确认端口空闲。

```sh
make all
./bin/batond -data data/demo -long-work
# 在另一终端
export BATON_API=http://127.0.0.1:8787/api
./bin/baton health
./bin/baton --help
./bin/baton-tui
```

`baton`、`batond`、`baton-tui` 分别兼容旧命令 `ao`、`alwayson`、`alwayson-tui`。原 Go 包路径、`.alwayson/`、数据目录、快照和 JSON 协议沿用原名。命令行的 `--api` 和 TUI 的 `-server` 各自优先，其次依次读取 `BATON_API`、`AO_API`。环境变量填写完整 API 地址，TUI 自动去掉末尾的 `/api`。

### 使用本机执行器

停止上面的演示服务后，以服务用户安装并登录所需 CLI。启用会话命令和 Skill 需要匹配版本的客户端。可以用 `ALWAYSON_AO_BIN` 指定客户端绝对路径。显式配置无效会阻止启动。未指定时先在服务端同目录查找 `baton`、`ao`，再查找 `PATH`。均未找到时服务会告警并继续使用旧文件协议。使用脚本还需在服务的 `PATH` 中安装 Bash 及脚本依赖。

```sh
# 终端一，默认监听 127.0.0.1:8787，按需选择默认 CLI
export ALWAYSON_CODEBUDDY_MODEL=deepseek-v4.1-flash
./bin/batond -agent codebuddy -data data/agents -long-work
# 可将 -agent 改为 codex

# 终端二，连接单入口后端
export BATON_API=http://127.0.0.1:8787/api
./bin/baton agents
./bin/baton-tui
```

也可以在同一端口保留局域网离线演示。启动时选择以下双入口配置，两个数据目录必须互相独立。

```sh
make server
export ALWAYSON_CODEBUDDY_MODEL=deepseek-v4.1-flash
./bin/batond -addr 0.0.0.0:8787 -data data/preview -local-agent-data data/cli -long-work
# 在另一个终端使用本机真实 CLI，默认 CodeBuddy（deepseek-v4.1-flash，max），可用 -local-agent 选择执行器
export BATON_API=http://127.0.0.1:8787/cli/api
./bin/baton agents
```

默认情况下，`baton` 连接 `http://127.0.0.1:8787/cli/api`，`baton-tui`、`make tui` 和 `make cli-tui` 连接同一真实入口 `http://127.0.0.1:8787/cli`。该入口只接受回环来源与本机 Host。访问单入口服务或双入口中的离线演示时，设置 `BATON_API=http://127.0.0.1:8787/api`，或运行 `./bin/baton-tui -server http://127.0.0.1:8787`。连接失败只重试所选入口。

允许访问该端口的设备都能读写演示数据，限可信网络使用，勿转发本机 CLI 入口。

### 管理跟进与等待

Agent 可[自主登记持续订阅](docs/SUBSCRIPTIONS.md)，观察受管文件、Signal、Webhook 和 Bash 检查结果，并在原 Chat 合并处理通知。

[一次性唤醒](docs/WAKEUP.md)支持时间、任务聚合与脚本结果。管理会话可回原对话汇报，开发会话可交出执行权等待 Bash 验收。用 `baton wakeup history PROJECT KEY` 追溯独立的触发回执和实际运行。

### 从命令行执行 Bash

以下示例需连接已启用 Bash 的真实执行入口，可用 `./bin/baton health` 核对 `bash` 字段。执行过程无需模型。脚本在后端主机上运行，建议使用独立的示例项目。

```sh
make client
./bin/baton health
./bin/baton project create daily --title 日报 --goal 汇总输入 --agent codebuddy
printf '%s\n' 'set -euo pipefail' 'cat' | ./bin/baton script put daily echo --file -
./bin/baton script run daily echo --key once --data '{"count":3}' --stdout
./bin/baton run list daily
```

也可让 Agent 首次开发和验证脚本，再由后端直接调用 Bash。以下示例会使用真实 Agent 额度，定时器按项目时区触发。

```sh
./bin/baton script put daily count --goal '按文件名汇总 inputs/ 目录中每个文本文件的行数，输出 JSON。只读，不联网。' --retry-safe
./bin/baton script run daily count --key first --wait
./bin/baton timer add daily morning --script count --daily 09:00
```

脚本可通过标准输入读取 JSON，标准输出写入运行记录及项目动态。只有能安全重复的操作才应开启 `--retry-safe`。详见[命令行手册](docs/CLI.md)与[脚本执行协议](docs/API.md#bash-执行器)。

## Agent First Chat

运行 `baton` 打开仪表盘。按 `p` 选择项目，按 `c` 直接输入新消息，按 Enter 发送。首页按 Enter 继续当前项目最近的会话。按 `h` 浏览历史会话，`/` 搜索，Tab 切换全部项目或当前项目，空格查看底层执行信息。选中后按 Enter 恢复。命令行可用 `baton resume` 或 `baton resume PROJECT THREAD`。

Baton 让 Agent 通过 HTTP API、CLI 和内置 Skill 管理开发。聊天时按 Esc 退出输入，按 `g` 为当前会话选择 Agent，按 `i` 或 Enter 再次输入。普通讨论直接回复。明确要求执行时，管理 Agent 可以安排开发、调脚本或定时跟进。需要你决定时按 `a` 答复。

Chat 默认使用 [Glamour](https://github.com/charmbracelet/glamour) 排版 Markdown。标题、强调、列表、引用、表格和代码块都在终端内显示。将 Mermaid 放进标为 `mermaid` 的独立围栏代码块，[mermaid-ascii](https://github.com/AlexanderGrooff/mermaid-ascii) 会在本机绘制流程图、时序图和实体关系图。终端只支持这些图的部分语法。图太宽、太复杂或解析失败时显示源码。渲染不会改写消息，也不会执行代码或加载远程图片。任务和 Bash 回执保持原有格式。

在 Chat 按 `Ctrl+O` 选图，空格多选后按 `Ctrl+O` 确认，也可以拖入图片路径或按 `Ctrl+V` 粘贴截图。输入文字可选，按 Enter 发送。原图按内容保存在当前项目中，随项目导出和导入。TUI 通过 [go-termimg](https://github.com/blacktop/go-termimg) 显示彩色缩略图，按 `v` 放大。发送限制、剪贴板工具和 Agent 回图见[图片操作](docs/CLI.md#图片操作)。

例如，在 Chat 里选 Codex 讨论需求，让它把开发工作派给项目的 CodeBuddy。Chat 的选择不修改项目的开发配置。任务排队后由新会话执行，进度与交付记录保存在项目中。按 `6` 查看任务，按 `4` 查看文件。

```sh
baton chat send report --agent codex --key quotation-1 --text '请派开发任务，整理本周报价并交付 artifacts/summary.md'
baton chat history report
baton work list report
```

使用本机执行入口并安装配套 CLI。派发长程任务需启用 `-long-work`。详见[HTTP 接口](docs/API.md#agent-first-chat)和[命令行指南](docs/CLI.md#agent-first-chat)。

## 人工调整执行配置

仪表盘按 `e` 管理项目环境变量。解锁后按行增改、删除，或粘贴多行 `.env` 文本，显式保存后从下一轮 Agent 会话生效。详见[环境变量编辑](docs/RUNTIME.md#在终端管理项目环境变量)。

首页按 `g` 可启用已有 Profile，或调整项目默认底座、模型 ID 和推理强度。修改前会显示作用范围并要求确认。运行中的项目保留本轮配置，项目空闲后可修改默认值。更新当前 Profile 会保留原有环境、技能、MCP 和项目指令。

Chat 中按 `g` 只调整本会话。正在输入时用 `Ctrl+G` 可以保留草稿。新选择在下一条消息发送成功后保存，恢复会话会带回这份选择。长程任务页按 `6` 进入，`n` 新建时可选执行配置，`g` 只调整选中的任务，从下一轮领取生效。选“跟随项目”可以撤销局部覆盖。选择自定义底座时，Baton 仅向选中的 CLI 查询模型。按 `/` 搜索，按 `Ctrl+R` 重新读取。模型未上报时可以手动输入 ID。模型提供专属强度时优先使用，只有通用选项时界面标明“底座通用”。

仪表盘按 `u` 查看 Codex 和 agy 的 5 小时、每周剩余百分比和重置时间。按 `r` 重新读取，按 `Esc` 返回。窗口未上报和剩余 0% 分开显示。终端以服务端运行用户所使用的 CLI 为准。

## 终端操作

构建后在交互终端直接运行 `./bin/baton`。可用 `baton --api http://主机地址:8787/cli/api` 指向可信后端，旧入口 `baton-tui -server http://主机地址:8787/cli` 仍可用。终端只访问 HTTP API，按 `q` 退出不会中断服务。客户端每两秒刷新当前页面，断开后自动重连。后端单独管理项目数据，避免对同一个目录再次启动服务。

| 按键 | 操作 |
|---|---|
| `p`、`t` | 选择项目、线程。按 `n` 新建，按 Enter 进入。线程首次收到事件后持久化 |
| `g` | 首页调整项目默认值，Chat 调整当前会话，长程任务页调整选中任务。输入时按 `Ctrl+G` |
| `1`、`i` | 回到对话、输入消息，Enter 发送，Esc 取消 |
| `0` | 返回仪表盘，Enter 恢复本项目最近会话 |
| `c` | 从仪表盘进入新 Chat。Chat 内按 `n` 新建，`g` 选择 Agent，`Enter`/`i` 输入，Enter 发送，`a` 答复，Esc 返回 |
| `h` | 历史会话。输入时可用 `/resume` 或 `/new`。空输入框也可以按 Ctrl+R |
| `Ctrl+O` / `Ctrl+V` | Chat 中选择本机图片 / 读取剪贴板 PNG，`Ctrl+X` 移除最后一张 |
| `v` | 在 Chat 查看大图，`n` / `p` 翻页，Esc 或 `q` 返回 |
| `m` | 在 Chat 中切换 Markdown 和 Mermaid 预览与原文。输入时照常键入字母 |
| `d`、`a` | 在对话中触发离线报价、回答问题。方向键选择，空格切换多选，Enter 确认 |
| `2`、`3` | 查看所有问题、定时跟进。问题页按 `a` 或 Enter 回答选中问题。跟进页按 `n` 安排新提醒，如 `15m` |
| `4`、`5`、`6` | 打开文件、执行记录、长程任务。Enter 查看详情，Esc 返回 |
| `s`、`x` | 暂停或恢复项目，关闭选中问题或取消选中跟进、任务。需确认 |
| `y` | 在运行记录或长程任务中，核实外部操作后确认重试失败事件 |
| `?`、`r` | 查看帮助、刷新。若提示提交失败，`r` 重试原请求，Esc 放弃 |

旧分段工作仍可按 `6`、`n` 创建任务。指定目标、交付文件、必须包含的文本和分段上限。后端逐步检查文件，遇到问题就结束本轮，等收到答复后再调用当前项目的 CLI。

## 构建与测试

| 目标 | 命令 |
|---|---|
| 构建后端、命令行和终端 | `make all` |
| 命令行与脚本回归 | `make cli-e2e`，需要 Python 3 和 Bash，使用临时后端和模拟 Codex |
| 终端交互回归 | `make tui-e2e`，需要 tmux，使用临时项目 |
| 构建并启动 API 服务 | `make run` |
| 指定数据目录和端口 | `./bin/batond -data ./data -addr 127.0.0.1:8787` |
| 开启可选长程执行 | `./bin/batond -long-work` |
| 静态分析与竞态检查 | `make test` |
| 长程恢复回归 | `make recovery-e2e`，Python 3 标准库和模拟 CLI，使用临时端口与数据目录 |
| 全部端到端回归 | `make e2e` 依次覆盖命令行、恢复和终端交互 |

省略 `-agent` 时 `/api` 使用离线演示器，可回显消息、处理示例报价、触发提醒和演示分段执行。离线长程示例会写入 `DEMO_COMPLETE`。

## 终端演练

连接离线演示，按 `n` 新建项目，按 `d` 触发报价。按 `2` 查看问题，用 `a` 或 Enter 打开答题表单。选择「只计货款 8800 元」后按 Enter 确认。按 `4` 选中 `artifacts/comparison.csv`，按 Enter 预览结果。

## 把 baton 用作 Agent 工具

每次事件启动一个新会话。宿主将 [Baton Skill](skills/baton/SKILL.md) 写入临时目录的 `.agents/skills/baton/SKILL.md` 和 `.claude/skills/baton/SKILL.md`。先在 `$BATON_ROOT` 读取 `.alwayson/turn.json`、`AGENTS.md`、`goal.md` 和项目记忆。以下命令在 Agent 会话内执行。

```sh
"$BATON_CLI_PATH" context
"$BATON_CLI_PATH" skill show
"$BATON_CLI_PATH" question ask --title '按什么周期汇总？' --option '按周' --option '按月'
```

提问立即提交当前材料和问题卡，随后退出。用户可以在 TUI 中回答，也可以用 `baton question get`、`baton question answer` 查看并回答。普通任务在同一线程收到 `question.answered`，由当时选定的 CLI 开新会话按实际答复接续。等待期间可重启服务或切换执行器。

普通任务可直接回复，或用 `baton message send` 提交项目内部消息、`baton run silent` 静默提交。旧分段工作兼容 `baton work checkpoint` 和 `baton work complete`。收尾命令成功后立即退出，不再提交。Outbox 的本地回执只表示消息进入项目动态。外部写入需另行授权并核对连接器回执。详见[会话命令与注入变量](docs/CLI.md#agent-会话工具)和[会话结果协议](docs/API.md#会话结果协议)。

## 本机 CLI 接入

| 执行器 | `-agent` 或项目 `agent` | 默认程序 | 可选宿主环境变量 |
|---|---|---|---|
| Codex | `codex` | `codex` | `ALWAYSON_CODEX_BIN`、`ALWAYSON_CODEX_MODEL`、`ALWAYSON_CODEX_EFFORT` |
| Claude Code | `claude` | `claude` | `ALWAYSON_CLAUDE_BIN`、`ALWAYSON_CLAUDE_MODEL` |
| Qoder CLI | `qodercli` | `qodercli` | `ALWAYSON_QODERCLI_BIN`、`ALWAYSON_QODERCLI_MODEL` |
| CodeBuddy | `codebuddy` | `codebuddy` | `ALWAYSON_CODEBUDDY_BIN`、`ALWAYSON_CODEBUDDY_MODEL`、`ALWAYSON_CODEBUDDY_EFFORT` |
| Antigravity CLI | `agy` | `agy` | `ALWAYSON_AGY_BIN`、`ALWAYSON_AGY_MODEL` |

- 宿主配置继续使用 `ALWAYSON_*`。会话变量优先使用 `BATON_*`，保留对应 `AO_*` 别名。启动时从服务的 `PATH` 查找程序。可用 `_BIN` 指定绝对路径，`_MODEL` 留空沿用 CLI 默认模型。安装或改配置后重启后端。已移除内置模型循环，启动前请清除旧 `ALWAYSON_CHAT_URL` 和 `ALWAYSON_MODEL`。
- CodeBuddy 当模型为 `deepseek-v4.1-flash` 且未显式配置推理强度时默认 `max`。其他模型不会自动设为 `max`。`ALWAYSON_CODEBUDDY_EFFORT` 支持 `minimal`、`low`、`medium`、`high`、`xhigh`、`max`，非法值会阻止启动。`baton agents` 和运行记录显示实际模型与推理强度，启动参数包含对应的 `--effort`。Codex 保留 `ALWAYSON_CODEX_EFFORT` 及原有选项。双入口模式由 `-local-agent` 选择 `/cli/api` 的默认执行器，默认 `codebuddy`，项目已显式指定的执行器保持不变。
- 每轮单独启动 `codex exec --json` 或其他 CLI 的 `-p --output-format json`。会话 ID 仅用于追踪。程序不会请求恢复厂商聊天历史。
- CLI 的临时工作目录包含受管项目材料和 `.alwayson/turn.json`。每轮最多提交 32 份改动，限 `memory/`、`work/`、`inputs/`、`artifacts/` 下的一级 UTF-8 文件，每份至多 2 MiB。禁止删除材料，修改 `AGENTS.md` 和 `goal.md` 请用 API。临时目录不会同步其他文件或整个 Git 仓库。
- **特权模式**下 CLI 以服务用户身份运行，可直接使用原生文件、Shell 和网络工具。临时目录只用于交接材料，不提供权限隔离。项目内容可能发送给当前 CLI 的服务商。仅处理可信项目，勿在材料里保存密钥。
- `-session-timeout` 默认 2 小时，可设为 1 秒到 24 小时。启动后遇到超时、进程异常、暂停或结果无效，后端隔离事件。原生工具对外操作可能已生效，先核实外部结果，再手动重试。缺少指定程序时不会自动改用其他 CLI。
- 若 CLI 成功退出、材料校验通过，但检查点格式有误，后端单独保存失败草稿。按 `5` 查看运行详情，核实后在最新失败记录上按 `y` 重试。新会话会恢复这个事件的草稿，跳过之后被编辑或删除的文件。可先按 `g` 切换 CLI。中断、超时和不合规材料不会生成新草稿。
- 使用旧协议时，分段任务可在 `.alwayson/progress.txt` 或 `.alwayson/done.txt` 写纯文本检查点，也可继续用 `.alwayson/result.json`，每轮只能写一种。声明完成时，后端仍会检查交付文件和必需文本。
- 独立后端可用 `ALWAYSON_TOOL_URL` 配置 HTTP 连接器，按需用 `ALWAYSON_TOOL_KEY` 提供凭据。会话用 `baton operation execute KEY JSON` 调用。宿主发送稳定的 `Idempotency-Key`，要求对端去重并返回非空回执。未知结果需先核实并调用 `/operations/{op}/reconcile`。这套回执只覆盖连接器操作。

## 如何组织代码

| 位置 | 职责 |
|---|---|
| `cmd/alwayson` | 参数、CLI 与连接器装配、监听与优雅停机 |
| `cmd/ao` | 通过 HTTP 操作项目，支持脚本调用和管道 |
| `cmd/baton-chat`、`chat-ui/` | 可选的本机 Chat 单页与受限接口，使用 React、Ant Design 和 Ant Design X |
| `internal/core/scripts.go`、`internal/agent/bash.go` | 脚本版本、Agent 开发和修复、Bash 执行与回执 |
| `cmd/alwayson-tui`、`internal/tui` | Bubble Tea、Bubbles、Huh、Lip Gloss 终端工作台与 HTTP 客户端 |
| `internal/core/store.go`、`files.go`、`archive.go` | 每项目状态库、不可变文件、逻辑快照与冻结导入 |
| `internal/core/events.go`、`runtime.go`、`drafts.go` | 输入去重、执行租约、上下文、状态提交、草稿与恢复 |
| `internal/core/timers.go`、`questions.go`、`outbox.go`、`tools.go` | 定时器、异步提问、投递、特权工具与回执 |
| `internal/core/task_store.go`、`task_exec.go` | 任务依赖、领取、交接与恢复 |
| `internal/core/work.go` | 旧分段任务兼容 |
| `internal/agent` | 本机 CLI 适配、项目材料交接、结果解析、可选 HTTP 连接器与离线演示 |
| `internal/logbook` | 结构化 JSON 日志、索引、留存与游标分页 |
| `internal/httpapi` | 多项目宿主、HTTP 路由及测试 |

[原设计和验收编号](docs/design/DESIGN.zh-CN.md) · [HTTP 使用与迁移](docs/API.md) · [验收覆盖及边界](docs/TESTING.md)

## 运行日志

仪表盘按 `l` 打开日志。用 `baton logs report --task build` 查项目任务，`baton logs --system` 查请求与服务启停。默认返回 JSON，加 `--follow` 逐行输出 JSON。日志最多保留 30 天。每个项目的 JSON 日志上限为 1 GiB，系统日志上限为 5 GiB。超出任一限制就删除最旧的记录。参见[筛选、翻页和留存](docs/CLI.md#查运行日志)。

## 数据与恢复

每个项目使用 `data/<project_id>/.runtime/state.sqlite` 与 `.runtime/objects/`。SQLite 中的逻辑记录与文件指针是权威状态。根目录的 `project.json`、`goal.md`、`memory/`、`work/`、`inputs/` 和 `artifacts/` 是可读视图。编辑请走 API 并带项目版本号。视图出现未登记修改时，先备份修改内容并处理冲突，避免直接覆盖运行目录。

每个项目同一时刻只允许一个有效执行者，各项目可并发处理。重新打开项目时，后端会恢复尚未启动 CLI 的中断事件，隔离已启动 CLI 的中断事件并核对未完成操作。持久化的通知队列默认投递到本地项目动态。暂停期间仍可接收入站事件和答案，已发出的外部请求仍需核实结果。

当前支持可信单机项目、文本文件和本地通知。大型二进制资料、内建邮件或企业聊天连接器、多机分布式调度、角色与审批均不在此版本范围内。备份和迁移使用[暂停后导出的 ZIP](docs/API.md#快照)。新宿主需另备客户端、执行器与登录、脚本依赖和连接器配置。导入后项目冻结，确认旧实例停用再接管。
