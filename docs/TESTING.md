# 验收与边界

`make test` 执行静态分析、Go 功能测试和竞态检查。`make e2e` 构建控制台并启动临时 Go 服务执行 Chromium 脚本。测试均使用隔离目录，未连接付费模型、邮箱或真实写入服务。

| 设计用例 | 主要自动测试 | 实际验证 |
|---|---|---|
| A01、A02 | `TestA01A02IdleDedupeAndColdScan` | 未来安排不触发模型，重送 100 条、异文冲突、重启恢复 |
| A03、A04 | `TestA03A04ThreadOrderLeaseFencingAndPause` | 同项目顺序运行、旧租约拒绝、暂停仍可收事件。每轮领取一个事件 |
| A05、A06 | `TestA05A06Timers`、`TestCalendarDST`、`TestReplyDuringModelAndLatestProjectRevision` | 补发合并、取消、迟到抑制、夏令时及推理期间消息先到 |
| A07、A09、A10 | `TestA07A09A10AskAcrossRestart`、`TestQuoteHTTPTransfer` | 新会话读取目标与记忆、等待时推进其他线程、15 个并发答复收敛、报价 CSV 对照 |
| A08、A12 | `TestA08A12Operations`、`TestChatToolLoopAndSessionReplacement` | 工具直接执行、未知回执隔离、重启核对、模拟 HTTP 模型切换 |
| A11 | `TestA11InvalidAndSuperseded`、`TestQuestionExpiryAndReminder` | 版本过期、缺必填、撤销、输入变更、过期提醒、组合题 |
| A13 | `TestA13DeliveryIndependent` | 模拟出站失败、重试成功，未重新执行模型 |
| A14 | `TestA14FrozenTransfer`、`TestQuoteHTTPTransfer` | 损坏归档拒绝，第二个数据根默认冻结，确认后按原问题恢复 |
| A15 | `TestA15WorkOptionalPriorityRecoveryAndAcceptance`、`TestWorkStops`、`TestLongWorkHTTP` | 默认关闭长程扩展运行核心测试。开启后检查优先级、交付物、停止条件、人机交接和重启 |
| 控制台 | `TestBrowser` | 1280 与 390 像素，建项目、提问、空答校验、刷新恢复、选择货款、暂停恢复、关闭问题、查看记录、切换线程收发消息、核对 CSV 预览和同名更新后的下载内容 |

## 范围说明

- 重启、过期和回执丢失测试采用独立临时目录、可控时钟、注入中断记录和模拟服务。未做跨物理机故障、真实第三方提供商或长期负载测试。
- 本地 UI 的投递凭据代表消息进入项目动态。对外通知渠道需实现支持通知 ID 去重的 `Sink`。外部写工具与用户通知各有独立记录。
- 默认会话每次从项目冷启动。大文本按需读取。模型返回格式不匹配、预算耗尽、服务不可用会留下错误记录。查看运行明细后再决定是否重试。
- 记忆删除移除当前视图和后续上下文，历史文件版本仍可随备份导出。项目只接受自己生成的可信快照。界面依赖项按锁文件安装，Vite 会提示主 JS 包超过 500 kB，当前构建的浏览器路径已实测。
- 设计中提及的外部渠道自动重放、通知偏好与静默时段、通用语义评估还需要各自的业务适配。
