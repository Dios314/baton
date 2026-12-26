# HTTP 接口

基础地址为 `http://127.0.0.1:8787/api`。请求和响应默认使用 JSON。成功一般返回 200，参数错误为 400，找不到对象为 404，重复键异文、冻结或版本冲突为 409。不同业务项目互相隔离。默认入口只在可信的本机使用。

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

- `GET /agents` 返回程序名、`available` 和可选的模型配置。可用表示服务启动时找到了程序。登录、配额和联网情况由实际调用确认。Codex 可在宿主设置 `ALWAYSON_CODEX_MODEL=gpt-6.3-astra`、`ALWAYSON_CODEX_EFFORT=max`，实际调用带 `--model`、`--effort`，运行记录保留配置。
- 支持 `codex`、`claude`、`qodercli`、`codebuddy`、`agy`。创建时省略 `agent` 会沿用宿主默认值。显式选择会持久化到项目，执行中切换返回 409，不支持的名称返回 400，程序缺失返回 503。
- `GET /runs` 记录执行器 `agent`、是否进入外部执行阶段 `external`。启动时先记宿主配置的 `model`，未指定时用执行器名。CLI 返回实际模型时优先采用返回值。成功、失败和暂停中断都会尽量保留已解析的 `session_id` 与用量。
- `usage_reported=true` 表示收到用量，此时省略 `tokens` 代表明确的零。两者都缺失表示未知。旧记录中的正数仍有效，过去缺失的回执无法补填。CLI 数据仅用于追踪，不作账单。
- 已进入外部执行阶段的事件在异常退出、暂停、超时或崩溃后不会自动重放。核实 CLI 原生工具已产生的外部效果后，再用 `POST /events/{id}/retry` 手动重试。只有通过宿主连接器的写入有可核对的操作回执。

## 会话结果协议

CLI 启动时从临时目录读取 `.alwayson/turn.json` 中的当前事件、线程历史、问题与答复、项目文件清单和可选分段任务。可直接读取项目材料。普通最终文本进入 Outbox。结构化动作可写入 `.alwayson/result.json`，或以整个最终回复返回单个 JSON 对象。文件优先，顶层 `alwayson` 是保留字段。

| 动作 | 示例 |
|---|---|
| 询问 | `{"alwayson":"ask_user","question":"按哪种口径？","options":["含运费","只计货款"]}` |
| 发送并登记一次跟进 | `{"alwayson":"send","message":"已安排","timers":[{"key":"review","due_at":"2099-01-01T00:00:00Z","instruction":"核实答复"}]}` |
| 静默取消跟进 | `{"alwayson":"silent","cancel_timers":[{"key":"review","version":1}]}` |
| 分段检查点 | `{"alwayson":"checkpoint","summary":"已整理第一批材料","done":false}` |
| 可选宿主连接器 | `{"alwayson":"silent","operations":[{"key":"report-v1","args":{"dry":true}}]}` |

简单提问省略 `options` 即为自由文本。完整多题用 `request`，结构见工作目录的 `.alwayson/ask.schema.json`。提问会结束会话，答复生成 `question.answered` 事件并交给届时选中的 CLI。分段任务只接受 `checkpoint` 和 `ask_user`。每次会话都在新的临时目录运行，材料提交须通过项目版本、执行权、文件及动作检查。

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

回答自带问题 ID 和版本作为去重依据。同一答复再次提交会返回原有的 `answer_id`。普通追问走 `/events`，不会自动填写问题。单选可用 `text` 替代选择，多选在允许补充时可同时传 `selected` 和 `text`。纯文本必须非空。关闭使用 `POST /questions/{id}/dismiss`，可带 `{"reason":"…"}`。卡片的 `remind_at`、`expires_at` 使用 RFC3339。问题绑定工作文件、目标和附件版本。

## 路由索引

下表路径相对 `/api/projects/{project_id}`。宿主另外提供 `GET /api/projects`、`POST /api/projects`、`GET /api/agents` 和 `GET /api/health`。健康检查返回 `ok`、默认 `agent`（兼容字段 `model`）、`agents`、`mode`、`bash` 和 `long_work`。

| 方法和路径 | 说明 |
|---|---|
| `PUT /agent` | 持久化当前项目的执行器，正文 `{"agent":"qodercli"}` |
| `GET /status` | 项目版本、活动状态、待处理数、待答数、失败数、下次触发 |
| `GET /events`、`GET /runs`、`GET /outbox` | 各自最近 100 条，时间倒序 |
| `POST /events`、`POST /events/{id}/retry` | 接收事件或重试已隔离事件 |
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

模型执行、定时扫描、出站投递可以独立推进。同一项目仍然串行执行模型。推理期间到期的定时器会先入队，待取得执行权后再调用模型。已过期的问题不再投递。出站渠道必须返回非空回执，否则记录为 `unknown`。

如果崩溃前发出的外部操作还在进行或结果未知，事件会在重新执行前被隔离。`POST /events/{id}/retry` 此时返回 409。通过 `GET /operations` 查找操作，用 `run_id` 与执行记录对应。在外部系统核实成功后，调用 `POST /operations/{op}/reconcile` 提交实际回执，再重试原事件。分段任务因事件隔离或耗尽重试次数而失败时，`GET /work` 会返回 `state=failed`、`failed_event_id` 和 `error`。成功重新入队后沿用原检查点和运行预算。

文件写入格式为 `{"expected_revision":1,"content":"正文"}`。版本来自项目 `/status`，单文件限制 2 MiB UTF-8。支持 `AGENTS.md`、`goal.md` 及 `inputs/`、`work/`、`memory/`、`artifacts/` 下的一级文件。标识和文件名使用 1–64 个英文字母、数字、下划线、短横线或点，首位不能是点。普通 JSON 请求最大 4 MiB。

定时器必填 `thread_id`、`key`、`instruction`，一次性安排加 `due_at`。周期安排使用 `due_at` 和 `every_seconds`（最少 60 秒），或使用 `daily` 如 `09:30` 按项目时区每天触发。离线错过多个周期时合并。`cancel_on` 可绑定同线程后续事件类型。CLI 会话结果只能创建一次性跟进。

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
- `execute` 使用 Bash 直接运行发布版本，工作目录与 Agent 一样包含受管项目材料和 `.alwayson/turn.json`。标准输入为当前事件 `payload` 的单行 JSON。可读取 `AO_EVENT_ID`、`AO_PROJECT_ID`、`AO_SCRIPT_ID`、`AO_THREAD_ID`。脚本无需返回控制协议。标准输出按文本处理，非空时进入项目动态。成功退出并通过材料校验后才提交文件。直接改写入口文件不会改变发布版本，摘要不符会阻止运行。
- 执行记录含 `phase`、`script_id`、`script_version`、`script_sha256` 和可用的 `exit_code`、`stdout`、`stderr`。输出和诊断分别最多保留 64 KiB、16 KiB，超过时标记 `truncated`。Bash 运行的模型用量为零。脚本执行默认超时 60 秒，范围 1–86400 秒，同时受宿主会话时限约束。
- API 的 `auto_repair` 与 `retry_safe` 默认关闭。前者允许已知非零退出后将失败记录交给 Agent，每个事件最多自动修复一次。后者仅适用于可重复执行的业务。修复通过但未开启 `retry_safe` 时，事件标为失败，核实外部效果后再请求 `POST /events/{id}/retry`。修复或自测失败不覆盖发布版。暂停、异常中断、超时、执行后的材料冲突均不会自动重跑。外部系统去重可使用 `AO_EVENT_ID`。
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

导出需等待活动执行和外部请求结束。包内包含 `project.json`、可读文件、`manifest.json`、`state/snapshot.json` 及有引用的不可变内容。归档和解压总量各限 64 MiB，最多 10,000 项。只导入来自可信来源的本程序快照。设计目录下的静态模拟样本用于对照，不能直接当作运行时归档。两个独立副本无法靠本地锁互斥，跨宿主接管须自行协调来源停发、外部入站重放和旧实例停用。

## 可选长程工作

在开启 `-long-work` 的宿主上提交以下示例。离线演示会分两步写入含有 `DEMO_COMPLETE` 的交付文件。真实 CLI 使用 `checkpoint` 保存进度，或用 `ask_user` 暂停并等待决定。

```sh
curl -sS "$p/work" -H 'Content-Type: application/json' \
  -d '{"work_id":"summary","thread_id":"report","goal":"整理报告","output":"artifacts/report.md","must_contain":"DEMO_COMPLETE","max_steps":4}'
curl -sS "$p/work"
```

下一步事件与检查点在同一事务保存。普通消息优先。每次提交检查点计一个分段，`max_steps` 取 1–100，提问本身不计入。达上限、连续两次无文件进展、取消或关闭所需问题都会停止自动推进。模型声明完成后，后端核对本项工作生成的文件与必需内容，记录内容摘要。该检查只验证明确的文件条件，语义质量仍需按业务另行验收。默认禁用扩展，禁用时保留已有检查点和待续事件。
