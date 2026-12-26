# Baton（接力）

Baton 是单机多项目运行时，原名 Always-on Agent。Go 服务持续接收事件，按需启动 Codex、Claude Code、Qoder CLI、CodeBuddy 或 agy。常规任务可以直接由 Bash 执行。后端从项目恢复目标、记忆、工作材料、问题答复和操作回执。命令行、TUI 和 Web 共用 HTTP API。

**版本 0.1.0** · Linux / WSL2 · Go 1.25 + SQLite · Bubble Tea 终端客户端。独立运行，沿用各 CLI 自己的登录状态。

用平台自己的 Bash 执行器从受管源码构建、启动并检验一个独立实例，见[自举验收](docs/SELFHOST.md)。

## 本地运行

需要 Go 1.25、支持 CGO 的 C 编译器和 Make。先构建服务端、命令行和终端界面。以下示例只在本机运行离线演示。

```sh
make server client terminal
./bin/batond -web="" -data data/demo -long-work
# 在另一终端
export BATON_API=http://127.0.0.1:8787/api
./bin/baton health
./bin/baton --help
./bin/baton-tui
```

`baton`、`batond`、`baton-tui` 分别兼容旧命令 `ao`、`alwayson`、`alwayson-tui`。原 Go 包路径、`.alwayson/`、数据目录、快照和 JSON 协议沿用原名。客户端按 `--api`、`BATON_API`、`AO_API`、默认地址的顺序选择服务。TUI 用 `-server` 指定不含 `/api` 的服务地址。

### 使用本机执行器

停止上面的演示服务后，以服务用户安装并登录所需 CLI。启用会话命令和 Skill 需要匹配版本的客户端。可以用 `ALWAYSON_AO_BIN` 指定客户端绝对路径。显式配置无效会阻止启动。未指定时先在服务端同目录查找 `baton`、`ao`，再查找 `PATH`。均未找到时服务会告警并继续使用旧文件协议。使用脚本还需在服务的 `PATH` 中安装 Bash 及脚本依赖。

```sh
# 终端一，默认监听 127.0.0.1:8787，按需更换默认 CLI
./bin/batond -web="" -agent codex -data data/agents -long-work

# 终端二，连接根路径的后端
export BATON_API=http://127.0.0.1:8787/api
./bin/baton agents
./bin/baton-tui
```

也可以在同一端口保留局域网离线演示。启动时选择以下双入口配置，两个数据目录必须互相独立。

```sh
make server
./bin/batond -addr 0.0.0.0:8787 -data data/preview -local-agent-data data/cli -long-work
# 在另一个终端使用本机真实 CLI，默认 Codex
export BATON_API=http://127.0.0.1:8787/cli/api
./bin/baton agents
```

双入口模式下，`baton` 默认连接 `http://127.0.0.1:8787/cli/api`，`make cli-tui` 连接同一后端，只接受回环来源与本机 Host。单入口服务使用 `BATON_API=http://127.0.0.1:8787/api`。`make tui` 连接根路径的离线演示，原有示例保留在 `data/preview`。Web 演示需要先运行 `make web`。允许访问该端口的设备都能读写演示数据，限可信网络使用，勿转发本机 CLI 入口。

### 从命令行执行 Bash

以下示例需连接已启用 Bash 的真实执行入口，可用 `./bin/baton health` 核对 `bash` 字段。执行过程无需模型。脚本在后端主机上运行，建议使用独立的示例项目。

```sh
make client
./bin/baton health
./bin/baton project create daily --title 日报 --goal 汇总输入 --agent codex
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

## 终端操作

构建后直接运行 `./bin/baton-tui`。可用 `-server http://主机地址:8787` 指向其他可信服务。终端只访问 HTTP API，按 `q` 退出不会中断服务。客户端每两秒刷新当前页面，断开后自动重连。后端单独管理项目数据，避免对同一个目录再次启动服务。

| 按键 | 操作 |
|---|---|
| `p`、`t` | 选择项目、线程。按 `n` 新建，按 Enter 进入。线程首次收到事件后持久化 |
| `g` | 切换当前项目的 CLI。等待答复时也可切换，执行中禁止切换 |
| `1`、`i` | 回到对话、输入消息，Enter 发送，Esc 取消 |
| `d`、`a` | 在对话中触发离线报价、回答问题。方向键选择，空格切换多选，Enter 确认 |
| `2`、`3` | 查看所有问题、定时跟进。跟进页按 `n` 安排新提醒，如 `15m` |
| `4`、`5`、`6` | 打开文件、执行记录、长程任务。Enter 查看详情，Esc 返回 |
| `s`、`x` | 暂停或恢复项目，关闭选中问题或取消选中跟进、任务。需确认 |
| `y` | 在运行记录或长程任务中，核实外部操作后确认重试失败事件 |
| `?`、`r` | 查看帮助、刷新。若提示提交失败，`r` 重试原请求，Esc 放弃 |

用 `-long-work` 开启分段工作后，按 `6`、`n` 创建任务。指定目标、交付文件、必须包含的文本和分段上限。后端逐步检查文件，遇到问题就结束本轮，等收到答复后再调用当前项目的 CLI。

## 构建与测试

| 目标 | 命令 |
|---|---|
| 构建后端、命令行和终端 | `make server client terminal` |
| 命令行与脚本回归 | `make cli-e2e`，需要 Python 3 和 Bash，使用临时后端和模拟 Codex |
| 终端交互回归 | `make tui-e2e`，需要 tmux，使用临时项目 |
| 可选 Web 控制台 | `make run` 后打开 [本地控制台](http://127.0.0.1:8787)。构建 Web 需要 Node.js 24 与 npm |
| 指定数据目录和端口 | `./bin/batond -data ./data -addr 127.0.0.1:8787` |
| 开启可选长程执行 | `./bin/batond -long-work` |
| 开发前端 | 启动后端后执行 `npm --prefix web ci` 和 `npm --prefix web run dev` |
| 静态分析与竞态检查 | `make test` |
| 长程恢复回归 | `make recovery-e2e`，Python 3 标准库和模拟 CLI，使用临时端口与数据目录 |
| 浏览器回归 | `CHROMIUM_PATH=/path/to/chromium make e2e`，临时服务会自行关闭 |

省略 `-agent` 时根路径使用离线演示器，可回显消息、处理示例报价、触发提醒和演示分段执行。离线长程示例会写入 `DEMO_COMPLETE`。

## Web 控制台演练

1. 新建项目，填写名称和目标。在「收件箱」输入框下方选择「报价演示」，系统收到模拟 T42 报价，生成问题卡。本轮运行随即结束。
2. 在左侧「对话线程」旁点加号，新建一个线程发送消息。手机上先打开左上角菜单。可停止服务，再用相同数据目录重启。主线程里的问题仍然可见。
3. 回到主线程，选择「只计货款 8800 元」并提交。含运费 9150 元是推荐选项，系统不会自动采用。
4. 在回复中预览并下载 `comparison.csv`，比较金额为 8800 元。点文件名查看完整内容，最后一列是答复 ID。再次报价会更新同名文件，只有生成当前版本的回复显示文件卡。「执行记录」可以追溯事件和处理结果。
5. 可在「定时器」添加跟进，或在等待回答时暂停、导出、停止旧实例。用另一个数据目录启动后导入，核实旧实例已停止再接管。

## 把 baton 用作 Agent 工具

每次事件启动一个新会话。宿主将 [Baton Skill](skills/baton/SKILL.md) 写入临时目录的 `.agents/skills/baton/SKILL.md` 和 `.claude/skills/baton/SKILL.md`。先读 `.alwayson/turn.json`、`AGENTS.md`、`goal.md` 和项目记忆。以下命令在 Agent 会话内执行。

```sh
"$BATON_CLI_PATH" context
"$BATON_CLI_PATH" skill show
"$BATON_CLI_PATH" question ask --title '按什么周期汇总？' --option '按周' --option '按月'
```

提问立即提交当前材料和问题卡，随后退出。用户可以在 Web、TUI 或另一终端用 `baton question get`、`baton question answer` 查看并回答。普通任务在同一线程收到 `question.answered`，由当时选定的 CLI 开新会话按实际答复接续。等待期间可重启服务或切换执行器。

普通任务可直接回复，或用 `baton message send` 提交项目内部消息、`baton run silent` 静默提交。分段工作用 `baton work checkpoint` 和 `baton work complete`。收尾命令成功后立即退出，不再提交。Outbox 的本地回执只表示消息进入项目动态。外部写入需另行授权并核对连接器回执。详见[会话命令与注入变量](docs/CLI.md#agent-会话工具)和[会话结果协议](docs/API.md#会话结果协议)。

## 本机 CLI 接入

| 执行器 | `-agent` 或项目 `agent` | 默认程序 | 可选宿主环境变量 |
|---|---|---|---|
| Codex | `codex` | `codex` | `ALWAYSON_CODEX_BIN`、`ALWAYSON_CODEX_MODEL`、`ALWAYSON_CODEX_EFFORT` |
| Claude Code | `claude` | `claude` | `ALWAYSON_CLAUDE_BIN`、`ALWAYSON_CLAUDE_MODEL` |
| Qoder CLI | `qodercli` | `qodercli` | `ALWAYSON_QODERCLI_BIN`、`ALWAYSON_QODERCLI_MODEL` |
| CodeBuddy | `codebuddy` | `codebuddy` | `ALWAYSON_CODEBUDDY_BIN`、`ALWAYSON_CODEBUDDY_MODEL` |
| Antigravity CLI | `agy` | `agy` | `ALWAYSON_AGY_BIN`、`ALWAYSON_AGY_MODEL` |

- 宿主配置继续使用 `ALWAYSON_*`。会话变量优先使用 `BATON_*`，保留对应 `AO_*` 别名。启动时从服务的 `PATH` 查找程序。可用 `_BIN` 指定绝对路径，`_MODEL` 留空沿用 CLI 默认模型。安装或改配置后重启后端。已移除内置模型循环，启动前请清除旧 `ALWAYSON_CHAT_URL` 和 `ALWAYSON_MODEL`。
- 每轮单独启动 `codex exec --json` 或其他 CLI 的 `-p --output-format json`。会话 ID 仅用于追踪。程序不会请求恢复厂商聊天历史。
- CLI 的临时工作目录包含受管项目材料和 `.alwayson/turn.json`。每轮最多提交 32 份改动，限 `memory/`、`work/`、`inputs/`、`artifacts/` 下的一级 UTF-8 文件，每份至多 2 MiB。禁止删除材料，修改 `AGENTS.md` 和 `goal.md` 请用 API。临时目录不会同步其他文件或整个 Git 仓库。
- **特权模式**下 CLI 以服务用户身份运行，可直接使用原生文件、Shell 和网络工具。临时目录只用于交接材料，不提供权限隔离。项目内容可能发送给当前 CLI 的服务商。仅处理可信项目，勿在材料里保存密钥。
- `-session-timeout` 默认 15 分钟，可设为 1 秒到 24 小时。启动后遇到超时、进程异常、暂停或结果无效，后端隔离事件。原生工具对外操作可能已生效，先核实外部结果，再手动重试。缺少指定程序时不会自动改用其他 CLI。
- 若 CLI 成功退出、材料校验通过，但检查点格式有误，后端单独保存失败草稿。按 `5` 查看运行详情，核实后在最新失败记录上按 `y` 重试。新会话会恢复这个事件的草稿，跳过之后被编辑或删除的文件。可先按 `g` 切换 CLI。中断、超时和不合规材料不会生成新草稿。
- 使用旧协议时，分段任务可在 `.alwayson/progress.txt` 或 `.alwayson/done.txt` 写纯文本检查点，也可继续用 `.alwayson/result.json`，每轮只能写一种。声明完成时，后端仍会检查交付文件和必需文本。
- 独立后端可用 `ALWAYSON_TOOL_URL` 配置 HTTP 连接器，按需用 `ALWAYSON_TOOL_KEY` 提供凭据。会话用 `baton operation execute KEY JSON` 调用。宿主发送稳定的 `Idempotency-Key`，要求对端去重并返回非空回执。未知结果需先核实并调用 `/operations/{op}/reconcile`。这套回执只覆盖连接器操作。

## 如何组织代码

| 位置 | 职责 |
|---|---|
| `cmd/alwayson` | 参数、CLI 与连接器装配、监听与优雅停机 |
| `cmd/ao` | 通过 HTTP 操作项目，支持脚本调用和管道 |
| `internal/core/scripts.go`、`internal/agent/bash.go` | 脚本版本、Agent 开发和修复、Bash 执行与回执 |
| `cmd/alwayson-tui`、`internal/tui` | Bubble Tea、Bubbles、Huh、Lip Gloss 终端工作台与 HTTP 客户端 |
| `internal/core/store.go`、`files.go`、`archive.go` | 每项目状态库、不可变文件、逻辑快照与冻结导入 |
| `internal/core/events.go`、`runtime.go`、`drafts.go` | 输入去重、执行租约、上下文、状态提交、草稿与恢复 |
| `internal/core/timers.go`、`questions.go`、`outbox.go`、`tools.go` | 定时器、异步提问、投递、特权工具与回执 |
| `internal/core/work.go` | 默认关闭的长程工作扩展 |
| `internal/agent` | 本机 CLI 适配、项目材料交接、结果解析、可选 HTTP 连接器与离线演示 |
| `internal/httpapi` | 多项目宿主、HTTP 路由及测试 |
| `web` | React、Ant Design、Ant Design X、TanStack Query、Papa Parse、Vite 与浏览器测试 |

[原设计和验收编号](docs/design/DESIGN.zh-CN.md) · [HTTP 使用与迁移](docs/API.md) · [验收覆盖及边界](docs/TESTING.md)

## 数据与恢复

每个项目使用 `data/<project_id>/.runtime/state.sqlite` 与 `.runtime/objects/`。SQLite 中的逻辑记录与文件指针是权威状态。根目录的 `project.json`、`goal.md`、`memory/`、`work/`、`inputs/` 和 `artifacts/` 是可读视图。编辑请走 API 并带项目版本号。视图出现未登记修改时，先备份修改内容并处理冲突，避免直接覆盖运行目录。

每个项目同一时刻只允许一个有效执行者，各项目可并发处理。重新打开项目时，后端会恢复尚未启动 CLI 的中断事件，隔离已启动 CLI 的中断事件并核对未完成操作。持久化的通知队列默认投递到本地项目动态。暂停期间仍可接收入站事件和答案，已发出的外部请求仍需核实结果。

当前支持可信单机项目、文本文件和本地通知。大型二进制资料、内建邮件或企业聊天连接器、多机分布式调度、角色与审批均不在此版本范围内。备份和迁移使用[暂停后导出的 ZIP](docs/API.md#快照)。新宿主需另备客户端、执行器与登录、脚本依赖和连接器配置。导入后项目冻结，确认旧实例停用再接管。
