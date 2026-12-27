# Baton 验收与边界

`make test` 执行静态分析、Go 功能测试和竞态检查。`make e2e` 包含 `cli-e2e`、`recovery-e2e` 和 `tui-e2e`。以下默认测试使用隔离目录和本地模拟程序。真实 CLI 验证需要单独设置文末的环境变量，可能消耗额度。

## 离线回归

需要 Go 1.25、CGO 编译器及已准备好的依赖。`make cli-e2e` 构建 `batond` 和 `baton`，用 Python 3、Bash、临时目录和模拟执行器运行 `tests/cli_e2e.py` 与 `tests/session_e2e.py`。`make tui-e2e` 额外需要 tmux，启动 `baton-tui`。`make recovery-e2e` 验证长程恢复。

### SQLite 任务调度与崩溃恢复

`python3 tests/tasks_e2e.py` 使用临时目录、回环端口和模拟 Codex CLI。测试会强制结束自己启动的独立守护进程，重新打开同一数据库，确认任务重新领取、旧提交被拒，旧 CLI 和同组子进程不会继续工作。还覆盖依赖优先级、退避、问题卡、阻塞、预留窗口、工作材料和旧分段会话的正常收尾。用 `make all` 构建后可单独执行。

Linux 运行开发会话和 Bash 脚本时用 `/bin/sh` 在每次运行的独立进程组中监听守护进程的管道。守护进程异常退出时，组内的进程会收到终止信号。自行创建新会话或切换进程组的外部程序可能继续运行。重试前仍需检查工作区及外部操作回执。

### 会话工具验收要点

1. 在临时端口核对 `baton skill show`、`GET /skill` 与两份会话 Skill 内容一致。`baton context` 应与 `.alwayson/turn.json` 的事件和运行 ID 一致。核对[注入变量](CLI.md#agent-会话工具)的两套名称、`BATON_API` 优先级及旧 `ao` 入口。
2. 模拟 CLI 写材料后调用 `question ask`。确认退出前已能查卡和材料，迟到的最终回复不产生第二条消息。重启后用 `question get` 和 `question answer` 核对新会话取得实际选择。相同答复只产生一个答复 ID。
3. 检查普通回复与静默提交、分段检查点与验收、脚本问题恢复和同项目排队。核对 `outbox list` 内部消息与 `operation list` 的外部回执，分别测试重复动作和不同内容冲突。旧 JSON 保持 `alwayson` 字段，脚本自测仍输出 `ALWAYSON_OK`。

## 用例索引

| 设计用例 | 主要自动测试 | 实际验证 |
|---|---|---|
| A01、A02 | `TestA01A02IdleDedupeAndColdScan` | 未来安排不触发模型，重送 100 条、异文冲突、重启恢复 |
| A03、A04 | `TestA03A04ThreadOrderLeaseFencingAndPause` | 同项目顺序运行、旧租约拒绝、暂停仍可收事件。每轮领取一个事件 |
| A05、A06 | `TestA05A06Timers`、`TestCalendarDST`、`TestReplyDuringModelAndLatestProjectRevision` | 补发合并、取消、迟到抑制、夏令时及推理期间消息先到 |
| A07、A09、A10 | `TestA07A09A10AskAcrossRestart`、`TestQuoteHTTPTransfer` | 新会话读取目标与记忆、等待时推进其他线程、15 个并发答复收敛、报价 CSV 对照 |
| A08、A12 | `TestA08A12Operations`、`TestTimerAndHostOperation` | HTTP 连接器、幂等键、回执隔离、重启核对、CLI 结果中的定时跟进 |
| A11 | `TestA11InvalidAndSuperseded`、`TestQuestionExpiryAndReminder` | 版本过期、缺必填、撤销、输入变更、过期提醒、组合题 |
| A13 | `TestA13DeliveryIndependent` | 模拟出站失败、重试成功，未重新执行模型 |
| A14 | `TestA14FrozenTransfer`、`TestQuoteHTTPTransfer` | 损坏归档拒绝，第二个数据根默认冻结，确认后按原问题恢复 |
| A15 | `TestA15WorkOptionalPriorityRecoveryAndAcceptance`、`TestWorkStops`、`TestLongWorkHTTP` | 默认关闭长程扩展运行核心测试。开启后检查优先级、交付物、停止条件、人机交接和重启 |
| 常驻调度 | `TestServeIndependentSchedulingAndDelivery`、`TestOutboxRechecksExpirationAndRequiresReceipt` | 挂起推理时入队定时事件、提醒与过期。挂起投递时继续处理事件。投递前再查有效期，空回执进入未知状态 |
| 外部写入恢复 | `TestCrashQuarantinesUnconfirmedWriteBeforeModelRetry`、`TestUnconfirmedToolBlocksOnlyItsEvent` | 模拟回执落盘前中断。自动与手动重试均被拦截，核对后恢复原任务，其他线程照常处理 |
| CLI 接入 | `TestFiveCLIs`、`TestCLIStopsOnBadResult` | 五种命令参数、输入材料、临时环境、输出解析、会话元数据、异常退出及非法文件拒绝 |
| 命令行 | `go test ./cmd/ao`、`make cli-e2e` | 客户端各命令及 HTTP 直通，验证连接中断不重发、失败退出码、二进制管道。编译两端程序，使用真实 Bash 和模拟 Codex，检查首次开发、重复键、故障修复、版本查询、定时器和快照迁移 |
| 脚本交接 | `TestScriptQuestionColdHandoffAndTimer`、`TestScriptWaitingAndDisable`、`TestScriptAnswerMustMatchCurrentInputs` | 人工提问、重启答复、拒绝用过期答复执行新版本、同脚本排队、独立脚本运行、停用、取消定时器、迁移后按原版本执行 |
| 脚本失败 | `TestScriptRepairLimitAndManualReplay`、`TestBashValidationAndFencing`、`TestScriptPauseDoesNotReplay` | 已知非零退出、限次修复、自测不通过、人工核实重试、脚本变更、输出截断、隔离演示入口，验证超时和暂停不自动重放 |
| CLI 恢复 | `TestInterruptedExternalRunRequiresExplicitRetry`、`TestMissingAndTimedOutCLI`、`TestPauseCancelsAndFencesCLI` | 崩溃重开、程序缺失、超时、暂停、执行中禁止切换、人工重试 |
| 失败回执 | `TestFailedCLIReceipts`、`TestIncompleteOrFailedStreamCannotCommit` | 五种 CLI 的模拟错误、截断 JSONL 或数组、结构化错误、零用量与缺失用量、迟到的成功事件 |
| 检查点 | `TestControlFileValidation`、`TestPlainCheckpointsRequireEvidence` | 非法字段、类型、尾部内容、多个控制文件，纯文本申请完成时交付不合格须继续 |
| 材料校验 | `TestUnsafeWorkspaceIsNotRecovered` | 软硬链接、超限、非法编码、保护文件被改、删除输入及嵌套目录均不能生成草稿 |
| 失败后交接 | `TestRejectedAnswerDraftHandoff` | 答复后检查点失败，重开服务，隔离其他线程，保护人工编辑与删除，换 CLI 验收，拒绝重复重试 |
| 连续故障 | `TestDraftSurvivesMigrationAndRetryFailure` | 两次损坏控制文件，中途迁移存储，再模拟进程异常退出。最后一次重试采用最新合规草稿，只发布一次 |
| 40 步长程恢复 | `make recovery-e2e` | 真实后端进程与模拟 CLI。第 7、33 步损坏检查点，迁移项目，在第 16 步等待答复时重启。两次各并发重试 20 次，再核对 20 份重复答复。验收 43 次会话、41 个已消费事件、40 条有序记录和两条通知 |
| 双入口 | `TestListenNetwork`、`TestDistinctProjectRoots`、`TestLocalAgentsAreSeparate` | 真实 CLI 只接受本机访问，检查来源与 Host，拒绝重叠目录与符号链接别名 |
| 跨会话交付 | `TestCheckpointQuestionAndModelHandoff` | 使用临时 CLI 脚本，跑完整 HTTP、进程和存储链路。拒绝未达标的草稿，提问后切换 CLI，重开同一目录，核对重复答复、最终 CSV 与文件摘要 |
| 终端 | `make tui-e2e`、`TestReconnectAndIgnoreOldRead`、`TestAmbiguousRetryRetainsInputKey` | tmux 真实终端运行客户端，创建项目、问答、切换线程、缩至 46 列阅读 CSV、安排和取消提醒、完成两步交付。另测切换 CLI 后手动重试失败事件、重连、过时响应丢弃、原键重试和终端控制字符过滤 |
| API 与终端入口 | `TestAPIOnly`、`TestServerFromEnv`、`TestNoInstanceFallback`、`make tui-e2e` | 静态路径返回 404，API 可用。核对默认地址、环境变量、显式单入口和拒绝重定向。按 2 查看问题，按 a 或 Enter 回答 |

## 可选真实 CLI 验证

在运行后端的同一系统用户下先安装并登录各 CLI。请勿将以下变量长期导出。三项测试都会新建临时项目，只使用合成任务。

```sh
ALWAYSON_LIVE_AGENTS=codex,claude,qodercli,codebuddy,agy \
  go test -count=1 -timeout=150s -v -run '^TestLiveCLI$' ./internal/agent
ALWAYSON_LIVE_HANDOFF=1 \
  go test -count=1 -timeout=270s -v -run '^TestLiveHandoff$' ./internal/agent
ALWAYSON_LIVE_RECOVERY=1 \
  go test -count=1 -timeout=550s -v -run '^TestLiveCodeBuddyRecovery$' ./internal/agent
```

第一项逐家校验读取随机标记、写入交付文件、Outbox 投递及运行元数据。第二项让 Codex 产出草稿并提问，关闭并重开项目存储，把执行器切换到 Claude Code，重复提交同一个答复，再检查最终文件、检查点和运行次数。

第三项调用两次 CodeBuddy 的 `deepseek-v4.1-flash`。第一轮生成 Go 源码后，测试脚本故意截断检查点。断言草稿可读、正式文件不可见、失败回执完整。随后关闭源存储，将快照导入新目录，以独立会话复核。断言源码字节完全一致且只提交一次。可用 `ALWAYSON_LIVE_EXPORT` 指定尚不存在的 ZIP 文件保存最终项目，其中含有运行与会话记录。此项验证恢复链路，生成代码的功能须另行测试。

## 范围说明

- 重启、过期和回执丢失测试采用独立临时目录、可控时钟、注入中断记录和模拟服务。未做跨物理机故障或长期负载测试。
- 本地投递凭据代表消息进入项目动态。对外通知渠道需实现支持通知 ID 去重的 `Sink`。外部写工具与用户通知各有独立记录。
- 默认会话每次从项目冷启动。大文本按需读取。模型返回格式不匹配、预算耗尽、服务不可用会留下错误记录。查看运行明细后再决定是否重试。
- 记忆删除移除当前视图和后续上下文，历史文件版本仍可随备份导出。项目只接受自己生成的可信快照。
- 设计中提及的外部渠道自动重放、通知偏好与静默时段、通用语义评估还需要各自的业务适配。
