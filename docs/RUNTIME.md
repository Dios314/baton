# 会话配置

环境、技能包、工具声明和执行配置都属于项目。每次领取事件时，Baton 在同一个数据库事务中选定本轮配置。执行器启动前解析宿主依赖并准备一次性材料目录。任务交付后销毁临时材料目录。Bash 脚本执行沿用原有独立环境，脚本开发和修复会话使用项目配置。

## 工作目录与交接材料

用户级守护进程不切换全局目录。每个项目保留自己的状态和任务队列。已绑定项目的 Agent 和业务 Bash 子进程以对应的真实目录为 cwd，`BATON_WORKSPACE` 指向该目录。未绑定项目沿用受管临时目录。每次执行前检查绑定目录的身份，目录消失或被替换时本轮报错，恢复目录或重新绑定后再核对重试。Bash 候选脚本的自测仍使用独立临时目录。

`BATON_ROOT` 指向本轮材料目录。受管的 `.alwayson/turn.json`、原生指令、Skill、附件和交付物留在这里。平台不向仓库写入新的控制文件或覆盖其中的 `AGENTS.md`。在真实仓库中的文件操作立即生效，失败时不会自动回滚。用 Git 维护源码和历史。受管材料继续由 Baton 提交、检查和恢复。主机路径绑定不上送快照，导入项目后核对目标路径再绑定。特权模式下只接入可信仓库和工具。

## 用法

使用已接入原生 CLI 的本机 API。下面的命令只修改示例项目，不触发模型调用。可用 `baton agents` 查看已安装的执行器。

按需发现由宿主在单独的临时目录内完成，无用户提示词。Codex 读取 app-server 的 `model/list` 和 `account/rateLimits/read`，模型查询可回退到 `debug models`。Claude Code 使用 `list_models` 控制请求。CodeBuddy 和 Qoder CLI 读取 ACP 会话返回的模型及选项，必要时使用 CLI 的帮助或模型输出。agy 读取 `models`、`--help` 与 `usage --json`。底座的帮助只说明命令行可接受的通用层级。探测不运行项目任务，不会在项目中持久化额度或原始账号回复。底座 CLI 本身可能访问网络、写入自己的缓存。

```sh
p=sample
baton project create "$p" --title 示例 --goal '按项目约定发布版本' --agent codebuddy
baton env set "$p" STAGE test
baton profile put "$p" dev '{"provider":"codebuddy","model":"deepseek-v4.1-flash","effort":"max","instructions":["goal.md"]}'
baton profile use "$p" dev
baton profile inspect "$p"
```

给配置绑定已有的技能目录和本机安装的 MCP 服务。将示例命令替换为宿主实际提供的服务程序。

```sh
baton skill install "$p" ./release --version 1.0.0
baton skill bind "$p" dev release
baton mcp add "$p" docs '{"command":"docs-mcp","args":["--stdio"],"env":{"API_TOKEN":"${secret.DOCS}"}}'
baton mcp bind "$p" dev docs
baton profile inspect "$p" dev
```

`ready` 为真表示找到了 Provider、所需指令文件、引用的宿主变量和本机 stdio 命令。预检不会发起网络连接、启动 MCP 或调用模型。`missing` 逐项指出缺失的依赖。启动前的依赖错误会保留在运行记录中。补齐后用 `baton event retry PROJECT EVENT_ID` 重试。

- `env list` 仅返回键名，`env unset` 删除一个键。项目环境覆盖继承值，Profile 的 `env` 再覆盖项目值。Baton 身份、CLI 路径、HOME、PATH 等保留项不可覆盖。
- `profile put` 整体替换配置。可设置 `provider`、`model`、`effort`（输入也接受 `reasoning`）、`env`、`instructions`、`skills`、`mcp`。最后三项是有序名称数组。指令指向已有受管文本文件。显式指定的 Provider 优先，省略时跟随 `project agent`。指定推理强度时需要同时指定支持它的 Provider。
- `profile clear` 停用配置并保留项目环境和内置技能。`profile remove` 删除未启用的配置。使用 `skill unbind` 或 `mcp unbind` 解除引用后才能删除对应资源。
- `skill install` 上传含非空 `SKILL.md` 和配套资料的目录。可用 `--name` 指定名称，`--version` 指定版本标签。每包最多 256 个普通 UTF-8 文件，共 1 MiB。重装同名包会影响下轮会话。运行回执记录实际版本和内容摘要。项目不维护已覆盖的旧包，需回滚时重新安装或使用更早的快照。
- `mcp add` 接受 stdio 的 `command / args / env` 或 Streamable HTTP 的 `url / headers`，可显式提供 `type`。不接受 URL 内的认证信息或查询参数。配置更改不会覆盖厂商 CLI 的全局文件。
- 所有配置写命令支持 `--revision N`。使用项目版本检查并发更新。项目冻结或运行中不可修改配置。`profile inspect` 和四种 `list` 命令在会话中省略项目时使用当前项目。

## 在终端管理项目环境变量

先在仪表盘用 `p` 选中项目，回到首页按 `e`。页面只读取变量名。项目层的值是新会话的默认值。如果活动 Profile 也定义了同名变量，Agent 会使用 Profile 的值。在 `g` 里切换配置可以改变这些覆盖项。环境页只改项目层。

1. 按 Enter 解锁。已有值默认用固定长度的掩码显示，选中一行按 `v` 可查看或隐藏保存的内容。密钥只会显示为 `${secret.NAME}` 等引用。避免在共享终端中解锁。
2. 按 `n` 添加，选中已有行按 Enter 修改，按 `d` 删除。用 Tab 或 Enter 从键名移到值，按 `Ctrl+O` 切换输入框显隐，`Ctrl+U` 清空当前字段。在空白新增表单的键名字段可以粘贴多条 `KEY=value`。已有输入或正在修改旧变量时，键名字段会拒绝整条赋值，保留当前草稿。在值字段中粘贴 `a=b` 只表示一个值。
3. 按 `b` 切换到批量编辑。这里会明文显示项目保存的配置。终端支持焦点事件时，切换到其他窗口会暂时隐藏批量内容。每行填写 `KEY=value`，可以留空行、写 `#` 注释、使用引号或 `export` 前缀。解析器不会执行命令。`Ctrl+D` 把编辑结果放回逐条草稿，`Ctrl+S` 直接保存。批量文本代表完整的项目配置，删除一行会移除对应的键。需要多行值或文本无法无损往返时，使用逐条模式。
4. 按 `s` 或 `Ctrl+S` 保存草稿，成功后自动锁定。`Esc` 返回，`r` 重新读取。丢弃修改前按 `y` 确认或 `n` 取消。重复键、保留名、错误的密钥引用或格式错误会阻止写入。项目正忙或版本已变化时先核对最新状态再提交。保存只影响之后启动的 Agent。独立 Bash 不继承这些变量。

若连接旧版服务，可通过相同的入口查看键名、添加、覆盖或删除单个变量。旧服务无法读取原值或原子替换整组配置，编辑时须输入完整的新值。

## 密钥和迁移

在启动 batond 的进程环境中提供 `BATON_SECRET_DOCS`，项目只写 `${secret.DOCS}`。HTTP 认证可用 `{"url":"https://example.org/mcp","headers":{"Authorization":"Bearer ${secret.DOCS}"}}`。宿主变量只在每轮解析时按名称读取。变更宿主进程环境需要重新启动服务。每个 Agent 子进程只收到声明的目标值，不继承 `BATON_SECRET_*`。

项目配置和技能内容随 `project export` 一起进入 ZIP，清单在 `.baton/runtime.json`。同一份声明还保存在逻辑快照中。导入时两者必须相符。旧版未配置运行环境的项目可照常导入。使用 `profile inspect` 核对新宿主依赖后，再按迁移流程接管。

**普通配置值、文件和工具参数按原文保存。** 不要在名称、普通值、URL、命令行参数、Skill、回复、日志或交付物中填写密钥。对常见敏感键的检查只能覆盖一部分误操作。平台按宿主用户权限执行 Agent 和 MCP。导入外部项目后先审查配置、命令和脚本，再激活。Baton 不隔离 Agent 自行启动的子进程。

## 原生适配

| 执行器 | 工作指令 | 项目技能 | MCP |
|---|---|---|---|
| CodeBuddy | `CODEBUDDY.md` | `.codebuddy/skills` | `--mcp-config` |
| Claude Code | `CLAUDE.md` | `.claude/skills` | `--mcp-config` |
| Qoder CLI | `AGENTS.md` | `.qoder/skills` | `--mcp-config` |
| Codex | `AGENTS.md` | `.agents/skills` | 绑定 MCP 时使用临时 `CODEX_HOME/config.toml` |
| agy | `.agents/rules/baton.md` | `.agents/skills` | `--add-dir` 和临时 `.agents/mcp_config.json` |

Codex 在临时配置中合并已有用户配置，保留其他 MCP，同名时使用项目声明，并链接已有的登录文件。其余 CLI 也可能加载自身的本机配置，冲突优先级依厂商而异。Baton 的运行详情只列出平台注入项。内置 `baton` 始终可用，`BATON_SKILL_PATH` 保留兼容路径，`BATON_NATIVE_SKILL_PATH` 指向原生位置。

## 验证

`make e2e` 使用本地替身执行五种 Provider，覆盖完整 CLI 请求、原生文件和参数、配置切换、密钥缺失、Bash 隔离和快照迁移。测试不依赖厂商账号。实际 MCP 工具可用性还受 CLI 版本、登录和服务自身的影响。
