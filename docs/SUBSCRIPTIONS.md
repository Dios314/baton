# Agent 自主管理唤醒规则

原有 [一次性规则与任务交接](WAKEUP.md) 仍有效。下列命令使用 `baton health` 返回的 `wakeup_subscriptions`、`signals` 和 `wake_checks` 能力。在管理会话内通过 `"$BATON_CLI_PATH"` 调用，当前项目和来源 Run 由 CLI 填入，目标 Chat 回到当前线程。人工在终端操作时提供项目 ID 和已存在的管理线程。

## Agent 直接写规则

```bash
"$BATON_CLI_PATH" wakeup create --key reports --target chat \
  --until-file artifacts/report.json --state changed \
  --mode repeat --max-fires 8 --cooldown 2m --expires-in 24h \
  --instruction '读取报告，核对版本和异常项后汇报。'
"$BATON_CLI_PATH" wakeup explain reports
```

Agent 可以自行选择条件、目标、期限和触发次数。先确认登记返回的 key、revision 和状态，再回复并结束本轮。管理会话跟进用 `--target chat`，无需判断的固定动作用 `--target script:verify`。开发会话可以用 `task wait` 等待文件、信号或检查结果并交出执行权。任务等待只允许一次性恢复。明确的周期时间计划仍用 `timer`。

| 模式 | 何时命中 |
| --- | --- |
| once | 默认。只命中一次 |
| repeat | 每个新事件或满足条件的新结果指纹。条件经历明确的假再为真可以再次命中 |
| edge | 仅条件规则。第一次真以及以后每次从假进入真。未知不会重置状态 |

`--until-file` 只看提交的受管材料，`exists` 检查当前存在，`changed` 从已有内容建立基线，`deleted` 要求真实的删除记录。未创建的文件不等于已删除。重复写入相同内容不发新事件。`--on file.changed --path artifacts/report.json` 与 `--on file.deleted --path memory/old.md` 只看登记后的变化。条件可带 `--next` 跳过当前已满足的结果。

## 事实输入

```bash
baton wakeup create shop --key builds --target chat --thread release \
  --on signal --source ci --type build.completed --mode repeat \
  --max-fires 10 --expires-in 12h --instruction '核对 CI 证据并汇报。'
baton signal emit shop --source ci --type build.completed \
  --key build-1024 --data '{"success":true}'
baton signal list shop
```

以 `/projects/{id}` 为根，`POST /signals` 接受如下 JSON，`GET /signals` 返回接收记录。通用 `POST /webhooks/{source}` 也可从路径确定 source，使用同一去重范围。Webhook 使用现有受信任 API，未新开端口。无需将特权接口暴露到公网。上游发送方的身份核验和专有事件格式转换应在受信任入口完成。

```json
{"source":"ci","source_event_id":"build-1024","type":"build.completed","payload":{"success":true}}
```

同一项目、来源、外部 ID 和内容重送返回原 Signal，内容冲突返回 409。没有匹配时不入执行队列。Signal 不能指定要执行的命令、Agent 或目标。payload 和脚本摘要属于数据，禁止将其直接拼接成命令。

## 会话里发布检查脚本

在管理会话或已领取的开发任务里，使用显式项目参数和标准输入发布。发布独立提交并立刻生效，后续规则登记失败也保留已发布的版本。更新前先核对版本，已存在时用 `--version N`。脚本只读受管材料副本，不产生外部副作用。

```bash
"$BATON_CLI_PATH" script put "$BATON_PROJECT_ID" ready --file - --timeout 10 --repair=false <<'SH'
set -eu
if test -f artifacts/verified.txt; then
  echo '{"state":"true","fingerprint":"verified","summary":"ready"}'
else
  echo '{"state":"false","fingerprint":"waiting","summary":"pending"}'
fi
SH
"$BATON_CLI_PATH" wakeup create --key watch-ready --target chat \
  --until-check ready --interval 1m --mode edge --max-fires 3 \
  --expires-in 6h --instruction '读取实际验收材料，确认后通知用户。'
```

检查使用登记时的脚本版本和 SHA。只允许已发布、关闭自动修复的 Bash。输出一个 JSON 对象，state 使用字符串 `true`、`false` 或 `unknown`。用业务结果标识 fingerprint，避免使用检查时间。检查不会启动模型，也不向项目回写临时文件。检查有执行时限，失败、超时、无效结果和未知状态均不能当作成功。通过 `wakeup explain` 查看检查时间、下一次检查和错误。检查脚本在特权模式运行，临时副本不提供系统级沙箱。

## 控制与回执

```bash
baton wakeup get shop builds
baton wakeup pause shop builds --revision 1
baton wakeup resume shop builds --revision 1
baton wakeup history shop builds
baton wakeup cancel shop builds --revision 1
```

更新使用 `wakeup update` 和当前 revision，完整替换规则。暂停及恢复用 `POST /wakeups/{key}/pause`、`POST /wakeups/{key}/resume`，请求体为 `{"revision":1}`。暂停撤回尚未领取的投递。恢复会复核条件，不补发暂停期间的原始事件。已领取的会话保留原触发证据。等待触发默认 24 小时，重复订阅默认上限 100 次，可设 1 到 1000 次，默认到期结束。冷却按秒设置，最长一天。

同一规则、版本、目标 Chat 在上一轮通知还未领取时可合并，单批最多 16 份回执。每个事实分配独立 receipt_id、sequence 和 trigger_key。合并的通知保留首条 `event.payload.wakeup`，另有含首条在内的完整 `event.payload.wakeups` 数组，附加回执通过 leader_id 关联首条。Bash 投递保持独立，冷却期间延迟排队。规则命中只确认已接收事实，运行是否成功应查历史中的 run_id 与结果。来源链最多 8 层，抑制直接和间接递归。重启时从项目数据库恢复。外部副作用仍须由业务系统去重。

### 规则 API 示例

```json
{
  "key":"builds","thread_id":"release","target":{"kind":"chat"},
  "mode":"repeat","max_fires":10,"cooldown_seconds":30,
  "trigger":{"kind":"on","event":"signal","source":"ci","signal_type":"build.completed"},
  "instruction":"核对结果并汇报。","expires_in_seconds":43200
}
```

条件写在 trigger.condition 中。文件示例为 `{"kind":"until","condition":{"type":"file","path":"artifacts/report.json","all":"changed"}}`，检查示例为 `{"kind":"until","condition":{"type":"check","check_id":"ready","interval_seconds":60}}`。会话发布脚本时 PUT /scripts/{name} 附 run_id。CLI 同项目自动附加该字段。

## TUI

按 `3` 进入唤醒页，`b` 新建文件、Signal 或检查订阅，`w` 保留任务跟进。选中重复订阅后，`p` 暂停或恢复，`P` 打开项目列表。`v` 查已触发的回执和合并关系。检查结果只保留 state、业务指纹和摘要，单行指纹最长 256 字节，摘要最长 1024 字节，不要写入敏感数据。Signal 和 Webhook 请求体上限 64 KiB，列表返回最近 100 条。
