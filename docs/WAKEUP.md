# Baton 的一次性唤醒

触发和执行分别记录。每个项目的 SQLite 保存规则、触发证据与目标。退出 TUI 不会取消已登记的唤醒。没有条件变化或到期时，后台调度无需调用模型。`baton health` 中 `wakeups` 为真表示使用了支持该能力的服务。

## 从 Chat 跟进

管理会话内，先用 `task add` 派发项目内的任务，再用同一条业务键登记一次。以下示例假定 `dev` 和 `review` 已存在。`--depends` 仍负责开发顺序。

```bash
"$BATON_CLI_PATH" wakeup create --key report \
  --target chat --until-tasks dev,review --state done --wake-on-blocked \
  --expires-in 3h --on-timeout wake \
  --instruction '核查两份结果和测试证据，回原对话说明进展。'
```

只在收到有效的登记回执后告知用户。命令成功后可以正常答复并结束本轮。触发时，新会话仍使用原管理线程，读取 `event.payload.wakeup` 中的 `reason`、`instruction`、`observed` 和证据引用。原始消息不重复计入会话轮次，开发任务的模型配置保持独立。

人工从终端操作需指定项目和已有管理线程。以下规则相互独立。

```bash
baton wakeup create shop --key follow --target chat --thread devchat \
  --after 30m --instruction '回顾当前进展。'
baton wakeup create shop --key next-fail --target chat --thread devchat \
  --on script.failed --script-id verify --expires-in 24h --on-timeout end \
  --instruction '核对下一次验证失败的实际原因。'
baton wakeup create shop --key verify-dev --target script:verify \
  --until-tasks dev --state done --instruction '运行已发布的验证。'
baton wakeup list shop
baton wakeup get shop report
baton wakeup explain shop report
baton wakeup history shop report
```

- 时间规则用 `--at`（含时区的 RFC3339）或 `--after`。重复时间表继续用 `timer`。
- `--on` 只匹配登记后新发生的 `task.done`、`task.blocked`、`task.cancelled`、`script.succeeded`、`script.failed`。可按对象过滤。
- `--until-tasks` 先核对当前状态。`--wake-on-blocked` 允许提前告知阻塞和取消。`--until-script-event ID --state terminal` 等一次特定脚本调用的最终结果。`--next` 记录基线，跳过已经满足的结果。
- `--expires-in` 或 `--expires-at` 设置等待截止时间。Chat 支持 `wake`（超时仍汇报）和 `end`（静默结束）。投递脚本仅允许 `end`，要求已发布、有内容摘要且关闭自动修复。
- 查看规则用 `explain`，主动复核用 `check`。`update` 替换完整配置。`cancel` 可撤回尚未领取的投递，不抢占运行中的会话。修改时带当前 `--revision N`。

## 开发会话的等待

领取任务并保存工作文件后执行一次终结动作。脚本必须已在当前项目发布。

```bash
"$BATON_CLI_PATH" task wait "$BATON_TASK_ID" \
  --run-script verify --expires-in 20m --on-timeout block \
  --instruction '先查本次验收退出码和产物，核实后完成或修复。'
```

这会在一次数据库提交中保存受管文件、脚本调用、等待规则和任务交接，之后立即退出。不要在会话里调用同步等待命令。验收事件到达终态后，任务重新就绪。下一轮先 `task claim` 再用 `context` 读回执。验收失败同样可以唤醒，检查失败原因后决定下一步。`task wait` 不增加未完成次数，`task release` 保持原有重试约定。人工决策保持使用 `question ask`。

## HTTP API 与排查

以 `/projects/{id}` 为相对根路径。`POST /wakeups` 创建，`GET /wakeups` 列表。`GET /wakeups/{key}` 查看，`PUT /wakeups/{key}` 用带 `revision` 的完整配置替换。`GET /wakeups/{key}/explain` 检查原因，`GET /wakeups/{key}/receipts` 查看触发历史。`POST /wakeups/{key}/check` 和 `POST /wakeups/{key}/cancel` 传 `{"revision":1}`。`POST /tasks/{task}/wait` 需活动的 `run_id`。时间间隔单位为秒。

```json
{
  "key": "report",
  "thread_id": "devchat",
  "target": {"kind":"chat"},
  "trigger": {
    "kind":"until",
    "condition":{"type":"tasks","ids":["dev","review"],"all":"done","wake_on_blocked":true}
  },
  "instruction":"核对交付和回归证据。",
  "expires_in_seconds":10800,
  "on_timeout":"wake"
}
```

`wakeup` 保存当前版本和截止时间。`wakeup_receipt` 保存独立的触发事实，用规则键、版本与触发键去重。其 `receipt_id`、`event_id`、`task_id`、`run_id` 可分别追查触发、投递、任务和执行。`fired` 仅说明规则已命中，最终交付以运行状态、验收结果和消息为准。重复登记同一配置不会重置相对时间。出现外部操作结果不明时，先查操作回执，避免再次执行。

首版限同项目一次性规则。没有外部 webhook 订阅、跨项目状态监听、PR 轮询或任意 shell 表达式。周期业务沿用既有计时器。

## 终端操作

按 `3` 打开唤醒页，按 `w` 新建回到 Chat 的任务跟进。Chat 内按 `w` 可查看当前线程的跟进。选中规则后按 Enter 查看原因，按 `v` 查看触发回执，按 `!` 复核，按 `x` 取消。按 `e` 可以调整观察规则的截止时间。任务自己的等待由持有租约的 Agent 发起，人工可以取消并阻塞原任务。任务列表分别显示“等答复”和“等条件”。

若等待超时或取消，尚未领取、由该次等待发起的验收会被撤回。已在运行的验收和被动观察的现有调用保持原状。撤回不会触发 `script.failed`。
