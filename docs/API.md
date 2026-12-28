# Baton HTTP 接口

单入口的基础地址为 `http://127.0.0.1:8787/api`。启用 `-local-agent-data` 后，`/api` 服务于演示项目，`baton` 与 Bubble Tea TUI 默认使用本机真实入口 `http://127.0.0.1:8787/cli/api`。后端仅提供 API，根路径和静态文件路径返回 404。旧参数 `-web=` 仍可传入，任何值均忽略。

请求和响应默认使用 JSON。成功一般返回 200，参数错误为 400，找不到对象为 404，重复键异文、冻结或版本冲突为 409。不同业务项目互相隔离。默认入口只在可信的本机使用。

## 运行日志

- `GET /projects/{id}/logs` 查询指定项目的状态历史。能力标识为 `health.logs`。
- `GET /logs` 查询当前数据根目录的守护进程和 HTTP 请求记录。能力标识为 `health.system_logs`。可用响应头 `X-Request-ID` 的值查 `request_id`。
- 两个接口限本机访问。精确筛选可组合 `level`（`info`、`warn`、`error`）、`kind`、`action`、`state`、`reason`、`event_type`、`project_id`、`object_id`、`thread_id`、`event_id`、`run_id`、`task_id`、`wakeup_id`、`receipt_id`、`question_id`、`script_id`、`timer_id`、`work_id`、`request_id`。时间下界 `since` 使用 RFC 3339。每页 `limit` 取 1 到 500，默认 100。未知或非法参数返回 400。
- `after` 与 `before` 互斥，均排除指定序号。省略 `after` 取最新一页，指定时向后取下一页。无论方向，`items` 按 `seq` 升序，`more` 表示当前方向还有匹配记录。向后取用 `next`，向前取用当前页首项的 `seq`。无匹配时 `items=[]`。全库留存边界为 `oldest` 和 `latest`。两类日志最多保留 30 天，JSON 容量上限为每个项目 1 GiB、每个数据根目录的系统日志 5 GiB。使用 `after` 续查时，`gap=true` 表示有记录已淘汰，空页也按返回的 `next` 继续。
- 示例 `GET /projects/report/logs?task_id=build&after=0&limit=50`。记录至少包含 `seq`、`at`、`level`、`kind`、`action`，按对象补充状态变化、关联 ID、原因码、执行和耗时等字段。详见[运行日志示例与留存范围](CLI.md#查运行日志)。

## 项目任务

`GET /projects` 和 `GET /projects/{id}/status` 保持 `pending` 表示待处理事件。`pending_tasks` 统计尚未开始的待办任务（包含等待前置任务或退避的任务），排除本轮已分配的任务。`blocked_tasks` 单独统计阻塞。新增字段为零时省略。仪表盘的待处理数为两个待处理队列之和。只看当前可领取项用 `GET /tasks?ready=true`。

真实执行器启用 `-long-work` 时 `GET /health` 返回 `tasks=true`。下表路径相对 `/projects/{id}`。成功返回 200 和任务对象，列表返回数组。未启用时不注册任务路由。

| 请求 | 语义 |
| --- | --- |
| `GET /tasks`、`GET /tasks?ready=true` | 全部任务或按调度顺序排列的可执行任务 |
| `POST /tasks` | 创建，例如 `{"task_id":"review","title":"核对","thread_id":"main","description":"检查明细","acceptance":"金额一致","priority":50,"depends_on":["parse"]}` |
| `GET /tasks/{task}` | 查看定义、状态和当前版本 |
| `PATCH /tasks/{task}` | 按版本更新未开始或阻塞任务，例如 `{"version":1,"priority":80,"depends_on":[]}` |
| `POST /tasks/claim` | `{"run_id":"run-..."}` 领取本轮候选，`task_id` 可选且须匹配。相同活动运行重复领取返回同一任务 |
| `POST /tasks/{task}/complete` | `{"run_id":"run-...","result":"验证通过"}` 提交材料和完成状态。结果可省略 |
| `POST /tasks/{task}/release` | `{"run_id":"run-..."}` 提交材料并交还 |
| `POST /tasks/{task}/{action}` | 人工 `complete`、`block`、`reopen` 或 `cancel`，正文 `{"version":3}`。人工完成允许带 `result` |

任务记录以 `task_id` 为键。版本从 1 起，每次变更递增。运行租约以 `run_id` 为准，`attempts` 累计调度次数，`misses` 统计连续未完成次数。等待人工时带 `question_id`，重试最早时刻 `ready_ms` 为 Unix 毫秒。状态有 `todo`、`running`、`waiting`、`blocked`、`done`、`cancelled`。`task.pick` 由宿主生成。`turn.json` 的 `task` 是本次候选快照，领取后读 `context` 获取当前状态。

每个项目同时运行一个会话。`complete`、`release` 与本轮受管材料在同一事务中生效。重复提交相同运行和参数返回原回执。过期运行不能修改新状态。`question ask` 使用既有问题接口。人工答复恢复原任务，调度器不会再为答复另起一轮普通消息。未完成按 1 秒、2 秒退避，第三次阻塞。外部操作结果未知时需先核实再重开。完整项目快照包含任务，恢复时重新校验依赖和关联记录。绑定仓库与宿主凭据单独迁移。

## 本机目录绑定

仅真实执行器入口提供此功能，`GET /health` 返回 `workspaces: true`。以下路径均相对所选 API。目录参数需要服务主机上的绝对目录。客户端仅向回环服务自动发送本地路径。绑定保存在本机数据库，不随项目快照迁移。

| 请求 | 行为 |
| --- | --- |
| `GET /workspace?path=...` | 查找当前目录或最近的已绑定父目录，无匹配返回 `{}` |
| `POST /workspace` | 创建并绑定，正文 `{"path":"/path/to/repo","project_id":"demo","title":"Demo"}`，后两字段可省略。同路径同项目幂等 |
| `GET /projects/{id}/workspace` | 读取绑定，未绑定时 path 为空字符串 |
| `PUT /projects/{id}/workspace` | 显式绑定已有项目，正文 `{"path":"/path/to/repo"}` |
| `DELETE /projects/{id}/workspace` | 解除绑定，保留目录和项目 |

成功响应包含 `project_id` 和 `path`。修改绑定需要项目空闲且未冻结。服务的启停独立于 HTTP，通过本机用户服务管理。

## 选择会话执行器

单独运行真实 CLI 时使用 `/api`，同时提供局域网演示时使用本机 `/cli/api`。下例用于双入口，执行最后一个请求会使用真实 CLI 额度。

```sh
base=http://127.0.0.1:8787/cli/api
curl -fsS "$base/agents"
curl -fsS "$base/projects" -H 'Content-Type: application/json' \
  -d '{"project_id":"report","title":"报告","goal":"按确认的口径撰写报告","agent":"codex"}'
p="$base/projects/report"
curl -fsS -X PUT "$p/agent" -H 'Content-Type: application/json' -d '{"agent":"claude"}'
curl -fsS "$p/events" -H 'Content-Type: application/json' \
  -d '{"source":"client","source_event_id":"report-1","thread_id":"main","type":"user.message","payload":{"text":"请先问我按周还是按月汇总，在收到答复前不要代选。"}}'
```

- `GET /agents` 返回程序名、`available` 和可选的模型配置。每次请求及每次启动会话都重新检查宿主的可执行文件。`available` 仅表示找到可执行程序，认证和剩余额度需另查。Codex 可在宿主设置 `ALWAYSON_CODEX_MODEL`、`ALWAYSON_CODEX_EFFORT=max`，实际调用带 `--model`、`--effort`，运行记录保留配置。
- 当 `GET /health` 的 `discovery` 为真时，可调用以下实时接口。可选查询参数 `?provider=codex` 限定一个已支持的底座。返回数组，含宿主默认值、`checked_at`、`status` 和成功时的 `source`。未知底座返回 400。单个探测失败不影响其余结果，`missing` 表示程序缺失，`timeout` 表示超时，`unavailable` 表示未取得有效数据，`unsupported` 表示无此接口。
- `GET /agents/models` 并行读取已安装底座，或只读取指定底座。`models[].id` 可用于执行。模型的 `efforts` 是模型级选项，空数组表示无可选强度，`null` 才使用底座的 `efforts`。不要用宿主默认字段 `model`、`effort` 推断支持范围。
- `GET /agents/quota` 默认仅查询 Codex 和 agy。`quotas[]` 包含 `group`、`window`（`5h` 或 `weekly`）、`remaining_percent`（0 到 100）及可选的 RFC3339 时间 `resets_at`。只返回真实窗口，`partial` 表示部分窗口未上报。不返回账户详情。两类请求都不使用持久缓存，探测上限 20 秒，可取消。
- 支持 `codex`、`claude`、`qodercli`、`codebuddy`、`agy`。创建时省略 `agent` 会沿用宿主默认值。显式选择会持久化到项目，执行中切换返回 409，不支持的名称返回 400，程序缺失返回 503。
- `GET /runs` 记录执行器 `agent`、是否进入外部执行阶段 `external`。启动时先记宿主配置的 `model`，未指定时用执行器名。CLI 返回实际模型时优先采用返回值。成功、失败和暂停中断都会尽量保留已解析的 `session_id` 与用量。
- `usage_reported=true` 表示收到用量，此时省略 `tokens` 代表明确的零。两者都缺失表示未知。旧记录中的正数仍有效，过去缺失的回执无法补填。CLI 数据仅用于追踪，不作账单。
- 已进入外部执行阶段的事件在异常退出、暂停、超时或崩溃后不会自动重放。核实 CLI 原生工具已产生的外部效果后，再用 `POST /events/{id}/retry` 手动重试。只有通过宿主连接器的写入有可核对的操作回执。

## 人工调整执行配置

`GET /health` 中的 `execution_settings` 表示支持以下接口。项目路径以 `/projects/{id}` 开始。

- `GET /runtime/executions` 返回 `revision`、`active`、项目当前执行器 `agent` 和具名配置 `items`。各项只包含底座、模型、强度，不返回变量或工具参数。
- `POST /runtime` 可传 `{"op":"profile.tune","name":"dev","revision":7,"value":{"provider":"codebuddy","model":"deepseek-v4.1-flash","effort":"max"}}`。在同一事务中更新这三个字段并激活，省略模型或强度时恢复默认值。既有环境、技能、MCP 和指令不变。新名称会创建配置。运行中、版本冲突或冻结时拒绝写入。
- `POST /chat` 与 `POST /work` 可附加 `execution` 对象。四个可选字段依次是 `profile`、`provider`、`model`、`effort`。指定 Profile 使用它的绑定，否则继承项目配置。更换底座使用新底座自己的默认值，模型与强度的显式覆盖最后生效。原有 Chat 顶层 `agent` 兼容，勿与 `execution.provider` 冲突。会话摘要将底座选择保存在 `chat_agent`，其他覆盖保存在 `execution`，与实际运行记录分开。相同幂等键不能用于两套配置。
- `PUT /work/{key}/execution` 接收 `{"config_version":0,"execution":{"profile":"review"}}`，对象整体替换，传空对象恢复继承。版本从 0 开始，成功加一，过期版本返回 409。支持 ready、waiting_human 和 failed，失败任务仍需按原流程重试。运行中修改只影响后续领取的轮次。任务进度、验收、原派工幂等身份保持不变。
- Qoder CLI 通过 `--reasoning-effort` 传参，其他适配器使用 `--effort`。Baton 校验参数形状和支持的强度。模型是否授权及该模型能否使用某一强度以底座实际执行为准。

## Chat 会话

当 `GET /health` 中 `chat_sessions` 为真，以下只读接口可用。

| 路径 | 返回值 |
| --- | --- |
| `GET /chat/sessions` | 全部项目中的会话，最近的在前 |
| `GET /projects/{id}/chat/sessions` | 该项目的会话数组 |
| `GET /projects/{id}/chat/sessions/{thread}` | 单条摘要，找不到时返回 404 |

会话以 `project_id` 和 `thread_id` 共同标识。摘要包含标题、Chat 消息轮次 `turns`、`state`、最近会话事件时间 `updated_at`、恢复时选择的 `chat_agent`。最近一次管理 Agent 执行提供 `agent`、`model`、`effort`、`run_id` 和可选的原生 `session_id`。开发任务和 Bash 回执不会改写管理 Agent 的记录。

打开会话读取原有 `GET /projects/{id}/threads/{thread}`。继续时向原 `POST /projects/{id}/chat` 传同一 `thread_id`、选定的 `agent` 和新消息的幂等键。打开和搜索不入队。已有 `chat` 线程自动纳入会话列表。

### 浏览器 Chat 的本机入口

独立的 `baton-chat` 为 React 单页提供同源接口。默认地址为 `http://127.0.0.1:8790`，根页面可用 `/?project=p&session=review` 打开。只代理 Chat 所需的项目、会话、问题答复、图片与产物路由。可从其他网站点击链接在浏览器顶层打开首页。此例外只适用于带有浏览器导航标记的 GET /，不适用于 iframe、静态资源或 API。请求必须使用实际监听地址，POST 需携带同源 Origin。原有守护进程的 API 和数据库结构保持不变。

以下两个接口仅由网页服务提供。图片沿用守护进程的 `images` 接口。

- `POST /api/projects/{id}/attachments?name=notes.txt` 接收文件原始字节，最多 8 MiB。返回 `id`、`name`、`bytes`、`encoding`、`paths`。小型 UTF-8 文本按原文存入项目 `inputs/`，二进制或大文件按顺序存为 Base64 分片。消息末尾附带文件描述和读取方式。写入时使用 `PUT /file?if_idle=1&path=…`，在同一事务中核对项目空闲和版本。旧版守护进程只支持网页服务写入前的状态预检。忙碌或项目版本冲突返回 409，可按原文件重试。文件按项目、名称和内容去重。
- `GET /api/projects/{id}/attachments?id=…&name=notes.txt` 校验项目、原名、顺序、长度和 SHA-256 后返回下载。网页通过 `GET /api/projects/{id}/file?path=artifacts/…` 预览受管产物，不能用该代理读取任意本机文件。

## Agent First Chat

`GET /health` 返回 `chat` 能力。使用真实 CLI 入口的项目，向 `POST /projects/{id}/chat` 提交以下 JSON。

```json
{"thread_id":"chat","key":"quote-1","text":"请派开发任务整理本周报价","agent":"codex"}
```

- 发送图片需要 `GET /health` 返回 `images: true`。以原始文件字节为请求体调用 `POST /projects/{id}/images?name=sample.png`。文件名仅限 URL 编码的基本名。按内容验证 PNG、JPEG、GIF 或 WebP，单张最多 8 MiB、2000 万像素。同项目重复上传相同内容返回首次元数据。上传不增加文本修订号，冻结时禁止写入。
- 返回 `id`（64 位小写十六进制 SHA-256）、`name`、`mime`、`bytes`、`width`、`height` 和 `path`。将 ID 按顺序放入 Chat 的 `images` 数组，最多 4 个。重复 ID 只保留第一次。图片与事件分步提交，撤销未发出的消息不会删除已经上传的项目图片。查询历史时，事件的 `images` 为完整元数据数组。通用事件接口禁止自行填入图片。
- `text` 和 `images` 至少提供一项有效内容。线程默认 `chat`。用 `key` 或 HTTP 的 `Idempotency-Key` 标识一次请求，原样重试取得相同事件，换 Agent 或内容须使用新键。
- `agent` 可省略，默认跟随项目配置。切换到其他执行器时使用宿主为该执行器配置的模型和推理强度，保留项目环境、工作指令、技能和 MCP。项目开发配置保持不变。
- 成功返回 HTTP 200 和事件回执，包含 `event_id`、`type=user.message`、`source=chat`、`payload.text` 和 `chat_agent`（所选执行器或 `default`）。通用事件接口禁止写入 `chat_agent`。
- 管理会话的 `context` 与 `.alwayson/turn.json` 提供 `management`。其中 developer 是项目开发执行器，long_work 表示长程能力，recent_tasks 是最近的 8 项数据库任务，recent_work 包含项目最近创建的 8 项任务，目标最多显示 160 个字符。完整信息用工作列表核对。
- 用 `GET /projects/{id}/threads/{thread}` 读取对话。Chat 提问的人工答复由原执行器继续处理。新任务通过任务 API 派发。旧分段派工复用 `POST /projects/{id}/work`，任务交付时回执进入任务线程。

## 会话工具接口

`batond` 将实际监听的完整 API 地址注入 `BATON_API`，保留 `AO_API`。会话优先用 `"$BATON_CLI_PATH"` 调用[命令行工具](CLI.md#agent-会话工具)。以下路径除 `/skill` 外均相对 `/projects/{project_id}`，使用同一个 API 入口。

| 请求 | CLI | 返回值 |
|---|---|---|
| `GET /skill`（宿主级） | `baton skill show` | UTF-8 Markdown，与会话中的 Baton Skill 一致 |
| `GET /context?thread=main&run_id=run-1` | `baton context` | 本轮输入快照 |
| `POST /questions` | `baton question ask` | 完整问题卡，有运行 ID 时立即提交本轮 |
| `GET /questions/{qid}` | `baton question get` | 原卡、状态及可选答复 `reply` |
| `POST /runs/{run}/actions` | 提交回复、静默、提问或检查点 | 运行记录，含 `action_hash`，提问时含 `question_id` |
| `POST /runs/{run}/operations` | `baton operation execute` | 连接器回执，如 `{"receipt":"ref-42"}` |

`GET /context` 的两个参数均可省略。无 `run_id` 时组装指定线程的项目上下文，默认 `main`，不领取任务。提供 `run_id` 时要求活动会话，指定的线程必须匹配，否则返回 409。结果与本轮 `.alwayson/turn.json` 对应，包括当前 `event`、倒序线程历史、问题、消息、操作、`files` 和按需提供的 `work`、`script`、`recovery`。内联 `context` 预算为 64,000 字节，大文件从目录读取。后续临时编辑不会实时写回快照。

### 即时提问

`POST /questions` 的请求体直接包含卡片字段。示例中的运行 ID 换成当前值。独立客户端在项目没有活动运行时可去掉 `run_id` 并传稳定的 `key`。

```json
{
  "run_id": "run-1",
  "thread_id": "main",
  "key": "period-1",
  "context": "请确认汇总周期",
  "questions": [{
    "id": "period", "type": "single", "required": true, "title": "按什么周期汇总？",
    "options": [{"id":"week","label":"周"},{"id":"month","label":"月"}]
  }],
  "resume": {"work_ref":"work/period.md","step":"汇总"}
}
```

- 缺省键依次取 `Idempotency-Key` 头、运行 ID。独立请求必须有键，线程默认为 `main`。独立提问在同一线程同键同卡时返回已有记录。同一运行重复提交相同动作会返回已有回执。跨运行复用已有问题键或提交不同内容返回 409。活动会话新建问题须带 `run_id`。
- `context` 默认取首题标题。`resume.work_ref` 默认为生成的 `work/ask-*.json`，缺文件时写入问题内容，已有进度保留。`resume.step` 默认 `continue`。可用 `attachments` 传项目路径数组，`remind_at` 和 `expires_at` 使用 RFC3339。
- 每卡 1–10 题，ID 不重复。HTTP 请求要写明 `type`，必答题加 `"required":true`。`text` 不带选项，`single` 或 `multiple` 各需 2–6 个选项，选项 ID 和标签分别唯一。可用 `"allow_other":false` 禁用自填，`recommended` 仅作提示。
- 提交时保存问题、恢复材料及内部通知，返回 `question_id`、`question_rev`、`request`、`refs` 和状态。会话中的提问立即提交，CLI 收到成功回执后应退出。用户用[答复接口](#提问与恢复)提交决定。

### 一次提交

`POST /runs/{run}/actions` 接受下列一种正文。可另带匹配的 `thread_id`。此处的 `ask` 要把完整卡片放在 `request`，必须提供 `key`、`context`、`questions` 和 `resume`，本接口不会补齐这些字段。

| 命令或场景 | JSON 正文 |
|---|---|
| `baton message send` | `{"action":"send","message":"已核价"}` |
| `baton run silent` | `{"action":"silent"}` |
| `baton work checkpoint` | `{"action":"checkpoint","summary":"已核货款"}` |
| `baton work complete` | `{"action":"complete","summary":"已核总价"}` |
| 完整提问 | `{"action":"ask","request":{"key":"date-1","context":"交付","questions":[{"id":"date","type":"text","title":"哪天交付？","required":true}],"resume":{"work_ref":"work/date.md","step":"继续"}}}` |

普通任务允许发送、静默或提问。旧分段工作也允许发送或静默收尾，只有本轮新交付的文件满足验收条件才会隐式完成。显式进度、申请完成和提问保持兼容。脚本开发和修复只能用提问中断，先问再改入口，交付时直接简短回复。验收状态另查 `GET /work`。

服务从绑定的临时目录收集材料，检查执行权、项目版本和动作，再一并提交。仅接受四个受管目录下的一级普通文件，每轮至多 32 份改动，含自动新增的恢复文件。拒绝删除、软硬链接、嵌套目录及修改 `AGENTS.md`、`goal.md`。路径与大小见[路由索引](#路由索引)。材料校验失败时可在仍活动的会话内修正。回执不确定时先查 `GET /runs/{run}`。

同一运行只提交一次。相同动作请求即使重启后也能读取已保存的回执，换内容返回 409。成功后立即退出，迟到的 CLI 回复或错误只可补充运行元数据，不会再提交材料或消息。

### 外部连接器

普通和分段会话可在收尾前向 `POST /runs/{run}/operations` 提交 `{"key":"report-v1","args":{"report":"daily"}}`。调用立即生效，不结束会话，不随材料回滚。脚本会话禁用。仅在获授权且独立宿主已配置 `ALWAYSON_TOOL_URL` 时使用，`ALWAYSON_TOOL_KEY` 可提供 Bearer 凭据。双入口的本机 `/cli/api` 不装配此连接器。

宿主向连接器 POST 操作记录，用项目、线程和业务键生成稳定的 `operation_id`，同时作为 `Idempotency-Key`。对端应去重并返回非空成功回执。同键同参数复用成功回执，参数不同返回 409。结果未知须在外部核实后再登记回执，勿改键重发。原生 Shell 和网络操作没有这套回执。

## 会话结果协议

新会话优先用上面的 CLI 工具。普通最终文本进入 Outbox。兼容旧客户端时，可写 `.alwayson/result.json` 或以整个最终回复返回单个 JSON 对象。文件优先，顶层保留字段仍为 `alwayson`，勿与收尾命令混用。

| 动作 | 示例 |
|---|---|
| 询问 | `{"alwayson":"ask_user","question":"按哪种口径？","options":["含运费","只计货款"]}` |
| 发送并登记一次跟进 | `{"alwayson":"send","message":"已安排","timers":[{"key":"review","due_at":"2099-01-01T00:00:00Z","instruction":"核实答复"}]}` |
| 静默取消跟进 | `{"alwayson":"silent","cancel_timers":[{"key":"review","version":1}]}` |
| 分段检查点 | `{"alwayson":"checkpoint","summary":"已整理第一批材料","done":false}` |
| 可选宿主连接器 | `{"alwayson":"silent","operations":[{"key":"report-v1","args":{"dry":true}}]}` |

简单提问省略 `options` 即为自由文本。完整多题用 `request`，结构见工作目录的 `.alwayson/ask.schema.json`。提问会结束会话，普通任务的答复生成 `question.answered` 事件并交给届时选中的 CLI。旧分段任务也接受正常退出。仅当本轮写入的交付物通过文件验收时可自动完成。每次会话都在新的临时目录运行，材料提交须通过项目版本、执行权、文件及动作检查。

分段任务还可把非空检查点摘要写入 `.alwayson/progress.txt`（继续）或 `.alwayson/done.txt`（申请完成）。两者与 `.alwayson/result.json` 互斥。控制文件冲突、空摘要或 JSON 不合法会拒绝本次提交，禁止回退到普通回复。申请完成仍须通过 `output` 和 `must_contain` 验收。

## 检查点失败后恢复

1. CLI 返回成功，受管材料完整通过校验，但控制文件或最终动作解析被拒时，失败运行的 `drafts` 列出改动路径，事件的 `draft_run_id` 指向草稿来源。草稿不会进入正式文件列表、其他线程或交付验收，工作版本与步数不变。出错的控制指令不会被带到下次会话。
2. 在 `GET /runs/{run}/draft?path=artifacts/cover.go` 查看单份草稿的 `file` 与 `content`。导出快照包含历史草稿和对应的不可变对象，迁移后仍可读取。请使用支持草稿的版本导入。
3. 核实外部操作后，手动重试原事件。新会话的 `.alwayson/turn.json` 含 `recovery.run_id`，以及非空时的 `restored` 和 `skipped` 路径列表。新运行用 `restored_from` 标出来源。后端跳过草稿基础版本之后又被编辑或删除的路径，剩余文件直接出现在新工作目录中。会话成功提交后才更新正式文件。
4. 进程中断、CLI 异常退出、缺少成功回执或材料校验失败时不会生成新的草稿。重试过程中再次出现这类故障，仍保留上次验证过的草稿。原生 CLI 的外部动作可能已经执行，后端不会自动重放。

## 离线示例项目与投递

```sh
base=http://127.0.0.1:8787/api
curl -sS "$base/health"
curl -sS "$base/projects" -H 'Content-Type: application/json' \
  -d '{"project_id":"quotes","title":"供应商报价","goal":"按用户确认的口径整理报价","timezone":"Asia/Shanghai"}'
p="$base/projects/quotes"
curl -sS "$p/events" -H 'Content-Type: application/json' \
  -d '{"thread_id":"t42","source_event_id":"m1","type":"demo.watch","payload":{}}'
curl -sS "$p/events" -H 'Content-Type: application/json' \
  -d '{"thread_id":"t42","source":"mail","source_event_id":"m2","type":"mail.received","payload":{"goods":8800,"shipping":350}}'
curl -sS "$p/questions"
```

`demo.watch` 和示例报价由离线演示器解释。接收回执只说明事件已入库。用 `GET /status` 或 `GET /runs` 查看异步执行结果。普通请求使用 `type=user.message` 和 `payload.text`。重复请求应保留同一个 `source` 和 `source_event_id`，也可用 `Idempotency-Key` 替代后者。内部计时、恢复和继续事件由服务产生。

## 提问与恢复

`GET /questions` 返回历史及未决卡。按 `state=open` 过滤。将实际的 `question_id` 和 `question_rev` 带入答复。示例使用上一步项目中的最新问题。

```sh
qid=$(curl -sS "$p/questions" | python3 -c 'import json,sys;print(json.load(sys.stdin)[0]["question_id"])')
curl -sS "$p/questions/$qid/answer" -H 'Content-Type: application/json' \
  -d "{\"question_id\":\"$qid\",\"question_rev\":1,\"answers\":[{\"id\":\"basis\",\"selected\":[\"goods\"]}]}"
curl -sS "$p/threads/t42"
curl -sS "$p/file?path=artifacts/comparison.csv"
```

普通问题答复后在原线程产生 `question.answered`，新会话按 `event.payload.answers` 和卡片中的选项 ID 继续。工作问题携带原 `work_id`。脚本问题的答复事件直接标为已消费，唤醒原脚本事件，实际答复从 `script.answer` 读取。等待期间不占用模型会话，可重启或切换执行器。

回答自带问题 ID 和版本作为去重依据。同一答复再次提交会返回原有的 `answer_id`。普通追问走 `/events`，不会自动填写问题。单选可用 `text` 替代选择，多选在允许补充时可同时传 `selected` 和 `text`。纯文本必须非空。关闭使用 `POST /questions/{id}/dismiss`，可带 `{"reason":"…"}`。卡片的 `remind_at`、`expires_at` 使用 RFC3339。问题绑定工作文件、目标和附件版本。引用变化会使未决卡变为 `superseded`，失效卡、旧版本或冲突答复返回 409。

## 路由索引

[会话工具接口](#会话工具接口)列出技能、上下文、即时提问、查卡、动作和连接器。下表其余路径相对 `/api/projects/{project_id}`。宿主另外提供 `GET /api/projects`、`POST /api/projects`、`GET /api/agents` 和 `GET /api/health`。健康检查返回 `ok`、默认 `agent`（兼容字段 `model`）、`agents`、`mode`、`bash`、`chat`、`images` 和 `long_work`。

| 方法和路径 | 说明 |
|---|---|
| `PUT /agent` | 持久化当前项目的执行器，正文 `{"agent":"qodercli"}` |
| `GET /status` | 项目版本、活动状态、待处理数、待答数、失败数、下次触发 |
| `GET /events`、`GET /runs`、`GET /outbox` | 各自最近 100 条，时间倒序 |
| `POST /events`、`POST /events/{id}/retry` | 接收事件或重试已隔离事件 |
| `POST /images?name=sample.png` | 上传单张二进制原图，返回元数据 |
| `GET /images` | 列出本项目图片元数据 |
| `GET /images/{image_id}` | 返回完整原图及实际 Content-Type |
| `POST /chat` | 向项目 Chat 线程发送消息，成功返回 `core.Entry` |
| `GET /events/{id}` | 读取事件状态和最后一次运行的 `last_run_id`，不受列表最近 100 条限制 |
| `GET /scripts`、`GET /scripts/{name}` | 脚本列表和当前配置，需要宿主开启 Bash |
| `PUT /scripts/{name}`、`DELETE /scripts/{name}?version=N` | 发布或更新脚本、按版本停用并取消其尚未触发的安排 |
| `GET /scripts/{name}/versions`、`GET /scripts/{name}/versions/{version}` | 历史配置、指定版本的 `script` 与 `content` |
| `GET /threads/{thread}`、`GET /runs/{id}` | 线程材料与指定运行，线程返回近期输入和输出 |
| `GET /runs/{run}/draft?path=artifacts/cover.go` | 只读查看指定运行的失败草稿，文件不存在时返回 404 |
| `GET /questions`、`POST /questions/{id}/answer`、`POST /questions/{id}/dismiss` | 列出、回答、关闭 |
| `GET /timers`、`POST /timers` | 按项目登记安排，计时器键在项目内唯一 |
| `PATCH /timers/{key}`、`DELETE /timers/{key}?version=1` | 替换传完整安排和原版本，取消提高版本并阻止旧实例投递 |
| `GET /files`、`GET /file?path=goal.md`、`PUT /file?path=goal.md` | 列表、读取、按版本写文件 |
| `GET /memories/{key}`、`PATCH /memories/{key}`、`DELETE /memories/{key}?expected_revision=2` | 读写 `memory/{key}`，删除保留已归档的历史版本 |
| `GET /operations`、`POST /operations/{id}/reconcile` | 外部操作和核实回执，正文 `{"receipt":"外部结果编号"}` |
| `POST /pause`、`POST /resume` | 暂停执行和投递，或恢复调度 |
| `POST /export`、`POST /activate` | 下载归档或接管冻结副本 |
| `GET /work`、`POST /work`、`DELETE /work/{work_id}` | 可选分段工作，查看、创建与取消 |

`GET /outbox` 返回内部消息、问题与提醒。默认 `delivered` 和 `local/{notification_id}` 表示已进入项目动态，不能据此认定已发邮件或外部聊天消息。

模型执行、定时扫描、出站投递可以独立推进。同一项目仍然串行执行模型。推理期间到期的定时器会先入队，待取得执行权后再调用模型。已过期的问题不再投递。出站渠道必须返回非空回执，否则记录为 `unknown`。

如果崩溃前发出的外部操作还在进行或结果未知，事件会在重新执行前被隔离。`POST /events/{id}/retry` 此时返回 409。通过 `GET /operations` 查找操作，用 `run_id` 与执行记录对应。在外部系统核实成功后，调用 `POST /operations/{op}/reconcile` 提交实际回执，再重试原事件。分段任务因事件隔离或耗尽重试次数而失败时，`GET /work` 会返回 `state=failed`、`failed_event_id` 和 `error`。成功重新入队后沿用原检查点和运行预算。

文件写入格式为 `{"expected_revision":1,"content":"正文"}`。版本来自项目 `/status`，单文件限制 2 MiB UTF-8。支持 `AGENTS.md`、`goal.md` 及 `inputs/`、`work/`、`memory/`、`artifacts/` 下的一级文件。标识和文件名使用 1–64 个英文字母、数字、下划线、短横线或点，首位不能是点。普通 JSON 请求最大 4 MiB。

新建定时器必填 `thread_id` 和 `key`。普通提醒还需 `instruction`，脚本安排默认以脚本名为指令。一次性安排加 `due_at`。周期安排使用 `due_at` 和 `every_seconds`（最少 60 秒），或使用 `daily` 如 `09:30` 按项目时区每天触发。离线错过多个周期时合并。`cancel_on` 可绑定同线程后续事件类型。旧 JSON 结果中的 `timers` 只允许将来的一次性跟进。会话中的 `baton timer add` 直接使用项目接口，可设周期。

## Bash 执行器

`GET /health` 的 `bash` 为真时可用。仅本机真实执行入口装配 Bash，离线演示入口不会运行脚本。执行环境与 Agent 同为特权模式。只使用可信项目及脚本，避免将敏感数据写入输出、材料、脚本或日志。临时目录不提供安全隔离。

### 注册与调用

以下路径相对项目。创建时 `expected_version` 默认为 0，更新须提交当前脚本版本和完整配置。版本和项目文件修订号独立。名称与路径受项目文件规则限制，入口为 `artifacts/` 下一层的 `.sh` 文件。默认路径是 `artifacts/{name}.sh`。

| 请求 | 效果 |
|---|---|
| `PUT /scripts/summary`，正文 `{"content":"set -eu\ncat\n","timeout_seconds":30}` | 通过 Bash 语法检查后将本地脚本和摘要一并登记 |
| `PUT /scripts/summary`，正文 `{"path":"artifacts/report.sh"}` | 采用已有的项目文件，经语法检查后绑定摘要 |
| `PUT /scripts/summary`，正文 `{"goal":"统计 inputs 下各文件的行数","auto_repair":true,"retry_safe":true}` | 保存开发目标，首次收到调用时才启动 Agent |
| `POST /events`，正文 `{"script_id":"summary","type":"script.run","thread_id":"main","source_event_id":"once","payload":{"count":3}}` | 按事件执行。相同来源和去重键重复投递只处理一次，换用不同脚本或载荷会冲突 |
| `POST /timers`，正文 `{"thread_id":"main","key":"daily","daily":"09:00","script_id":"summary"}` | 按项目时区触发脚本，支持既有的一次性和周期规则 |

事件和定时器仅在显式指定顶层 `script_id` 时转入脚本流程。普通事件继续交给项目选定的 Agent。可用 `GET /events/{id}` 轮询，`pending` 或 `claimed` 表示还在进行。遇到 `waiting_human` 时查 `GET /questions?state=open`，提交答复后原事件继续。相同脚本的后续调用排队，其他脚本照常运行。发生 `failed`、`suppressed` 或 `consumed` 后停止轮询。

### 运行与故障

- `build` 和 `repair` 会启动当前项目的 Agent。宿主要求交付单份脚本，执行 `bash -n`，再在单独的临时目录执行脚本的 `--self-test`。自测须在 10 秒内正常退出，只打印 `ALWAYSON_OK`。业务调用另开一次 `execute` 运行。开发、修复与执行沿用同一个事件 ID，分别记账。手动发布的脚本只做语法检查，不会在登记时试跑业务。
- `execute` 使用 Bash 直接运行发布版本，工作目录与 Agent 一样包含受管项目材料和 `.alwayson/turn.json`。标准输入为当前事件 `payload` 的单行 JSON。可读取 `BATON_EVENT_ID`、`BATON_PROJECT_ID`、`BATON_SCRIPT_ID`、`BATON_THREAD_ID` 及其 `AO_*` 兼容名。Bash 执行阶段不提供 Agent 活动会话。脚本无需返回控制协议。标准输出按文本处理，非空时进入项目动态。成功退出并通过材料校验后才提交文件。直接改写入口文件不会改变发布版本，摘要不符会阻止运行。
- 执行记录含 `phase`、`script_id`、`script_version`、`script_sha256` 和可用的 `exit_code`、`stdout`、`stderr`。输出和诊断分别最多保留 64 KiB、16 KiB，超过时标记 `truncated`。Bash 运行的模型用量为零。脚本执行默认超时 1800 秒（30 分钟），范围 1–86400 秒，同时受宿主会话时限约束。
- API 的 `auto_repair` 与 `retry_safe` 默认关闭。前者允许已知非零退出后将失败记录交给 Agent，每个事件最多自动修复一次。后者仅适用于可重复执行的业务。修复通过但未开启 `retry_safe` 时，事件标为失败，核实外部效果后再请求 `POST /events/{id}/retry`。修复或自测失败不覆盖发布版。暂停、异常中断、超时、执行后的材料冲突均不会自动重跑。外部系统去重可使用 `BATON_EVENT_ID`。
- 可通过历史版本接口读取旧源码，再以最新的 `expected_version` 和旧内容重新发布。注册配置、历史版本、材料、事件和回执都随项目快照迁移。Bash、脚本依赖和 CLI 登录由目标宿主提供。

## 快照

```sh
curl -sS -X POST "$p/pause"
curl -fsS -X POST "$p/export" -o quotes.zip
# 在另一实例上导入。保证新数据目录中没有同名项目
curl -fsS -H 'Content-Type: application/zip' --data-binary @quotes.zip http://127.0.0.1:8788/api/imports
# 仅在确认旧实例已停止、工具已重新配置后执行
curl -fsS -H 'Content-Type: application/json' -d '{"source_stopped":true}' http://127.0.0.1:8788/api/projects/quotes/activate
```

建议先协调上游停发并等当前会话结束。暂停会中断活动执行，暂停期间仍能接收事件和答案。快照包含项目材料、历史版本、合规草稿、脚本、问题答复、定时器、运行、Outbox 和操作回执。导入后默认冻结。目标宿主需自行部署匹配的 `batond` 和 `baton`、CLI 与登录、Bash 及依赖、连接器和密钥，按需开启 `-long-work`。临时目录、宿主程序、登录环境和厂商会话不随项目迁移。

导出需等待活动执行和外部请求结束。包内包含 `project.json`、可读文件、`manifest.json`、`state/snapshot.json` 及有引用的不可变内容。归档和解压总量各限 64 MiB，最多 10,000 项。只导入来自可信来源的本程序快照。设计目录下的静态模拟样本用于对照，不能直接当作运行时归档。两个独立副本无法靠本地锁互斥，跨宿主接管须自行协调来源停发、外部入站重放和旧实例停用。

## 可选长程工作

在开启 `-long-work` 的宿主上提交以下示例。离线演示会分两步写入含有 `DEMO_COMPLETE` 的交付文件。真实 CLI 使用 `baton work checkpoint` 保存进度，`baton work complete` 请求验收，或用 `baton question ask` 提问后退出。Chat Agent 通过 `baton work dispatch [PROJECT] --goal TEXT --output artifacts/xxx.md --contains TEXT [--steps 4] [--id ID] [--thread NAME]` 创建同项目同线程的异步任务，由项目当前开发配置执行，不在同项目阻塞等待。

```sh
curl -sS "$p/work" -H 'Content-Type: application/json' \
  -d '{"work_id":"summary","thread_id":"report","goal":"整理报告","output":"artifacts/report.md","must_contain":"DEMO_COMPLETE","max_steps":4}'
curl -sS "$p/work"
```

下一步事件与检查点在同一事务保存。普通消息优先。每次提交检查点计一个分段，`max_steps` 取 1–100，提问本身不计入。达上限、连续两次无文件进展、取消或关闭所需问题都会停止自动推进。模型声明完成后，后端核对本项工作生成的文件与必需内容，记录内容摘要。该检查只验证明确的文件条件，语义质量仍需按业务另行验收。默认禁用扩展，禁用时保留已有检查点和待续事件。


## 项目会话配置

仅真实执行器入口提供。`GET /projects/{id}/runtime/{env|skill|mcp|profile}` 返回 `revision`、`active` 和 `items`。`GET /projects/{id}/runtime/inspect?profile=dev` 查看选定配置的 `agent`、`env_keys`、`skills`、`mcp`、`instructions` 及预检结果。省略查询参数时使用当前配置。

`POST /projects/{id}/runtime` 接受一项变更。传入项目版本 `revision` 可防止覆盖并发修改，显式传入 `null` 会被拒绝。写入以 SQLite 提交为准，成功返回 `ok` 和 `revision`。若提交后本地文件刷新失败，服务记录错误，客户端无需重复提交。运行中、冻结或版本冲突返回 409，参数不合法返回 400。单项操作中的名称使用 `name` 字段。

| op | 其他字段 |
|---|---|
| `env.set`、`env.unset` | 键名。set 另传字符串 `value` |
| `env.replace` | 必填项目版本 `revision` 及完整项目层键值对象 `value`，不带 `name` 或 `profile`。空对象清空项目变量 |
| `skill.install` | 包名和 `value` 对象，包含 `files` 路径到文本的映射和可选 `version` |
| `mcp.add`、`profile.put` | 名称和 `value` 配置对象 |
| `skill.bind`、`skill.unbind`、`mcp.bind`、`mcp.unbind` | 资源名及 `profile` |
| `skill.remove`、`mcp.remove`、`profile.remove`、`profile.use` | 名称 |
| `profile.clear` | 无 |

### 项目环境变量编辑

本机 `GET /health` 中的 `environment_editor` 为真时，可使用完整的项目环境编辑接口。

- `GET /projects/{id}/runtime/env` 列出项目变量名，`profile_keys` 列出活动 Profile 提供的键名。旧服务可能省略此字段。两个列表相交的键由 Profile 覆盖。
- 明确解锁时才向 `POST /projects/{id}/runtime/env/reveal` 发送 JSON 空对象 `{}`。响应含 `project_id`、`revision`、`active`、`items` 和活动配置的键名。`items` 只含项目保存的字符串。宿主密钥引用保持原文，不解析宿主值。响应禁止缓存。服务日志记录解锁或整组保存时的项目 ID、版本和变量数量，不记录键值。
- 用解锁返回的版本向 `POST /projects/{id}/runtime` 发送 `{"op":"env.replace","revision":7,"value":{"STAGE":"staging","LOG_LEVEL":"info"}}`。提交会原子替换整个项目变量集合，未列出的键将删除。Profile 和其他项目配置保持原样。发生版本冲突时重新读取并核对，不要拿新版本号直接重放旧内容。

`project status` 会标出 `active_profile` 和显式配置的 `profile_agent`。Agent 运行记录的 `runtime` 只含键名、绑定和版本信息。见[会话配置](RUNTIME.md)。

## Wakeup 规则与回执

见[一次性唤醒 API、回执与等待语义](WAKEUP.md)。

## Agent 自主管理订阅

[持续规则、文件变化、Signal 与 Webhook、检查脚本及回执](SUBSCRIPTIONS.md)。

## 项目运行与验收

`GET /projects/{id}/overview` 读取当前项目的进度、调度和已报告用量。以 health 的 `project_overview`、`task_verification`、`daemon_drain` 为准。任务的新字段、完成语义和 `/daemon/drain`、`/daemon/resume` 见[稳定运行指南](STABILITY.md)。
