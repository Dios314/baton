# 用 Baton 验收 Baton

Baton 平台默认将自举开发派发给 Codex（`codex`），使用 `gpt-6.3-astra` 和 `max` 推理强度，由平台 Bash 独立验收。只配置自举项目，宿主默认值和普通项目保持不变。

## 配置自举项目

在开发者终端将 `BATON_API` 指向已接入 Codex 的 Baton 实例。宿主需有 Bash、Python 3、Make、Go 1.25、C 编译器和预热的 Go 模块缓存。先确认 `bash` 为真、`codex` 可用，并核对 `gpt-6.3-astra` 支持 `max`。

```bash
baton health
baton agents
baton models codex
```

新建自举项目后，按当前项目版本启用 `dev` 配置。已有自举项目可跳过创建命令，在项目空闲时调整配置。

```bash
p=baton-dev
baton project create "$p" --title Baton --goal '交付可重放的候选源码和验证记录' --agent codex
field() {
  python3 -c 'import json,sys
print(json.load(sys.stdin)[sys.argv[1]])' "$1"
}
rev=$(baton project status "$p" | field revision)
baton profile tune "$p" dev --revision "$rev" --agent codex --model gpt-6.3-astra --effort max
baton profile inspect "$p" dev
```

确认预检结果中 `ready` 为真。启用配置会更新项目版本，上传源码前需重新读取。

## 导入可信源码

在已授权的仓库根目录先用 `git ls-files` 审查清单，排除凭据和二进制。下例读取跟踪文件的工作区内容，包含未提交的修改，跳过已删除文件。新增文件需先纳入 Git 跟踪。平台只收到显式上传的 UTF-8 路径映射，单文件上限 2 MiB，不包含 Git 历史。

```bash
review=$(mktemp -d)
rev=$(baton project status "$p" | field revision)
python3 - > "$review/source.json" <<'PY'
import json, pathlib, subprocess, sys
files = {}
for name in subprocess.check_output(["git","ls-files","-z"]).decode().split("\0")[:-1]:
    path = pathlib.Path(name)
    if path.resolve() != path.absolute():
        raise ValueError(name)
    if path.exists():
        files[name] = path.read_bytes().decode("utf-8")
sys.stdout.buffer.write(json.dumps(files, ensure_ascii=False).encode("utf-8"))
PY
baton file put "$p" inputs/source.json --file "$review/source.json" --revision "$rev"
```

## 派发与交付

下面的事件会按已启用的 `dev` 配置调用真实 Codex。按需修改任务，每个新事件使用新的来源编号。

```bash
eid=$(baton event send "$p" '{"source":"dev","source_event_id":"docs-1","thread_id":"main","type":"user.message","payload":{"text":"读取 inputs/source.json 路径映射，只在 README.md 增加指向 docs/SELFHOST.md 的自举链接。保留其他文件，将完整映射写入 artifacts/candidate.json，在 work/notes.md 记录改动，提交后结束。"}}' | field event_id)
baton event wait "$p" "$eid"
baton file get "$p" work/notes.md
```

确认事件成功后审查候选差异，尤其是 Makefile 和可执行代码。临时目录无法隔离恶意代码，只对可信快照运行下一步。

```bash
read_file() {
  baton file get "$p" "$1" | python3 -c 'import json,sys
sys.stdout.buffer.write(json.load(sys.stdin)["content"].encode())'
}
read_file artifacts/candidate.json > "$review/candidate.json"
diff -u <(python3 -m json.tool --sort-keys "$review/source.json") <(python3 -m json.tool --sort-keys "$review/candidate.json")
```

## 用平台 Bash 验收

在开发者终端首次发布并运行。已有同名脚本时先用 `baton script get "$p" selfhost` 查版本，更新时加 `--version` 和当前版本号。

```bash
baton script put "$p" selfhost --file scripts/selfhost.sh --timeout 300
baton script run "$p" selfhost --stdout > "$review/selfhost.json"
read_file artifacts/selfhost.json | cmp - "$review/selfhost.json"
python3 - "$review" <<'PY'
import hashlib, json, pathlib, sys
root = pathlib.Path(sys.argv[1])
r = json.loads((root / "selfhost.json").read_bytes())
assert r["ok"] and r["source"] == "artifacts/candidate.json"
assert r["sha256"] == hashlib.sha256((root / "candidate.json").read_bytes()).hexdigest()
print(r)
PY
```

核对后请清理本地临时目录 `$review`。脚本优先选完整候选，缺失时才用 `inputs/source.json`。它在临时目录离线执行 `make server`，用 `baton` 连接随机回环端口上的 `batond`。子代使用 demo，关闭网页，检查健康状态、内嵌技能、创建项目及提问和读回。摘要应显示 `state` 为 `open`，无需回答。旧版快照会显示 `alwayson` 与 `ao`。子代退出后清理临时数据，验收本身不调用模型。

## 替换会话

上一轮提交后，用 `baton thread get "$p" main` 核对交付。沿用同一线程再发一条新编号的事件，要求从已验收的 `artifacts/candidate.json` 和 `work/notes.md` 继续。平台会按项目配置启动新会话，临时目录不会沿用。验收不会覆盖宿主仓库或替换运行中的服务。
