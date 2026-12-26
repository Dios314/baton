# Always-on Agent

独立的单机多项目运行时。Go 服务持续接收事件，只在需要处理事件时调用模型。Session 随时可以结束。每次运行从项目恢复目标、记忆、工作材料、问题答复和外部操作回执。

**版本 0.1.0** · Linux / WSL2 · Go 1.25 + SQLite · Bubble Tea 终端客户端。程序自身无需平台账号、SDK 或守护进程。

## 本地运行

安装 Go 1.25、支持 CGO 的 C 编译器和 Make。已有 8787 服务时，在仓库根目录执行 `make tui` 即可。首次使用可在两个终端分别运行以下命令。

```sh
# 终端一，启动后端。默认监听 127.0.0.1:8787
make serve

# 终端二，连接到运行中的后端
make tui
```

构建后直接运行 `./bin/alwayson-tui`。可用 `-server http://主机地址:8787` 指向其他可信服务。终端只访问 HTTP API，按 `q` 退出不会中断服务。客户端每两秒刷新当前页面，断开后自动重连。后端单独管理项目数据，避免对同一个目录再次启动服务。

| 按键 | 操作 |
|---|---|
| `p`、`t` | 选择项目、线程。按 `n` 新建，按 Enter 进入。线程首次收到事件后持久化 |
| `1`、`i` | 回到对话、输入消息，Enter 发送，Esc 取消 |
| `d`、`a` | 在对话中触发离线报价、回答问题。方向键选择，空格切换多选，Enter 确认 |
| `2`、`3` | 查看所有问题、定时跟进。跟进页按 `n` 安排新提醒，如 `15m` |
| `4`、`5`、`6` | 打开文件、执行记录、长程任务。Enter 查看详情，Esc 返回 |
| `s`、`x` | 暂停或恢复项目，关闭选中问题或取消选中跟进、任务。需确认 |
| `?`、`r` | 查看帮助、刷新。若提示提交失败，`r` 重试原请求，Esc 放弃 |

想试分段任务，可用 `make serve ARGS=-long-work` 启动服务。然后在终端按 `6`、`n` 创建任务。离线演示按两步写文件，保留预填的 `DEMO_COMPLETE` 验收字符串。失败任务核实回执后可按 `y` 重试。

| 目标 | 命令 |
|---|---|
| 仅构建后端与终端 | `make server terminal` |
| 终端交互回归 | `make tui-e2e`，需要 tmux，使用临时项目 |
| 可选 Web 控制台 | `make run` 后打开 [本地控制台](http://127.0.0.1:8787)。构建 Web 需要 Node.js 24 与 npm |
| 指定数据目录和端口 | `./bin/alwayson -data ./data -addr 127.0.0.1:8787` |
| 开启可选长程执行 | `./bin/alwayson -long-work` |
| 开发前端 | 启动后端后执行 `npm --prefix web ci` 和 `npm --prefix web run dev` |
| 静态分析与竞态检查 | `make test` |
| 浏览器回归 | `CHROMIUM_PATH=/path/to/chromium make e2e`，临时服务会自行关闭 |

默认使用离线演示器。它能回显消息、处理示例报价、触发提醒和演示分段执行。要处理通用自然语言任务，配置下文的模型端点。特权模式仅供本地、可信的单用户环境，默认只监听回环地址。需要局域网预览时，确保宿主未配置真实模型和外部工具，执行 `./bin/alwayson -addr 0.0.0.0:8787 -data data/preview`，浏览器使用主机的实际 IP。所有能访问该端口的人均可查看和修改演示数据。不要将它暴露到公网。

## Web 控制台演练

1. 新建项目，填写名称和目标。在「收件箱」输入框下方选择「报价演示」，系统收到模拟 T42 报价，生成问题卡。本轮运行随即结束。
2. 在左侧「对话线程」旁点加号，新建一个线程发送消息。手机上先打开左上角菜单。可停止服务，再用相同数据目录重启。主线程里的问题仍然可见。
3. 回到主线程，选择「只计货款 8800 元」并提交。含运费 9150 元是推荐选项，系统不会自动采用。
4. 在回复中预览并下载 `comparison.csv`，比较金额为 8800 元。点文件名查看完整内容，最后一列是答复 ID。再次报价会更新同名文件，只有生成当前版本的回复显示文件卡。「执行记录」可以追溯事件和处理结果。
5. 可在「定时器」添加跟进，或在等待回答时暂停、导出、停止旧实例。用另一个数据目录启动后导入，核实旧实例已停止再接管。

## 接入真实模型与工具

模型适配器使用非流式 Chat Completions 请求和函数工具调用。宿主提供完整 HTTP 端点及模型名。下面的地址是本地接入示例，模型服务需另行提供。

```sh
export ALWAYSON_CHAT_URL=http://127.0.0.1:8000/v1/chat/completions
export ALWAYSON_MODEL=your-model-id
# 需要认证时由宿主注入 ALWAYSON_API_KEY
./bin/alwayson
```

- 两个变量同时设置才会启用模型。更换它们并重启服务即可切换会话实现。配置作用于本宿主的全部项目。一次 Run 最多发出 10 次模型请求，超时 115 秒。没有事件时模型调用数为零。
- 模型可直接调用 `read_file`、`write_file`、`set_timer`、`cancel_timer`、`ask_user`、`silent`。前四种管理项目材料和安排，后两种提交本轮结果。普通文本回复写入 Outbox。模型可以在提问前先写工作条目。项目约定应写入 `AGENTS.md`。
- 可选 `ALWAYSON_TOOL_URL` 是宿主对外操作的 HTTP POST 接口。`ALWAYSON_TOOL_KEY` 与模型密钥分开。启用后提供 `invoke` 工具。服务把稳定的 `operation_id` 同时放进 `Idempotency-Key` 请求头，正文含 `key`、`thread_id`、`args` 与 Run 标识。对端应按操作 ID 去重，成功时返回非空回执。接口不自动获得主机 shell。
- 请求发出前先保存操作意图。回执不明确会标记 `unknown` 并隔离相应事件。核实外部实际结果后用 `/operations/{op}/reconcile` 写入已观察的成功回执，再重试事件。不要在未核实前换一个键重做同一动作。
- 密钥来自环境变量。项目内容、工具参数及回执可能发送给配置的模型，且会随导出迁移。把秘密保留在宿主连接器，勿放进工作文件、模型输入或回执。

## 如何组织代码

| 位置 | 职责 |
|---|---|
| `cmd/alwayson` | 参数、模型与连接器装配、回环监听、优雅停机 |
| `cmd/alwayson-tui`、`internal/tui` | Bubble Tea、Bubbles、Huh、Lip Gloss 终端工作台与 HTTP 客户端 |
| `internal/core/store.go`、`files.go`、`archive.go` | 每项目状态库、不可变文件、逻辑快照与冻结导入 |
| `internal/core/events.go`、`runtime.go` | 输入去重、执行租约、上下文、状态提交、恢复 |
| `internal/core/timers.go`、`questions.go`、`outbox.go`、`tools.go` | 定时器、异步提问、投递、特权工具与回执 |
| `internal/core/work.go` | 默认关闭的长程工作扩展 |
| `internal/agent` | 离线演示、真实模型 HTTP 适配器和工具调用 |
| `internal/httpapi` | 多项目宿主、HTTP 路由及测试 |
| `web` | React、Ant Design、Ant Design X、TanStack Query、Papa Parse、Vite 与浏览器测试 |

[原设计和验收编号](docs/design/DESIGN.zh-CN.md) · [HTTP 使用与迁移](docs/API.md) · [验收覆盖及边界](docs/TESTING.md)

## 数据与恢复

每个项目使用 `data/<project_id>/.runtime/state.sqlite` 与 `.runtime/objects/`。SQLite 中的逻辑记录与文件指针是权威状态。根目录的 `project.json`、`goal.md`、`memory/`、`work/`、`inputs/` 和 `artifacts/` 是可读视图。编辑请走 API 并带项目版本号。视图出现未登记修改时，先备份修改内容并处理冲突，避免直接覆盖运行目录。

每个项目同一时刻只允许一个有效执行者，各项目可并发处理。进程退出后，重新打开项目会恢复被中断的事件并核对未完成操作。普通错误最多自动尝试三次，之后通过执行记录手动重试。持久化的通知队列默认投递到本地项目动态。暂停期间仍可接收入站事件和答案，已发出的外部请求仍需核实结果。

当前支持可信单机项目、文本文件和本地通知。大型二进制资料、内建邮件或企业聊天连接器、多机分布式调度、角色与审批均不在此版本范围内。备份和迁移使用 API 导出的 ZIP，避免在运行时单独复制 SQLite 文件。
