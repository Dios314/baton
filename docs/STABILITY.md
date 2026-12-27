# 稳定运行指南

单个用户服务可以管理多个项目。每个项目独立保存任务、问题、事件和唤醒记录。关闭 TUI 不影响服务。能力按服务端 `baton health` 返回的标志判断。新客户端连接旧服务时只显示可用操作。

## 读项目状态和环境

```sh
baton project overview shop
baton env set shop STAGE staging
baton env list shop
baton profile inspect shop
baton env unset shop STAGE
```

会话内 `baton context --project` 和 `baton project overview` 默认读取当前项目。原 `baton context` 继续查询本次会话。TUI 首页按 `o`，按 `r` 刷新。按 `7` 查看项目任务和验收状态。

`GET /projects/{id}/overview` 对应 `project_overview` 能力。任务的 `ready` 是 `todo` 的子集，执行器预留中的任务计入 `running`。可用 `next_at`、`next_kind`、`next_id` 了解最近的调度机会。该时间不保证本轮实际开始时间。查看受阻任务、依赖、问题、最近变化和失败事件时，列表各自最多返回八条，完整记录通过相关资源的 list 和 get 读取。`latest_verification` 只包含自动验收运行的证据。手动运行脚本不会覆盖它。历史失败事件在修复后仍可查阅，判断当前状态应看任务记录。

`usage.runs` 是总运行次数。`reported_runs` 是上报 Token 用量或有历史正数记录的运行次数。`tokens` 仅累计已知用量，未上报不代表免费。

环境按继承值、项目、活动 Profile 的顺序覆盖。项目变量在下次 Agent 启动时生效。摘要中的 `env_keys` 是合并后的名称，`env list` 列出项目层名称。受管配置随快照迁移，普通值原文保存，敏感内容使用宿主引用。Bash 验收与 Wakeup 检查使用独立环境，避免把 Agent 凭据带入脚本。详见[会话配置](RUNTIME.md)。

## 选择是否验收

以下示例假设项目 `shop` 已创建并启用任务和 Bash。外部终端使用项目参数，Agent 使用自己的项目和运行身份。选用与目标匹配的脚本，仅执行已获授权的检查。

```sh
printf '%s\n' 'set -eu' 'test -s "$BATON_ROOT/artifacts/report.txt"' |
  baton script put shop verify --repair=false --file -
baton task add shop --id report --title '生成 artifacts/report.txt' --verify verify
baton task add shop --id review --title '复核报告' --depends report
baton task show shop report
```

- `task_verification` 表示支持绑定验收。创建请求的 `verify` 是已发布的脚本 ID。更新待办任务时，`task update shop report --verify verify` 按当前脚本版本重新绑定，`--clear-verify` 解除绑定。HTTP 使用 `POST /projects/{id}/tasks` 和带当前 version 的 `PATCH /projects/{id}/tasks/{task}`。更新省略 verify 保留原绑定，显式空字符串清除。
- 未绑定的任务沿用原来完成方式。已绑定时，领取者调用 `task complete` 后本轮即结束。提交材料、验收事件和等待状态在同一事务中登记。任务保持等待，依赖项尚未放行。只有与本次提交、版本和内容摘要匹配的成功 Bash 回执才会自动完成任务。不能通过手动 complete 绕过。绑定仓库中的实际文件仍可被人修改，Baton 不锁定外部 Git 工作树。
- 脚本禁止自动修复。退出码非零时，后续开发会话从 `event.payload.wakeup` 读取失败证据。连续三次验收未通过会阻塞，脚本失效或退出证据不明确时直接阻塞。查看 `verify_attempts`、`verify_event_id`、`verify_receipt_id` 和对应脚本运行。验收成功已经自动完成任务。需要管理 Agent 主动处理阻塞时使用 `--on task.blocked` 或 `--until-tasks ... --wake-on-blocked` 登记跟进。
- 验收应可重复，避免外部副作用。解除阻塞前先核实事件和操作结果。用 `task reopen` 重开并重置次数。重开本身不会自动授权新版脚本。

## 底座故障与公平调度

任务遇到可识别的临时故障时保存 `failure_kind`、`transient_failures` 和 `ready_ms`。其他就绪任务仍可继续。新会话沿用指定底座和模型。

| 观察 | 处理 |
|---|---|
| 网络中断、限流、额度不足 | 共用独立的临时故障计数。前四次至少等待 30、60、120、240 秒，第五次阻塞 |
| Codex 或 agy 返回限流或额度错误 | 限时查询与模型匹配的额度。若确实耗尽且重置更晚，等到最晚的有效重置时间。无可信窗口时使用上述退避 |
| 认证、配置错误 | 立即阻塞，修复登录或配置后重开 |
| 已登记外部操作结果未知 | 优先阻塞，核对真实回执并执行 operation reconcile |
| 通常退出、未完成或主动释放 | 沿用原来的三次未完成上限 |

自动恢复用于项目 Task。Chat、一般外部操作和业务 Bash 不因这项策略而自动重放。实际工作目录的改动可能已生效，接力前要核对。

普通工作和到期的 Bash 条件检查同时就绪时按轮次交替。一次只检查一条，优先最早到期的规则。另一侧空闲时连续处理。调度不会抢占当前工作，检查间隔是下限。重启从数据库里的到期时间继续。

## 排空和切换

`daemon_drain` 表示支持本地排空。可通过受信任的本机单入口或双入口的 `/cli/api` 操作。排空作用于这个进程中的全部项目，包括新建项目。仍可排队和完成已有会话，暂停领取新的工作。排空状态只保存在进程内，重启后正常工作。

```sh
baton daemon drain --timeout 20m
baton daemon drain-status
baton daemon resume
```

`POST /daemon/drain` 开始排空，`GET /daemon/drain` 查询，`POST /daemon/resume` 恢复。返回 `draining`、`active`、`drained`。active 包含正在进行的后台工作。省略超时仅发起排空。超时后保持排空，核对仍运行的工作，决定继续等待或恢复。不要从正在运行的 Agent 内等待自身排空。

### 本机用户服务升级

在本机操作员终端，用当前已安装的客户端执行 `baton daemon upgrade --from /absolute/release --timeout 20m`。来自指定目录的 `baton`、`batond`、`baton-tui` 必须是配套的可信普通可执行文件。禁止符号链接、共享硬链接或其他人可写的安装包。使用默认系统组可写权限时，确认操作者主组的成员均可信。此命令使用 Linux 用户级 systemd，仅支持默认本机服务，不接受 API 覆盖。超时覆盖暂存、排空和重启检查。

升级器核对进程身份，同盘暂存并备份。排空后逐一替换程序，重启并确认健康、进程和实际程序。三个文件的切换不具备整体断电原子性。重启结果未知时保留备份，检查状态和日志，避免再次重启已经接单的服务。升级器不回滚项目数据库。旧版尚不支持排空时不会强行重启。首次切换需在维护窗口核对任务和数据，后续才可使用上述命令。
