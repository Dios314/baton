# Baton 命令行指南

`baton` 包含命令行和 Bubble Tea 交互界面，二者共用 HTTP 接口。在仓库根目录构建并加入当前终端的搜索路径。

```sh
make all
export PATH="$PWD/bin:$PATH"
baton --help
```

以下示例假定 `baton` 已在 `PATH` 中。`baton --help` 或命令末尾的 `--help` 列出全部用法。示例中的项目、事件、问题、运行 ID 及版本号需要替换为实际值。

## 项目任务

启用真实 Agent 和 `-long-work`，检查 `baton health` 的 `tasks`。任务按项目隔离，继承项目执行配置。以下示例假设项目 `report` 已创建。可以先暂停空闲项目、安排任务，再恢复调度。

```sh
baton project pause report
baton task add report --id T01 --title '汇总明细' --priority 80 --description '读取 inputs/orders.csv' --acceptance '金额按分计算'
baton task add report --id T02 --title '验证总额' --depends T01
baton task update report T02 --version 1 --acceptance '欠款和退款都计入'
baton task list report
baton task ready report
baton task show report T01
baton project resume report
```

同一 ID 重复创建时定义必须一致。多依赖用逗号分隔，移除全部用 `--clear-depends`。线程默认同 ID，可用 `--thread` 指定。数字优先级 0 到 100，越大越先。相同优先级按创建顺序。`ready` 列出依赖均完成且已到重试时间的待办。`task list` 包含全部状态。活动会话独占项目，先处理已有事件。

在受管开发会话中，项目、任务和运行 ID 由 `BATON_PROJECT_ID`、`BATON_TASK_ID`、`BATON_RUN_ID` 注入，兼容 `AO_*`。`claim` 领取本轮候选项，也可传入该 ID 核对。只在领取成功后修改工作区。

```sh
"$BATON_CLI_PATH" task claim
"$BATON_CLI_PATH" context
# 完成工作并核实验收标准后执行
"$BATON_CLI_PATH" task complete "$BATON_TASK_ID" --result '汇总和退款测试均通过'
```

- 每轮只提交一种结束动作。`--result` 可选。主动交还用 `task release "$BATON_TASK_ID"`，等待决策用 `question ask --title '是否包含退款？'`。问题答复后新会话可读 `event.payload.answers`。问题被关闭、过期或材料失效时任务阻塞。
- 正常退出但未完成、释放、进程异常或租约中断都会重新排队。连续三次未完成会阻塞。平台连接器结果未知时直接阻塞，先核实并用 `operation reconcile` 记录真实回执。绑定目录中的文件和命令可能已生效，重试前务必核实。
- 人工可用 `task block report T01`、`task reopen report T01`、`task cancel report T01`、`task complete report T01`。写入时可指定 `--version N`，省略则 CLI 先读当前版本。人工操作不能抢占正在执行的任务。运行页中的任务失败记录只供核对。任务自动接续，阻塞后核实情况再从任务页重开。TUI 的 `7` 页支持查看和干预，`6` 保留旧工作。
- 任务完成表示执行者已核验并提交完成。`acceptance` 是给执行者的验收要求。需要独立自动验收时另行安排 Bash 脚本，按实际结果重开任务。无需维护进度文件。

## 本机工作区

一个系统用户共享一个 `batond.service`，每个项目有独立数据库和队列。同一项目串行执行，不同项目可并行执行。在项目根目录显式登记一次。未绑定的老项目继续使用每轮独立的受管目录。

```sh
baton init                 # 绑定当前目录并生成项目 ID，重复执行返回原项目
baton here                 # 在子目录也可查询，未命中返回 {}
baton project workspace example
baton project bind example .   # 已有项目选择此命令，无需先 init
baton project unbind example   # 保留项目、源码和 Git 记录
```

可以用 `baton init new-id --path DIR --title NAME` 指定新项目。路径按真实目录匹配，嵌套绑定取最近的根目录。同一目录只能归属一个项目。改绑前先解除原绑定，项目有执行中或排队事件时先等到空闲。仪表盘选择工作区 管理当前项目的绑定。显式选择项目或指定会话时尊重选择。绑定前检查目录和已有定时任务，后续任务可直接改动源码。

默认连接下 `baton`、`baton resume`、`baton-tui` 和工作区命令先探测本地服务。健康实例直接复用。尚未监听时通过 systemd 用户服务按需启动。多个终端可同时连接，首次恢复大量项目时客户端最多等待两分钟。显式传入地址或设置 `BATON_API`、`AO_API` 将关闭自动拉起。常规非交互命令仍可直接请求指定服务。

| 操作 | 范围 |
| --- | --- |
| `baton daemon status` | 查看用户服务、PID、自启及健康状态，仅读取 |
| `baton daemon install` | 安装并启用登录自启，保留自定义 unit |
| `baton daemon start` | 安装或启动并等待本地 API 就绪 |
| `baton daemon logs` | 查看最近 80 条用户服务日志，每条一行 journal JSON |
| `baton daemon stop`、`restart` | 停止或重启整个用户服务，会影响所有项目，操作前检查任务 |

默认服务使用同目录的 `batond` 和 `127.0.0.1:8787`，两套数据在 `$XDG_DATA_HOME/baton`（缺省为 `~/.local/share/baton`）的 `preview`、`projects` 目录。旧服务迁移时先指定原数据目录，停止旧服务，再切换。生命周期命令只管理用户级 `batond.service`。关闭 TUI 不影响任务。服务异常退出由 systemd 尝试重新启动，已进入外部执行的事件需要人工核对再重试。需要最后一次注销后继续运行或开机即启动时可按本机策略使用 `loginctl enable-linger "$USER"`。关机、休眠或 WSL 实例关闭期间无法执行。没有用户级 systemd 时可手动启动 `batond` 并显式指定 API。

## 查运行日志

在仪表盘选择日志，可切换范围、筛选错误、查看详情或刷新。先从项目的任务或事件入手，遇到请求被拒绝、服务重启等问题时，再查系统日志。两套日志分别计数，不能混用游标。

```sh
baton logs report --task build | jq '.items[] | {seq, at, kind, action, previous, state, reason, run_id}'
baton logs report --event "$event" --limit 50
baton logs report --run "$run"
baton logs report --kind run --state failed --reason script_exit
baton logs report --event-type task.pick
baton logs report --wakeup follow-build
baton logs report --receipt "$receipt"
baton logs report --level error --follow | jq -c '{seq, at, kind, action, reason, event_id, run_id}'
baton logs --system --kind daemon
baton logs report --system --kind http | jq '.items[] | select(.status >= 400)'
baton logs --system --request "$request_id"
```

项目日志将状态变更和对应业务记录放在同一个 SQLite 事务中。比如先用 `--event` 核对入队、领取和结果，按 `run_id` 区分多次尝试，再查关联任务、问题、唤醒回执和消息投递。相同输入重复送达可查 `action=duplicate`。被拒绝的请求不会产生已提交的业务变更，可在系统日志查 HTTP 状态、路由模板、原因码和请求 ID。本机 CLI 收到 HTTP 错误时，在诊断末尾显示服务端生成的请求 ID。成功读取日志本身不生成新的请求记录。

默认输出一页 JSON，最新 100 条按序号从小到大排列。往前翻用本页第一条的 `seq` 作为 `--before`。从头导出用 `--after 0`，之后一直带相同过滤条件和上页的 `next` 作为 `--after`，直至 `more=false`。指定 `--since` 时用带时区的 RFC 3339 时间。加 `--follow` 改为每行一条 JSON，标准错误单独输出诊断。中断后带最后收到的序号重连。看到 `gap=true` 表示游标之后有记录已被清理，不能把结果当作完整历史。即使 `items` 为空，也要保存本次的 `next` 以便续查。

记录以 JSON 文档保存，SQLite 分配独立的 `seq` 主键，并为常用 JSON 字段建立索引。每个项目的日志上限为 1 GiB（1,073,741,824 字节），每个 API 数据根目录的系统日志上限为 5 GiB（5,368,709,120 字节）。两类日志独立计量，均按 UTC 时间滚动保留最近 30 天（720 小时）。任一限制触发就删除最旧的日志，不再限制条数，也不归档。服务启动、写入和空闲期间都会清理，空闲时每分钟检查一次。查询不返回过期日志。

容量按日志表中 JSON 内容的 UTF-8 字节合计，不包含 SQLite 索引、预写日志（WAL）或同库的业务记录。删除后的空闲页可复用，数据库文件不一定立即缩小。任务和运行状态不随日志过期而删除。`baton daemon logs` 读取的系统日志由 journald 单独管理。

项目记录随项目的 `.runtime/state.sqlite` 保存，系统记录位于数据根目录的 `.runtime/activity.sqlite`。两个入口的数据分别查询。项目 ZIP 不携带日志。升级前的历史无法重建，首次升级或导入时仅对最近 100 个已有事件记录 `snapshot`，表示当时观察到的状态。项目 ID、任务 ID 等标识符会出现在日志中，避免在这些字段填密钥。日志不收集环境变量值、问答正文、原始请求体、脚本输出或第三方模型内部对话。外部 CLI 自己执行的内部步骤只在通过 Baton 接口或提交结果时可见。

进程未启动时，可用 `baton daemon logs` 查 systemd 用户服务最近 80 条日志，每行一个 journal JSON 对象。新版本守护进程的应用日志在 `MESSAGE` 中，可用 `jq -c '.MESSAGE | fromjson?'` 提取。旧版文本与 systemd 提示不会匹配这个过滤器。

## 连接与输入输出

旧命令 `ao` 仍可用。地址按 `--api URL`、`BATON_API`、`AO_API`、`http://127.0.0.1:8787/cli/api` 的顺序选取。请给出完整 HTTP(S) API 地址，不附带凭据、查询或片段。单入口宿主可使用 `/api`，双入口宿主的 `/cli/api` 会连接真实执行器，触发任务可能消耗额度。

```sh
baton health
baton agents
baton models
baton models codebuddy
baton quota
baton quota codex
baton --api http://127.0.0.1:8787/api project list
export BATON_API=http://127.0.0.1:8787/cli/api
baton api GET /projects
baton api GET '/projects/report/questions?state=open'
```

- `baton api METHOD /path [JSON]` 直通 API，路径相对于所选地址，以单个 `/` 开头。导入 ZIP 的用法见文末。
- 所有 JSON 参数支持内联原文、`-` 读取标准输入、`@文件` 读取本地文件。普通 JSON 请求上限为 4 MiB。`--file` 接受文件路径或 `-`，脚本及项目文件按 UTF-8 原文读取，单文件上限为 2 MiB。
- 成功时将响应原样写入标准输出，通常为 JSON。`--stdout` 只写出脚本的标准输出，快照导出直接写出 ZIP 字节。诊断只写标准错误。成功退出码为 0，用法、网络、非 2xx 响应及等待失败均为非零。
- 客户端使用 HTTP/1.1，单次请求限时 60 秒，拒绝重定向，不自动重发写请求。连接中断后，服务端可能已完成写入，请先查事件、运行和操作回执。
- 诊断不打印完整请求和响应，错误说明仅选取简短且通过过滤的 `error`。成功响应可能含项目数据、脚本输出或会话信息，请妥善保管。敏感 JSON 可通过标准输入传递。

## 终端界面

用 `make terminal` 构建 Bubble Tea 客户端。运行 `./bin/baton-tui` 默认连接 `http://127.0.0.1:8787/cli`。优先级依次为显式 `-server`、`BATON_API`、`AO_API`、默认地址。环境变量使用完整 API 地址，TUI 去掉末尾的 `/api`。连接失败时只重试该入口。单入口示例为 `./bin/baton-tui -server http://127.0.0.1:8787`。

在「问题」选择一行并确认即可作答。也可以在对话页选择回答。

## 实时选择执行器

`baton agents` 每次查找宿主的可执行文件。`baton models [底座]` 读取实际模型和强度，`baton quota [底座]` 读取额度。命令使用宿主进程的 PATH、已设置的可执行文件位置和该用户的原生 CLI 登录状态。项目中的环境覆盖不参与探测。现有 PATH 目录中新安装和移除的 CLI 会被直接发现。服务环境变量本身发生变化后需要重新启动服务。

在首页或 Chat 选择配置，选自定义底座后实时读取模型与强度。操作栏支持搜索、重新读取和返回上一步。手工填写的模型由原生 CLI 识别。切换模型时，上一模型的强度会清除。选择已有 Profile 不触发模型查询。

选择额度，查看两类额度的剩余百分比和本地重置时间，选择重新读取，`Esc` 取消或退出。Codex 使用 app-server 的账户限额，按窗口时长识别主池。agy 使用 `usage --json` 返回的模型组。未上报的窗口、未上报的重置时间、读取失败和 0% 分别显示。

## 图片操作

在 TUI 进入 Chat。选择图片，打开文件选择器，方向键浏览，Enter 进入目录或添加图片。空格标记多张后选择图片 确认。支持括号粘贴的终端还可拖入本地图片路径，含空格时用引号或反斜杠转义。选择移除图片 移除最后一张，Esc 放弃编辑，Enter 发送。可以只发图片。单条最多 4 张，每张最多 8 MiB、2000 万像素。支持 PNG、JPEG、GIF 和 WebP，动图按解码器支持的静态帧展示。

粘贴截图功能按需从运行 TUI 的机器读取 PNG 截图。Wayland 需要 `wl-paste`，X11 需要 `xclip`，macOS 需要 `pngpaste`，WSL 可回退到 Windows PowerShell。SSH 连接时文件和剪贴板均以 TUI 所在主机为准。

预览仅请求当前项目的图片，支持附件和 Markdown 中的 `![说明](images/<id>.png)`，不会访问外部链接或自动读取本机文件。聊天中可切换原文、看大图，方向键翻页，Esc 返回。默认内嵌彩色字符缩略图。全屏按终端环境选择 Kitty、iTerm2、Sixel 或字符模式。可用 `TERMIMG_BYPASS_DETECTION=kitty|iterm2|sixel|halfblocks` 中的一个值指定协议。tmux 和 screen 中使用字符模式。

```bash
baton image upload report ./screen.png
baton image list report
baton image download report IMAGE_ID --out ./original.png
baton chat send report --image ./a.png --image ./b.jpg --text '对比两版'
baton chat send report --image-id IMAGE_ID
```

同一项目按内容去重。下载会校验摘要并拒绝覆盖现有文件。原图随项目归档，仍受 64 MiB 归档总量限制。会话优先放入当轮图片，连同历史图片最多预置 32 MiB。其余原图可通过 CLI 读取。各 Agent 的视觉能力由实际模型及其工具决定。

## Agent First Chat

运行 `baton` 打开仪表盘，优先定位当前目录所属项目。可点击页面和操作，或使用方向键、Tab 和 Enter。选择「长程开发」可填写目标并发送到 Chat。聊天输入框支持 /resume 和 /new。

```bash
baton
baton resume
baton resume report chat
baton sessions
baton chat sessions report
baton chat session report chat
baton chat resume report chat
baton chat resume report chat --text '继续上次的比较' --key more-1
```

`baton resume` 在终端里打开会话选择器。后面几条 `chat` 子命令供脚本和 Agent 使用，输出 JSON。只指定项目和线程时，`chat resume` 仅读取历史。带文字或图片时，它校验会话存在，沿用上次选择的 Agent，支持用 `--agent` 显式更改。`default` 随项目当前配置。未指定项目时，列表命令优先用会话环境变量，否则列出全部项目。

恢复使用 Baton 项目内的线程记录、图片、任务和问题。每轮启动新的执行进程，原生会话 ID 用于追溯。线程接口沿用最近 30 个事件及 30 条消息的窗口，历史会话索引不受这一窗口限制。旧的默认线程仍然叫 `chat`。

```sh
baton chat send report --text '目前有哪些工作待验收？'
baton chat send report --text '请派开发任务整理本周报价' --agent codex --thread chat --key quote-1
baton chat send report --image ./screen.png --text '请读图确认布局'
baton chat history report --thread chat
baton work list report
```

- `chat send [PROJECT]` 接受 `--text TEXT` 或 `--file FILE`，用 `--file -` 读取标准输入。可指定 `--thread`、`--agent`、`--key`。线程默认 `chat`。不传执行器时使用项目配置。重试同一请求请指定相同的键，省略时 CLI 每次生成新键。
- 发送后返回事件回执。Chat Agent 的回复、唤醒跟进、问题卡和问题提醒不进入项目 Outbox。问题卡也可在问题列表中查看。用 `chat history [PROJECT] [--thread NAME]` 查看最近事件、回复和问题。人工答复后由原管理 Agent 接手。选择「任务」或用 `task list PROJECT` 查看任务。
- `work dispatch [PROJECT] --goal TEXT --output artifacts/FILE --contains TEXT [--steps 4] [--id ID] [--thread NAME]` 把工作交给项目开发配置。项目会话内可省略项目，默认当前线程和按事件派生的任务 ID。外部调用默认线程为 `chat`，未指定 ID 时生成新 ID。多项任务分别指定稳定 ID，重复使用相同 ID 时参数须一致。
- 派工成功表示已入队。项目内串行执行，当前会话提交后开发会话才能启动。不要在当前会话等待同项目的任务。

### 插话和之后发送

`chat send` 和带消息的 `chat resume` 默认排队，等当前轮结束后再处理。要给正在回复的管理 Agent 补充文字，先从目标线程的 `chat history` 读取 `active_chat_run_id`，再用 `--steer-run ID` 指定该运行。即使有更新的消息排队，这个字段仍指向当前运行。下例中的 `run-1` 和事件 ID 请换成实际值。

```sh
baton chat history report --thread chat
baton chat send report --thread chat --steer-run run-1 --text '报价请含税' --key tax-1
baton chat resume report chat --steer-run run-1 --text '金额保留两位小数' --key digits-1
baton chat send report --thread chat --text '之后再汇总库存' --key stock-1
```

事件回执中的 `steer_run_id` 表示该消息已选中目标运行，仍需等管理 Agent 在安全点领取。用 `baton event get report ev-2` 核对事件，`state` 为 `consumed` 且 `last_run_id` 与目标运行 ID 一致，才表示同轮送达。不支持插话或本轮结束前未领取时，消息自动转为普通排队，无需重发。

仅 Chat 管理会话在较长操作后、每次派工前和最终回复前执行 `"$BATON_CLI_PATH" chat pull`。命令 `baton chat pull [PROJECT] [--run ID]` 默认使用 `BATON_PROJECT_ID` 和同项目的 `BATON_RUN_ID`，也可显式指定运行。它向 `POST /projects/{project}/chat/pull` 提交 `run_id`，原样输出领取的事件数组。将各条 `payload.text` 按顺序融入本轮，不另发一轮 Chat。收到 `[]` 时继续当前工作，不轮询，不提前处理普通排队消息。

### 管理排队消息

`chat history` 返回的 `chat_queue` 按入队顺序列出待处理的 Chat 消息，包括等待插话的消息。合并 `events` 与 `chat_queue` 时按 `event_id` 去重。用 `chat queue [PROJECT]` 指定同一线程和一条尚未领取的消息。以下三种操作分别返回更新后的事件。

```sh
baton chat queue report --thread chat --event ev-3 --action edit --text '只汇总本周库存'
baton chat queue report --thread chat --event ev-4 --action cancel
baton chat queue report --thread chat --event ev-5 --action now --run run-1
```

- `edit` 用 `--text TEXT` 或 `--file FILE` 替换完整文本，保留原图片。`--file -` 从标准输入读取。
- `cancel` 取消这条排队消息。
- `now` 停止当前回复，把指定消息置顶，交给下一轮。必须用 `--run` 显式指定该线程的 `active_chat_run_id`。如果运行已切换、消息已领取或线程不符，先重新查看会话再决定如何操作。

浏览器 Chat 代理仅开放同源的 `POST /api/projects/{id}/chat/queue` 来管理队列，不开放 `chat/pull`。

## 项目与执行器

```sh
baton project list
baton project create report --title '日报' --goal '按确认的口径生成日报' --timezone Asia/Shanghai
baton project create codex-report --title '日报' --goal '按确认的口径生成日报' --agent codex --timezone Asia/Shanghai
baton project status report
baton project agent report claude
baton project pause report
baton project resume report
```

创建时省略 `--agent` 使用宿主默认执行器。本项目开发环境配置 CodeBuddy，模型 `deepseek-v4.1-flash`、推理强度 `max`。双入口宿主由 `-local-agent` 选择 `/cli/api` 的默认执行器（默认 `codebuddy`），项目已显式指定的执行器保持不变。Codex 仍受支持，可用 `--agent codex` 选择。`baton agents` 显示宿主发现的程序及实际模型、推理强度。切换执行器会持久化，执行中切换可能返回 HTTP 409。

## Agent 会话工具

`batond` 为每轮外部 CLI 准备独立工作目录，将匹配的客户端目录加入 `PATH` 前端。内嵌的 `skills/baton/SKILL.md` 分发到 `.agents/skills/baton/SKILL.md` 和 `.claude/skills/baton/SKILL.md`。优先读取 `BATON_*`，对应的 `AO_*` 名称继续可用。配置服务、模型和连接器仍用 `ALWAYSON_*`。

| 会话变量 | 兼容名 | 含义 |
|---|---|---|
| `BATON_API` | `AO_API` | 实际监听端口和入口的完整 API 地址 |
| `BATON_CLI_PATH` | `AO_CLI_PATH` | 宿主选定的客户端绝对路径 |
| `BATON_WORKSPACE` | `AO_WORKSPACE` | Agent 或业务 Bash 本轮实际工作目录 |
| `BATON_ROOT`、`BATON_SKILL_PATH` | `AO_ROOT`、`AO_SKILL_PATH` | 本轮临时目录和其中的 .agents 技能路径 |
| `BATON_PROJECT_ID`、`BATON_THREAD_ID` | `AO_PROJECT_ID`、`AO_THREAD_ID` | 项目和当前线程 |
| `BATON_EVENT_ID`、`BATON_RUN_ID` | `AO_EVENT_ID`、`AO_RUN_ID` | 事件和本轮运行，重试时运行 ID 会变 |
| `BATON_AGENT` | `AO_AGENT` | 本轮执行器 |
| `BATON_WORK_ID`、`BATON_SCRIPT_ID` | `AO_WORK_ID`、`AO_SCRIPT_ID` | 分段工作或脚本开发、修复时按需提供 |

```sh
"$BATON_CLI_PATH" context
"$BATON_CLI_PATH" skill show
"$BATON_CLI_PATH" file list "$BATON_PROJECT_ID"
"$BATON_CLI_PATH" thread get "$BATON_PROJECT_ID" "$BATON_THREAD_ID"
```

`baton context [PROJECT] [--thread NAME] [--run ID]` 在会话内读取本轮输入快照，含已恢复的草稿信息。会话外用 `baton context report --thread main` 查项目，不领取事件。`baton skill show` 读取服务分发的 Markdown。项目管理命令显式传项目 ID，同项目的 `timer add`、`script run` 默认沿用当前线程。会话外或跨项目默认 `main`。

直接编辑本轮 `memory/`、`work/`、`inputs/`、`artifacts/` 下的一级 UTF-8 普通文件，单份最多 2 MiB，每轮最多 32 份变更。不要删除材料、创建链接或修改 `AGENTS.md`、`goal.md`。会话中用 `file put` 或 `memory patch` 会改变项目版本，可能导致本轮提交冲突。

### 提交和结束

下表各行是互斥的收尾方式。先保存材料，成功后立即退出，不再写控制文件或重复提交。回复和进度支持用 `--file FILE` 代替文本，也可用 `--file -`。

| 适用范围 | 示例 | 结果 |
|---|---|---|
| 需要用户决定 | `baton question ask --title '按什么口径？'` | 立即保存材料并返回问题卡 |
| 普通任务（非 Chat） | `baton message send --text '已核价'` | 内部消息进入项目 Outbox |
| 普通 | `baton run silent` | 提交材料，静默结束 |
| 分段 | `baton work checkpoint --summary '已汇总第一批'` | 保存本步进度 |
| 分段 | `baton work complete --summary '已核完全部报价'` | 请求验收，另查 `work list` 确认状态 |

除提问外，上述命令和 `baton operation execute KEY JSON` 默认取会话项目与运行 ID，也可显式给出 `--project ID --run ID`，需要有效的活动会话。连接器调用单独生效，不结束会话。回执不明时先用 `run get`、`question list`、`outbox list`、`operation list` 核对。

普通任务也可直接回复正文。分段工作先写 `work.output`，完成前检查 `must_contain`。脚本开发或修复需先问清问题再修改入口，只交付 `script.path`，离线 `--self-test` 仅输出 `ALWAYSON_OK`。完成后直接简短回复，宿主负责验证。旧 JSON 和控制文件见[兼容协议](API.md#会话结果协议)。

## 发布和停用脚本

```sh
baton script list report
baton script put report total --file ./total.sh --goal '计算合计' --timeout 30
baton script get report total
baton script put report total --file - --version 1 --repair < ./total-v2.sh
baton script versions report total
baton script version report total 1
baton script put report prepare --goal '整理项目内的报价表' --retry-safe
baton script put report check --path artifacts/test.sh
baton script disable report check --version 1
```

| 发布方式 | 服务端收到的内容 |
|---|---|
| `--file FILE` 或 `--file -` | 直接发布本地脚本，可同时给出目标和项目路径。后端拒绝空脚本并执行 `bash -n` 语法检查。 |
| 无文件，提供 `--goal TEXT` | 发送目标，首次触发时由 Agent 编写脚本。 |
| 无文件和目标 | 从项目已有路径发布。`--path` 默认是 `artifacts/<name>.sh`。 |

`--version N` 在发布时填写 `expected_version`，新建默认 0。更新和停用前用 `script get` 核对当前 `version`。有目标时默认开启自动修复，`--repair=false` 可关闭，`--repair` 可显式开启。仅在重复执行确实安全时传 `--retry-safe`。它设置服务端的 `retry_safe` 字段，不会让客户端重发。发布时的 `--timeout 30` 设置脚本执行时限为 30 秒。省略该参数时默认 1800 秒（30 分钟）。实际执行同时受守护进程单轮时限限制，默认 2 小时。

`script versions` 按从新到旧的顺序列出历史。要回退，先用 `script version` 读取旧版本的 `content`，核对内容，再用 `script put --file` 和**当前**版本号重新发布，显式填写需要保留的目标、路径、超时和修复策略。仅含开发目标的版本还没有源码。停用会取消关联的定时器。

首次开发和修复均须通过语法检查和脚本的 `--self-test`。一般事件仍调用 Agent，显式带 `script_id` 的事件和定时器才使用脚本。已知非零退出后每个事件最多自动修复一次。未指定 `--retry-safe` 时，修复成功后仍要先核实副作用，再使用 `baton event retry`。详见[执行协议](API.md#bash-执行器)。

## 触发和等待

```sh
baton script run report total --key total-01 --data '{"date":"2099-01-01"}' --thread main --wait
baton script run report total --key total-02 --data @input.json --stdout > total.txt
printf '%s' '{"date":"2099-01-03"}' | baton script run report total --data -
baton event wait report ev-123 --timeout 120
```

以上等待示例供会话外使用。同项目串行执行，Agent 在本轮只能异步排队，`script run` 拒绝 `--wait` 和隐含等待的 `--stdout`。也不要用 `event wait` 等待本轮之后才能执行的事件。

每次 `script run` 提交一次 `script.run` 事件。来源固定为 `ao`，兼容旧版去重键。会话内同项目默认沿用当前线程，其他情况默认 `main`。`--data` 必须是 JSON 对象，默认为 `{}`，Bash 从标准输入读取它。省略 `--key` 会自动生成新的 `source_event_id`。同一业务请求可指定固定键去重，重复使用时应保持请求内容一致。

默认只输出受理回执。`--wait` 从回执读取 `event_id`，立即查询事件，之后约每 0.5 秒轮询一次。`--stdout` 隐含等待，成功时仅写出运行顶层的 `stdout` 字符串，不追加换行。若标准输出超过 64 KiB 或标准错误超过 16 KiB，后端会标记 `truncated`，此时 `--stdout` 以非零状态退出，避免下游误用不完整数据。大结果可保存为项目文件。`event wait` 复用相同的等待流程，只发送 GET，也可加 `--stdout`。

| 事件状态 | 客户端行为 |
|---|---|
| `pending`、`claimed` | 继续查询事件。 |
| `consumed` | 用 `last_run_id` 获取运行。成功时输出完整运行 JSON 或原始标准输出。运行失败或 `exit_code` 非零时报告错误。 |
| `failed`、`suppressed`、`waiting_human` | 停止等待并以非零退出。诊断包含事件 ID、状态以及可用的运行 ID 和错误说明。等待人工时用 `question list` 查问题。 |

等待默认限时 600 秒（10 分钟），可用 `--timeout SECONDS` 指定正整数秒数。超时只结束本地等待，服务端任务可能仍在运行。用 `baton event wait PROJECT EVENT_ID` 继续查询。若没有收到有效回执，先用 `baton event list PROJECT` 核对。

## 事件、线程与问答

```sh
baton event list report
baton event send report '{"source":"ao","source_event_id":"msg-1","thread_id":"main","type":"user.message","payload":{"text":"请核对汇总口径"}}'
baton event get report ev-123
baton thread get report main
```

### 立即提问

在活动会话中用 `baton question ask [PROJECT] [--thread NAME] [--run ID]`，项目、线程和运行默认来自宿主。以下是三种独立用法，每轮只选一种。

```sh
baton question ask --title '交付日期是哪天？'
baton question ask --title '需要哪些格式？' --multiple --option CSV --option Markdown
baton question ask --file card.json --content-file notes.txt --attachment inputs/quotes.csv
```

`--title` 不带选项为文本题。重复 `--option` 提供 2–6 个不同选项，默认单选，题目 ID 为 `answer`，选项依次为 `choice-1`、`choice-2` 等。`--content` 和 `--content-file` 二选一。可重复 `--attachment` 引用项目文件，服务会绑定相应版本。

`--file` 代替标题和选项，读取 1–10 题的问题卡。省略题型时 CLI 对带选项的题使用 `single`，没有选项时用 `text`，默认必答。下例的 `work_ref` 指向可供下轮接续的工作记录，可先写入进度。完整字段见[问题接口](API.md#即时提问)。

```json
{
  "context": "请确认日报口径",
  "resume": {"work_ref":"work/report.md","step":"汇总"},
  "questions": [
    {"id":"basis","type":"single","title":"是否含运费？","options":[{"id":"all","label":"含运费"},{"id":"goods","label":"仅货款"}]},
    {"id":"date","type":"text","title":"哪天交付？"}
  ]
}
```

会话内提问默认以运行 ID 为键，成功后立即退出，不等待也不代选。会话外可在无活动运行时单独建卡。为同一业务请求指定稳定的 `--key`，否则每次生成新键。以下示例由用户在另一终端执行，先从返回卡片核实问题 ID 和选项。答复可能触发真实 CLI。

```sh
baton question ask report --thread main --key period-1 --title '汇总周期？' --option '周' --option '月'
baton question list report --state open
baton question get report q-1
baton question answer report q-1 --select choice-2
baton question get report q-1
```

单题简写会先查询实际版本与题目 ID。文本题用 `baton question answer report q-2 --text '周五'`，多选可重复 `--select`。多题卡提交完整 JSON，按真实 ID 和版本填写。用户也可以关闭不再需要的问题。

```sh
baton question answer report q-3 '{"question_id":"q-3","question_rev":1,"answers":[{"id":"basis","selected":["goods"]},{"id":"date","text":"周五"}]}'
baton question dismiss report q-4 --reason '需求已取消'
```

`question get` 返回原卡和已提交的 `reply`。普通消息不能回答卡片。答复生成同线程的 `question.answered`，新会话用 `event.payload.answers` 对照原选项继续，分段工作沿用原工作 ID。脚本恢复原事件，从 `script.answer` 取答复。重复相同答复返回原 `answer_id`。过期、版本失效或冲突时重新核对卡片。

## 文件、记忆与运行草稿

```sh
baton file list report
baton file get report goal.md
baton project status report
baton file put report inputs/quotes.csv --file ./quotes.csv --revision 7
baton memory get report note.md
baton memory patch report note.md @patch.json
baton memory delete report note.md --revision 9
baton run list report
baton run get report run-1
baton run draft report run-1 artifacts/report.md
```

文件写入的 `--revision` 来自项目状态，发送 `expected_revision` 和 `content`。`file get` 返回 API 的 JSON。记忆键对应 `memory/` 下的文件名，`patch` 原样传送完整 PATCH 正文，删除使用 `expected_revision` 并保留归档历史。`run draft` 只读查看失败运行留下的草稿。脚本运行详情中的 `stdout`、`stderr`、`exit_code` 在顶层。

核实外部效果后，由操作者用 `baton event retry report ev-123` 重试原事件。后端将有效草稿放入新会话，查看 `context` 的 `recovery.restored` 和 `recovery.skipped`，不要覆盖后续人工编辑或恢复已删文件。详见[草稿恢复条件](API.md#检查点失败后恢复)。

## 定时器

```sh
baton timer list report
baton timer add report morning --script total --daily 09:30
baton timer add report once --script total --at 2099-01-01T00:00:00Z
baton timer add report hourly --script total --at 2099-01-01T00:00:00Z --every 3600
baton timer add report review --thread main --instruction '核对答复' --daily 17:00
baton timer replace report morning @schedule.json
baton timer cancel report morning --version 2
```

`--daily HH:MM` 使用项目时区。`--at` 使用 RFC3339，可附加至少 60 秒的 `--every`。两种安排互斥。同项目会话默认沿用本轮线程，其他情况默认 `main`。有脚本时指令默认为脚本名，可用 `--instruction` 覆盖。普通定时器必须提供指令。替换时提交含原版本的完整安排，取消时带当前版本。

## 长程工作、出站消息与操作核实

```sh
baton work create report '{"work_id":"summary","thread_id":"main","goal":"整理报告","output":"artifacts/report.md","must_contain":"汇总","max_steps":4}'
baton work dispatch report --goal '整理报告' --output artifacts/report.md --contains '汇总' --steps 4
baton work list report
baton work cancel report summary
baton outbox list report
baton operation list report
```

`work dispatch [PROJECT] --goal TEXT --output artifacts/xxx.md --contains TEXT [--steps 4] [--id ID] [--thread NAME]` 在当前项目、当前线程创建异步任务，由项目当前开发配置执行，不在同项目阻塞等待。旧分段任务可用它派工，并在回执中报告任务 ID 和交付路径。

`outbox list` 查看项目通知以及非 Chat 的问题和提醒，`local/` 回执只说明进入项目动态。经授权且宿主已配置 HTTP 连接器时，普通或分段会话可用 `baton operation execute report-v1 '{"report":"daily"}'`。参数须为双方约定的 JSON 对象。同项目、同线程以业务键去重，复用键时参数也须一致。该操作立即执行，不随本轮材料提交失败而撤销。

用 `baton health` 的 `long_work` 字段确认宿主已开启长程工作，`max_steps` 范围为 1–100。已隔离的事件可能已经产生外部效果。先按 `run_id` 核对运行和外部系统。仅在确认外部操作成功后提交真实回执，确认可以安全重试后再手动重试原事件。

```sh
baton operation reconcile report op-1 --receipt '实际外部结果编号'
baton event retry report ev-123
```

## 快照迁移

先协调上游停发，等待运行和外部请求结束，再暂停源项目。暂停会中断活动执行，仍允许事件与答复入库。只导入可信来源的快照，目标实例不能有同名项目。

```sh
baton project pause report
baton project export report > report.zip
baton --api http://127.0.0.1:8788/api project import report.zip
```

导出成功后再导入。`project import -` 可从标准输入读取 ZIP。直通方式等价于 `baton api POST /projects/report/export > report.zip` 和在目标地址执行 `baton api POST /imports @report.zip` 或 `baton api POST /imports - < report.zip`。客户端按二进制传输，导入使用 `application/zip`。

目标宿主需另备匹配的 `baton`、执行器与登录、Bash 和依赖、连接器与密钥，并按需开启 `-long-work`。确认旧实例已停用、外部入站与工具已重新配置后，显式确认并接管冻结副本。

```sh
baton --api http://127.0.0.1:8788/api project activate report --source-stopped
```


## 选择执行配置

`baton agents` 列出可用底座。用 `baton profile list PROJECT` 查看名称和项目版本，`profile inspect` 预检。下面的数字仅为示例，请先核对项目的 `revision` 和任务的 `config_version`。

```sh
baton profile tune report dev --revision 7 --agent codebuddy --model deepseek-v4.1-flash --effort max
baton chat send report --thread release --agent codex --model gpt-6.3-astra --effort max --text '检查交付情况'
baton chat resume report release --text '继续'
baton work dispatch report --id review-1 --profile dev --goal '审查交付物' --output artifacts/review.md --contains '结论'
baton work list report
baton work tune report review-1 --config-version 0 --agent claude --effort high
baton work tune report review-1 --config-version 1 --inherit
```

`profile tune` 调整并启用项目配置，保留其余绑定。Chat 和派工支持 `--profile`、`--agent`、`--model`、`--effort`。恢复会话时默认沿用已有选择，改底座或 Profile 会重置旧覆盖，单独改模型会清除之前的显式强度，`--agent default` 恢复跟随项目。单独任务的调整在下轮领取时生效，不会打断正在执行的进程。

## 会话配置

在仪表盘选择环境变量，管理当前项目的环境变量。用 `baton env list PROJECT` 获取项目键名和版本，`baton profile inspect PROJECT` 查看有效键名。单项调整用 `baton env set PROJECT STAGE staging` 或 `baton env unset PROJECT STAGE`。值以横线开头时，在值前用 `--` 结束选项，例如 `baton env set PROJECT LABEL -- --help`。每个配置选项只传一次。完整步骤见[项目环境变量](RUNTIME.md#在终端管理项目环境变量)。

仅在可信的本机终端显式运行 `baton env reveal PROJECT --show-values` 才能读出项目保存的键值。不要把输出写到共享日志。用 `baton env replace PROJECT - --revision N` 从标准输入读取完整 JSON 对象，N 是读取时的项目版本。该命令将删除遗漏的键，只调整一项时应使用 set 或 unset。

`baton env`、`baton profile`、`baton skill` 和 `baton mcp` 的项目参数紧跟子命令。添加或切换后用 `baton profile inspect PROJECT` 预检。详见[会话配置](RUNTIME.md)。

## 异步跟进

用 `wakeup create` 安排跟进，用 `task wait` 等待指定结果。详见[用法与状态](WAKEUP.md)。

## Agent 自主管理订阅

[持续规则、文件变化、Signal 与 Webhook、检查脚本及回执](SUBSCRIPTIONS.md)。

## 项目摘要、故障恢复与可选验收

使用 `baton project overview PROJECT` 或会话内的 `baton context --project` 查看进度。`task add` 和 `task update` 可指定 `--verify SCRIPT`。排空命令和安全升级的限制见[稳定运行指南](STABILITY.md)。
