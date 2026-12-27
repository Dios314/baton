"""先执行 make server，再运行 python3 tests/stability_e2e.py。可加 --rate-limit 检查限流退避。"""

from contextlib import contextmanager
from functools import partial
import json
import os
from pathlib import Path
import re
import select
import shlex
import signal
import subprocess
import sys
import tempfile
import time
import traceback


BIN = Path(__file__).resolve().parents[1] / "bin"
PROJECT_ENV = {"E2E_STAGE": "stage-base-336", "E2E_KEEP": "keep-base-336",
               "E2E_TOKEN": "${secret.STABILITY}"}
PROFILE_ENV = {"E2E_STAGE": "stage-override-336", "E2E_EXTRA": "extra-profile-336"}
PIN = "fixture-only-336"
KEYS = sorted(set(PROJECT_ENV) | set(PROFILE_ENV))
CANDIDATE = Path("work/candidate.txt")
PROOF = "artifacts/proof.txt"

VERIFY = r"""set -eu
[[ -n $BASH_VERSION && $BATON_SCRIPT_ID == judge ]]
[[ -z ${E2E_STAGE+x}${E2E_KEEP+x}${E2E_TOKEN+x}${E2E_EXTRA+x} ]]
[[ -z ${BATON_SECRET_STABILITY+x}${BATON_PROFILE+x}${AO_PROFILE+x} ]]
IFS= read -r candidate < work/candidate.txt
case "$candidate" in
    good|fixed) printf '%s %s\n' "$candidate" "$BATON_EVENT_ID" > artifacts/proof.txt ;;
    broken) echo 'candidate-rejected' >&2; exit 17 ;;
    *) exit 18 ;;
esac
"""


def check_public(text):
    for value in (*PROJECT_ENV.values(), *PROFILE_ENV.values(), PIN):
        assert value not in text, "环境变量值出现在公开输出中"


def cli(*args, env=None, data=None, reject=False):
    if env is None:
        command = [os.environ["BATON_CLI_PATH"], *args]
        cwd = None
    else:
        cwd = Path(env["HOME"])
        check_provider(cwd)
        command = [BIN / "baton", "--api", env["BATON_API"], *args]
    result = subprocess.run(command, env=env, cwd=cwd, input=data, text=True,
                            capture_output=True, timeout=6)
    check_public(result.stdout + result.stderr)
    if reject:
        assert result.returncode == 1 and "HTTP 4" in result.stderr, (args, result.stderr)
        return
    assert result.returncode == 0, (args[:2], result.stderr)
    return json.loads(result.stdout)


def fixture():
    sys.stdin.read()
    env = os.environ
    assert Path(env["BATON_CLI_PATH"]).samefile(BIN / "baton")
    # A queued task can start on restart before the driver reads the new port.
    assert re.fullmatch(r"http://127\.0\.0\.1:\d+/api", env["BATON_API"])
    deadline = time.monotonic() + 4
    while (Path.home() / "api").read_text() != env["BATON_API"]:
        if time.monotonic() >= deadline:
            raise TimeoutError("模拟执行器收到的 API 地址与测试进程不符")
        time.sleep(.025)
    assert env["BATON_AGENT"] == "codex" and env["BATON_PROJECT_ID"] == "p"
    assert env["BATON_PROFILE"] == "dev" and "BATON_SECRET_STABILITY" not in env
    assert env["E2E_KEEP"] == PROJECT_ENV["E2E_KEEP"] and env["E2E_TOKEN"] == PIN
    assert all(env[k] == v for k, v in PROFILE_ENV.items())
    check_public(Path(".alwayson/turn.json").read_text())
    if env["BATON_TASK_ID"] == "throttled":
        # The provider failed before it could run any session command.
        print("HTTP 429 Too Many Requests: rate limit exceeded", file=sys.stderr)
        raise SystemExit(1)
    task = cli("task", "claim")
    ident = task["task_id"]
    assert ident == env["BATON_TASK_ID"] and task["run_id"] == env["BATON_RUN_ID"]
    context = cli("context")
    assert context["task"]["status"] == "running" and context["task"]["task_id"] == ident
    assert sorted(context["runtime"]["env_keys"]) == KEYS

    if ident == "hold":
        assert cli("context", "--project")["project_id"] == "p"
        # Only the driver opens this gate, after observing an active drain.
        deadline = time.monotonic() + 12
        while not (Path.home() / "release").exists():
            if time.monotonic() >= deadline:
                raise TimeoutError("排空期间未收到放行信号")
            time.sleep(.025)
    elif ident == "good":
        CANDIDATE.write_text("good\n")
    elif ident == "fix":
        assert cli("task", "show", "good")["status"] == "done"
        assert Path(PROOF).read_text().split()[0] == "good"
        if task["attempts"] == 1:
            CANDIDATE.write_text("broken\n")
        else:
            # Require evidence from the original check before changing the candidate.
            assert task["attempts"] == 2 and task["verify_attempts"] == 1, task
            assert CANDIDATE.read_text() == "broken\n"
            history = cli("run", "list", "p")
            prior = next(r for r in history if r.get("task_id") == ident and r["state"] == "completed")
            event = prior["task_receipt"]["verify_event_id"]
            failed = next(r for r in history if r["event_id"] == event)
            assert failed["state"] == "failed" and failed["exit_code"] == 17, failed
            assert "candidate-rejected" in failed["stderr"]
            CANDIDATE.write_text("fixed\n")
    elif ident == "join":
        assert cli("task", "show", "fix")["status"] == "done"
        assert Path(PROOF).read_text().split()[0] == "fixed"
    else:
        assert ident == "restart", task
    receipt = cli("task", "complete", ident, "--result", task["run_id"])
    expected = "waiting" if ident in ("good", "fix") else "done"
    assert receipt["status"] == expected, receipt
    print('{"type":"turn.completed","usage":{"total_tokens":7}}')


def check_provider(root):
    error = root / "provider.error"
    if error.exists():
        raise AssertionError(error.read_text())


@contextmanager
def host(root):
    # Never inherit the caller's session, model configuration, PATH or credentials.
    env = {"HOME": str(root), "TMPDIR": str(root), "PATH": str(root),
           "GOMAXPROCS": os.environ.get("GOMAXPROCS", "4"),
           "ALWAYSON_CODEX_BIN": str(root / "codex"), "ALWAYSON_AO_BIN": str(BIN / "baton"),
           "BATON_SECRET_STABILITY": PIN}
    command = [BIN / "batond", "-addr", "127.0.0.1:0", "-data", root / "data",
               "-agent", "codex", "-long-work", "-session-timeout", "15s"]
    with subprocess.Popen(command, cwd=root, env=env, stderr=subprocess.PIPE, text=True) as proc:
        try:
            assert select.select([proc.stderr], [], [], 5)[0], "batond 启动超时"
            line = proc.stderr.readline()
            match = re.search(r"http://127\.0\.0\.1:\d+", line)
            assert match, line
            api = match[0] + "/api"
            (root / "api").write_text(api)
            call = partial(cli, env={**env, "BATON_API": api})
            health = call("health")
            for feature in ("tasks", "bash", "daemon_drain", "project_overview", "task_verification"):
                assert health.get(feature) is True, (feature, health)
            assert call("daemon", "drain-status")["draining"] is False
            yield call
            assert proc.poll() is None
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
                raise
            check_provider(root)
            assert proc.returncode == 0, proc.stderr.read()


def wait_task(call, ident, status, *, deferred=False):
    deadline = time.monotonic() + 10
    while True:
        task = call("task", "show", "p", ident)
        if task["status"] == status and (not deferred or task.get("ready_ms")):
            return task
        if task["status"] in ("blocked", "cancelled", "done") or time.monotonic() >= deadline:
            raise AssertionError((ident, status, task, call("run", "list", "p")))
        time.sleep(.06)


def configure(call):
    call("project", "create", "p", "--title", "稳定性", "--goal", "离线回归", "--agent", "codex")
    for key, value in PROJECT_ENV.items():
        call("env", "set", "p", key, value)
    call("profile", "put", "p", "dev", json.dumps({"provider": "codex", "env": PROFILE_ENV}))
    call("profile", "use", "p", "dev")
    assert sorted(call("env", "list", "p")["items"]) == sorted(PROJECT_ENV)
    profile = call("profile", "inspect", "p")
    assert profile["ready"] and sorted(profile["env_keys"]) == KEYS, profile
    script = call("script", "put", "p", "judge", "--file", "-", "--repair=false",
                  "--timeout", "4", data=VERIFY)
    assert not script.get("auto_repair") and script["version"] == 1
    call("script", "put", "p", "mutable", "--file", "-", "--repair", data="exit 0\n")
    for name in ("absent", "mutable"):
        call("task", "add", "p", "--id", "invalid", "--title", "无效验收", "--verify", name, reject=True)


def overview(call):
    summary = call("project", "overview", "p")
    alias = call("context", "--project", "p")
    for view in (summary, alias):
        assert view["project_id"] == "p" and view["title"] == "稳定性"
        assert view["goal"].strip() == "离线回归" and view["status"] == "active"
        assert view["active_profile"] == "dev" and view["agent"] == "codex"
        assert sorted(view["env_keys"]) == KEYS
        for key in ("open_questions", "armed_wakeups", "armed_timers", "pending_receipts", "failed_events"):
            assert type(view[key]) is int and view[key] >= 0, (key, view)
        for key in ("total", "done", "ready", "running", "blocked", "waiting", "todo"):
            assert type(view["tasks"][key]) is int and view["tasks"][key] >= 0, (key, view)
        for key in ("runs", "reported_runs", "tokens"):
            assert type(view["usage"][key]) is int and view["usage"][key] >= 0, (key, view)
    assert summary["tasks"] == alias["tasks"] and summary["usage"] == alias["usage"]
    assert summary["revision"] == alias["revision"] == call("project", "status", "p")["revision"]
    return summary


def test_drain(root, call):
    call("task", "add", "p", "--id", "hold", "--title", "排空中的任务")
    live = wait_task(call, "hold", "running")
    state = call("daemon", "drain")
    assert state["draining"] and state["active"] >= 1 and not state["drained"], state
    assert call("project", "overview", "p")["tasks"]["running"] == 1
    call("task", "add", "p", "--id", "good", "--title", "首次通过", "--verify", "judge")
    assert call("task", "show", "p", "hold")["run_id"] == live["run_id"]
    (root / "release").touch()
    state = call("daemon", "drain", "--timeout", "4s")
    assert state["draining"] and state["drained"] and state["active"] == 0, state
    done = call("task", "show", "p", "hold")
    assert done["status"] == "done" and done["result"] == live["run_id"], done

    # Signal the scheduler again while drained. Only good is eligible.
    call("task", "add", "p", "--id", "fix", "--title", "修复后复验", "--depends", "good")
    updated = call("task", "update", "p", "fix", "--verify", "judge")
    assert updated["verify"] == "judge"
    call("task", "add", "p", "--id", "join", "--title", "核对凭证", "--depends", "fix",
         "--verify", "judge")
    assert not call("task", "update", "p", "join", "--clear-verify").get("verify")
    counts = overview(call)["tasks"]
    assert (counts["total"], counts["done"], counts["ready"], counts["running"]) == (4, 1, 1, 0), counts
    assert call("daemon", "drain-status")["drained"] is True
    assert [r["run_id"] for r in call("run", "list", "p")] == [live["run_id"]]
    assert call("daemon", "resume")["draining"] is False


def test_verification(call):
    wait_task(call, "join", "done")
    # Wait for the last provider to exit and its usage to be recorded.
    assert call("daemon", "drain", "--timeout", "4s")["drained"] is True
    runs = list(reversed(call("run", "list", "p")))
    assert [r["agent"] for r in runs] == [
        "codex", "codex", "bash", "codex", "bash", "codex", "bash", "codex"], runs
    hold, good, passed, first, failed, retry, fixed, join = runs
    workers = (hold, good, first, retry, join)
    assert [r["task_id"] for r in workers] == ["hold", "good", "fix", "fix", "join"]
    assert all(r["state"] == "completed" for r in runs if r is not failed), runs
    for worker, check, code in ((good, passed, 0), (first, failed, 17), (retry, fixed, 0)):
        receipt = worker["task_receipt"]
        assert receipt["status"] == "waiting" and receipt["verify_event_id"] == check["event_id"], receipt
        assert check["script_id"] == "judge" and check["script_version"] == 1, check
        assert check["phase"] == "execute" and check["exit_code"] == code, check
    assert failed["state"] == "failed" and "candidate-rejected" in failed["stderr"]
    assert call("file", "get", "p", PROOF)["content"].split() == ["fixed", fixed["event_id"]]
    view = overview(call)
    assert view["tasks"]["done"] == view["tasks"]["total"] == 4
    assert view["latest_verification"]["task_id"] == "fix"
    assert view["latest_verification"]["run_id"] == fixed["run_id"]
    assert view["latest_verification"]["exit_code"] == 0
    assert view["usage"]["runs"] >= view["usage"]["reported_runs"] >= len(workers)
    assert view["usage"]["tokens"] == 7 * len(workers), view["usage"]


def test_backoff(call):
    started = time.time_ns() // 1_000_000
    call("task", "add", "p", "--id", "throttled", "--title", "模拟限流")
    deferred = wait_task(call, "throttled", "todo", deferred=True)
    assert deferred["attempts"] == 1 and deferred["ready_ms"] > started, deferred
    assert deferred["failure_kind"] and deferred["transient_failures"] == 1, deferred
    assert not deferred.get("misses") and not call("task", "ready", "p"), deferred
    print("通过  限流后单独退避")


def verify(root, rate_limit):
    provider = root / "codex"
    command = shlex.join([sys.executable, "-I", str(Path(__file__).resolve()), "--fixture"])
    provider.write_text("#!/bin/sh\nexec " + command + "\n")
    provider.chmod(0o700)
    (root / "bash").symlink_to("/bin/bash")
    with host(root) as call:
        configure(call)
        test_drain(root, call)
        test_verification(call)
        call("task", "add", "p", "--id", "restart", "--title", "重启后恢复")
        assert call("task", "show", "p", "restart")["attempts"] == 0
    with host(root) as call:
        assert wait_task(call, "restart", "done")["attempts"] == 1
        if rate_limit:
            test_backoff(call)
        assert call("daemon", "drain", "--timeout", "4s")["drained"] is True
    print("通过  排空与恢复、重启、项目概览、任务验收与修复、环境变量覆盖和 Bash 隔离")


def stop_test(signum, frame):
    raise TimeoutError("稳定性回归超时或被终止")


if __name__ == "__main__":
    if not __debug__:
        sys.exit("请关闭 Python 的 -O 优化")
    if sys.argv[1:2] == ["--fixture"]:
        try:
            fixture()
        except Exception:
            (Path.home() / "provider.error").write_text(traceback.format_exc())
            raise
    else:
        if sys.argv[1:] not in ([], ["--rate-limit"]):
            sys.exit("用法  python3 tests/stability_e2e.py [--rate-limit]")
        signal.signal(signal.SIGTERM, stop_test)
        signal.signal(signal.SIGALRM, stop_test)
        signal.alarm(24)
        try:
            with tempfile.TemporaryDirectory() as folder:
                verify(Path(folder).resolve(), rate_limit="--rate-limit" in sys.argv[1:])
        finally:
            signal.alarm(0)
