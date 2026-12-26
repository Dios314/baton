# HTTP 接口

基础地址为 `http://127.0.0.1:8787/api`。请求和响应默认使用 JSON。成功一般返回 200，参数错误为 400，找不到对象为 404，重复键异文、冻结或版本冲突为 409。不同业务项目互相隔离。默认入口只在可信的本机使用。

## 创建项目与投递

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

下表路径相对 `/api/projects/{project_id}`。宿主另外提供 `GET /api/projects`、`POST /api/projects` 和 `GET /api/health`。健康检查返回 `ok`、`model`、`mode` 和 `long_work`，最后一项表示当前宿主是否启用了分段任务。

| 方法和路径 | 说明 |
|---|---|
| `GET /status` | 项目版本、活动状态、待处理数、待答数、失败数、下次触发 |
| `GET /events`、`GET /runs`、`GET /outbox` | 各自最近 100 条，时间倒序 |
| `POST /events`、`POST /events/{id}/retry` | 接收事件或重试已隔离事件 |
| `GET /threads/{thread}`、`GET /runs/{id}` | 线程材料与指定运行，线程返回近期输入和输出 |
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

定时器必填 `thread_id`、`key`、`instruction`，一次性安排加 `due_at`。周期安排使用 `due_at` 和 `every_seconds`（最少 60 秒），或使用 `daily` 如 `09:30` 按项目时区每天触发。离线错过多个周期时合并。`cancel_on` 可绑定同线程后续事件类型。模型工具只能创建一次性跟进。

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

在开启 `-long-work` 的宿主上提交以下示例。离线演示会分两步写入含有 `DEMO_COMPLETE` 的交付文件。真实模型使用 `checkpoint` 保存进度，或用 `ask_user` 暂停并等待决定。

```sh
curl -sS "$p/work" -H 'Content-Type: application/json' \
  -d '{"work_id":"summary","thread_id":"report","goal":"整理报告","output":"artifacts/report.md","must_contain":"DEMO_COMPLETE","max_steps":4}'
curl -sS "$p/work"
```

下一步事件与检查点在同一事务保存。普通消息优先。每次提交检查点计一个分段，`max_steps` 取 1–100，提问本身不计入。达上限、连续两次无文件进展、取消或关闭所需问题都会停止自动推进。模型声明完成后，后端核对本项工作生成的文件与必需内容，记录内容摘要。该检查只验证明确的文件条件，语义质量仍需按业务另行验收。默认禁用扩展，禁用时保留已有检查点和待续事件。
