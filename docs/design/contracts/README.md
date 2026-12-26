# 接口约定

所有结构示例采用 JSON Schema Draft 7。Schema 校验结构，跨记录、跨版本与并发约束由运行时负责。字段名为提案，v1 坚持仅有一个项目写入者，并允许换模型、换会话。

| 文件 | 所在边界 | 示例 |
|---|---|---|
| project.schema.json | 可携带项目描述 | example-project/project.json |
| event.schema.json | 已完成路由的内部事件 | tests/mail-event.json、stale-event.json、answer-event.json |
| ask-user.schema.json | Agent 调用 ask_user | tests/ask-user.json |
| answer.schema.json | 人提交一张问题卡 | tests/answer.json |
| run-proposal.schema.json | 一轮结束时的结构化提议 | tests/silent-example.json |

## 如何实现 ask_user

- Agent 通过工具调用 `ask_user(input)`。工具适配器归一为 `{outcome: "ask", request: input, changes: [...], timers: [...]}`。必须先成功提交问题卡、恢复点与发件箱记录，才能结束本轮。发送请求不会在进程内阻塞等人回答。
- 使用稳定的问题键 `(project_id, thread_id, input.key)`。同键同内容返回既有卡片，同键不同内容返回冲突。问题依赖的输入或关键要求变化时，让旧卡失效并使用新的业务版本。
- 问题 ID 在卡内唯一，选项 ID 和标签在题内唯一。单选题至多标记一个推荐选项。`allow_other` 省略时为 true。必答题缺少答案则保留草稿，不能提交有效答复。非必答项可以不填，需区分明确选择和缺失。
- 单选题选一个有效 ID 或用允许的自由文本替代。多选题允许多个有效 ID，允许补充时也可附带文字。纯文本题只接受非空文字。自由文本由新会话解释，未明确时可追问。普通聊天回复只进入消息线程，需绑定具体问题后才能作为正式答案。
- 在原线程渲染问题卡，展示上下文、题目、推荐理由和相关附件。卡片返回一次有效答复。问题关闭、过期或被新版本替代后，保留记录与未解决的工作。只有依赖该回答的工作进入等待。无关事件可正常处理。

## 问题卡状态与投递状态

| 对象 | 状态与转换 |
|---|---|
| Question | open → answered / dismissed / expired / superseded。终态保留，重新提出使用新键 |
| Work | ready → running → waiting_human。有效答复入箱后唤醒，在推进工作前重查版本。争议或缺失可转为 blocked |
| Delivery | pending → delivered / retry / unknown / failed。发送失败时复用原卡，不创建另一条业务问题 |

`POST /projects/{id}/questions/{question_id}/answer` 要求请求去重键，路径和正文 ID 必须相同。将问题从 open 改为 answered、保存答复与写入恢复事件属于同一事务。重复相同请求返回原结果。并发异答、版本不符或已失效返回冲突。答复事件按问题 ID 与版本去重，携带 answer_id。用 `POST /projects/{id}/questions/{question_id}/dismiss` 关闭问题。

恢复时核对问题所绑定的业务输入版本和线程工作版本。与该决定无关的其他线程更新不使答案失效。过期答复保留为历史，不能推进新版本。补充的回答仅作用于当前问题，用户另有明确长期要求时才写入长期记忆。

## 特权工具的约定

V1 固定为 privileged。工具可直接执行，缺少业务信息时才需要向人发问。工具的外部影响、重复请求和错误恢复靠操作记录处理。项目快照中的 `simulation` 是样例导出用途标记，表示本包不连接真实服务。

## 与参考交互的关系

借鉴 Multica 的问题卡交互，包括结构化选项、推荐项、自由补充、原线程答复和新一轮运行。独立纯文本题、必填缺口保护、工作版本一致性与跨模型恢复是本设计的产品选择。系统可独立部署。
