# ao 使用指南

`ao` 是 Always-on 的非交互式 HTTP 客户端，使用 Go 1.25 标准库。在仓库根目录构建并加入当前终端的搜索路径。

```sh
make client
export PATH="$PWD/bin:$PATH"
ao --help
```

以下示例假定 `ao` 已在 `PATH` 中。`ao --help` 或命令末尾的 `--help` 列出全部用法。示例中的项目、事件、问题、运行 ID 及版本号需要替换为实际值。

## 连接与输入输出

地址按 `--api URL`、`AO_API`、`http://127.0.0.1:8787/cli/api` 的顺序选取。请给出完整 HTTP(S) API 地址，不附带凭据、查询或片段。单入口宿主可使用 `/api`，双入口宿主的 `/cli/api` 会连接真实执行器，触发任务可能消耗额度。

```sh
ao health
ao agents
ao --api http://127.0.0.1:8787/api project list
export AO_API=http://127.0.0.1:8787/cli/api
ao api GET /projects
ao api GET '/projects/report/questions?state=open'
```

- `ao api METHOD /path [JSON]` 直通 API，路径相对于所选地址，以单个 `/` 开头。导入 ZIP 的用法见文末。
- 所有 JSON 参数支持内联原文、`-` 读取标准输入、`@文件` 读取本地文件。普通 JSON 请求上限为 4 MiB。`--file` 接受文件路径或 `-`，脚本及项目文件按 UTF-8 原文读取，单文件上限为 2 MiB。
- 成功时将响应原样写入标准输出，通常为 JSON。`--stdout` 只写出脚本的标准输出，快照导出直接写出 ZIP 字节。诊断只写标准错误。成功退出码为 0，用法、网络、非 2xx 响应及等待失败均为非零。
- 客户端使用 HTTP/1.1，单次请求限时 60 秒，拒绝重定向，不自动重发写请求。连接中断后，服务端可能已完成写入，请先查事件、运行和操作回执。
- 诊断不打印完整请求和响应，错误说明仅选取简短且通过过滤的 `error`。成功响应可能含项目数据、脚本输出或会话信息，请妥善保管。敏感 JSON 可通过标准输入传递。

## 项目与执行器

```sh
ao project list
ao project create report --title '日报' --goal '按确认的口径生成日报' --agent codex --timezone Asia/Shanghai
ao project status report
ao project agent report claude
ao project pause report
ao project resume report
```

创建时省略 `--agent` 使用宿主默认执行器。`ao agents` 显示宿主发现的程序。切换执行器会持久化，执行中切换可能返回 HTTP 409。

## 发布和停用脚本

```sh
ao script list report
ao script put report total --file ./total.sh --goal '计算合计' --timeout 30
ao script get report total
ao script put report total --file - --version 1 --repair < ./total-v2.sh
ao script versions report total
ao script version report total 1
ao script put report prepare --goal '整理项目内的报价表' --retry-safe
ao script put report check --path artifacts/test.sh
ao script disable report check --version 1
```

| 发布方式 | 服务端收到的内容 |
|---|---|
| `--file FILE` 或 `--file -` | 直接发布本地脚本，可同时给出目标和项目路径。后端拒绝空脚本并执行 `bash -n` 语法检查。 |
| 无文件，提供 `--goal TEXT` | 发送目标，首次触发时由 Agent 编写脚本。 |
| 无文件和目标 | 从项目已有路径发布。`--path` 默认是 `artifacts/<name>.sh`。 |

`--version N` 在发布时填写 `expected_version`，新建默认 0。更新和停用前用 `script get` 核对当前 `version`。有目标时默认开启自动修复，`--repair=false` 可关闭，`--repair` 可显式开启。仅在重复执行确实安全时传 `--retry-safe`。它设置服务端的 `retry_safe` 字段，不会让客户端重发。发布时的 `--timeout 30` 设置脚本执行时限为 30 秒。

`script versions` 按从新到旧的顺序列出历史。要回退，先用 `script version` 读取旧版本的 `content`，核对内容，再用 `script put --file` 和**当前**版本号重新发布，显式填写需要保留的目标、路径、超时和修复策略。仅含开发目标的版本还没有源码。停用会取消关联的定时器。

首次开发和修复均须通过语法检查和脚本的 `--self-test`。一般事件仍调用 Agent，显式带 `script_id` 的事件和定时器才使用脚本。已知非零退出后每个事件最多自动修复一次。未指定 `--retry-safe` 时，修复成功后仍要先核实副作用，再使用 `ao event retry`。详见[执行协议](API.md#bash-执行器)。

## 触发和等待

```sh
ao script run report total --key total-01 --data '{"date":"2099-01-01"}' --thread main --wait
ao script run report total --key total-02 --data @input.json --stdout > total.txt
printf '%s' '{"date":"2099-01-03"}' | ao script run report total --data -
ao event wait report ev-123 --timeout 120
```

每次 `script run` 提交一次 `script.run` 事件。来源固定为 `ao`，线程默认 `main`。`--data` 必须是 JSON 对象，默认为 `{}`，Bash 从标准输入读取它。省略 `--key` 会自动生成新的 `source_event_id`。同一业务请求可指定固定键去重，重复使用时应保持请求内容一致。

默认只输出受理回执。`--wait` 从回执读取 `event_id`，立即查询事件，之后约每 0.5 秒轮询一次。`--stdout` 隐含等待，成功时仅写出运行顶层的 `stdout` 字符串，不追加换行。若标准输出超过 64 KiB 或标准错误超过 16 KiB，后端会标记 `truncated`，此时 `--stdout` 以非零状态退出，避免下游误用不完整数据。大结果可保存为项目文件。`event wait` 复用相同的等待流程，只发送 GET，也可加 `--stdout`。

| 事件状态 | 客户端行为 |
|---|---|
| `pending`、`claimed` | 继续查询事件。 |
| `consumed` | 用 `last_run_id` 获取运行。成功时输出完整运行 JSON 或原始标准输出。运行失败或 `exit_code` 非零时报告错误。 |
| `failed`、`suppressed`、`waiting_human` | 停止等待并以非零退出。诊断包含事件 ID、状态以及可用的运行 ID 和错误说明。等待人工时用 `question list` 查问题。 |

等待默认限时 300 秒，可用 `--timeout SECONDS` 指定正整数秒数。超时只结束本地等待，服务端任务可能仍在运行。用 `ao event wait PROJECT EVENT_ID` 继续查询。若没有收到有效回执，先用 `ao event list PROJECT` 核对。

## 事件、线程与问答

```sh
ao event list report
ao event send report '{"source":"ao","source_event_id":"msg-1","thread_id":"main","type":"user.message","payload":{"text":"请核对汇总口径"}}'
ao event get report ev-123
ao thread get report main
ao question list report --state open
ao question answer report q-1 '{"question_id":"q-1","question_rev":1,"answers":[{"id":"basis","selected":["goods"]}]}'
ao question dismiss report q-2 --reason '需求已取消'
```

`question list` 不加筛选会返回历史问题。回答时提交完整 JSON，使用卡片实际的 `question_id`、`question_rev`、题目及选项 ID。文本答复可用 `{"id":"basis","text":"只计货款"}`。普通消息不会自动回答卡片。

## 文件、记忆与运行草稿

```sh
ao file list report
ao file get report goal.md
ao project status report
ao file put report inputs/quotes.csv --file ./quotes.csv --revision 7
ao memory get report note.md
ao memory patch report note.md @patch.json
ao memory delete report note.md --revision 9
ao run list report
ao run get report run-1
ao run draft report run-1 artifacts/report.md
```

文件写入的 `--revision` 来自项目状态，发送 `expected_revision` 和 `content`。`file get` 返回 API 的 JSON。记忆键对应 `memory/` 下的文件名，`patch` 原样传送完整 PATCH 正文，删除使用 `expected_revision` 并保留归档历史。`run draft` 只读查看失败运行留下的草稿。脚本运行详情中的 `stdout`、`stderr`、`exit_code` 在顶层。

## 定时器

```sh
ao timer list report
ao timer add report morning --script total --daily 09:30
ao timer add report once --script total --at 2099-01-01T00:00:00Z
ao timer add report hourly --script total --at 2099-01-01T00:00:00Z --every 3600
ao timer add report review --thread main --instruction '核对答复' --daily 17:00
ao timer replace report morning @schedule.json
ao timer cancel report morning --version 2
```

`--daily HH:MM` 使用项目时区。`--at` 使用 RFC3339，可附加至少 60 秒的 `--every`。两种安排互斥。线程默认为 `main`，有脚本时指令默认为脚本名，可用 `--instruction` 覆盖。普通定时器必须提供指令。替换时提交含原版本的完整安排，取消时带当前版本。

## 长程工作、出站消息与操作核实

```sh
ao work create report '{"work_id":"summary","thread_id":"main","goal":"整理报告","output":"artifacts/report.md","must_contain":"汇总","max_steps":4}'
ao work list report
ao work cancel report summary
ao outbox list report
ao operation list report
```

用 `ao health` 的 `long_work` 字段确认宿主已开启长程工作，`max_steps` 范围为 1–100。已隔离的事件可能已经产生外部效果。先按 `run_id` 核对运行和外部系统。仅在确认外部操作成功后提交真实回执，确认可以安全重试后再手动重试原事件。

```sh
ao operation reconcile report op-1 --receipt '实际外部结果编号'
ao event retry report ev-123
```

## 快照迁移

先暂停源项目并等待活动执行和外部请求结束。只导入可信来源的快照，目标实例不能有同名项目。

```sh
ao project pause report
ao project export report > report.zip
ao --api http://127.0.0.1:8788/api project import report.zip
```

导出成功后再导入。`project import -` 可从标准输入读取 ZIP。直通方式等价于 `ao api POST /projects/report/export > report.zip` 和在目标地址执行 `ao api POST /imports @report.zip` 或 `ao api POST /imports - < report.zip`。客户端按二进制传输，导入使用 `application/zip`。

确认旧实例已停用、外部入站与工具已重新配置后，显式确认并接管冻结副本。

```sh
ao --api http://127.0.0.1:8788/api project activate report --source-stopped
```
