"""Offline Wakeup regression. Run python3 tests/wakeup_e2e.py after make server."""

from contextlib import contextmanager
from functools import partial
import json
import os
from pathlib import Path
import re
import select
import shlex
import subprocess
import sys
import tempfile
import time
import traceback


BIN = Path(__file__).resolve().parents[1] / "bin"
THREAD = "release-room"
CANDIDATE = "work/candidate.txt"
PROOF = "artifacts/verified.txt"
VERIFY = b"""set -eu
read -r candidate < work/candidate.txt
[[ $candidate == run-* ]]
printf '%s %s\\n' "$candidate" "$BATON_EVENT_ID" > artifacts/verified.txt
"""
WAIT_OPTIONS = ("--expires-in", "2m", "--on-timeout", "block",
                "--instruction", "Check the verification result")


def cli(*args, env=None, data=None, fail=False):
    client = os.environ["BATON_CLI_PATH"] if env is None else BIN / "baton"
    cwd = None if env is None else env["HOME"]
    p = subprocess.run([client, *args], env=env, cwd=cwd, input=data,
                       capture_output=True, timeout=8)
    if fail:
        assert p.returncode > 0 and p.stderr, (args, p)
        return
    assert p.returncode == 0, (args, p.stderr, p.stdout)
    return json.loads(p.stdout)


def dispatch(turn):
    cli("task", "add", "--id", "dev", "--title", "Prepare candidate")
    cli("task", "add", "--id", "regression", "--title", "Review proof", "--depends", "dev")
    # Omit project, thread and run. The CLI must bind to this live Chat.
    args = ("wakeup", "create", "--key", "report", "--target", "chat",
            "--until-tasks", "dev,regression", "--state", "done", "--wake-on-blocked",
            "--expires-in", "2m", "--on-timeout", "wake", "--instruction", "Report both tasks")
    rule = cli(*args)
    assert rule["state"] == "armed" and rule["thread_id"] == THREAD, rule
    condition = rule["trigger"]["condition"]
    assert condition["type"] == "tasks" and set(condition["ids"]) == {"dev", "regression"}
    assert condition["all"] == "done" and condition["wake_on_blocked"], condition
    assert rule["source_run_id"] == turn["run_id"] and rule["chat_agent"] == "claude", rule
    assert rule["source_event_id"] == turn["event"]["event_id"], rule
    replay = cli(*args)
    assert replay["revision"] == rule["revision"] and replay["deadline"] == rule["deadline"], replay
    cli(*args[:-1], "Changed instruction", fail=True)
    assert not cli("wakeup", "explain", "report")["met"]
    checked = cli("wakeup", "check", "report", "--revision", str(rule["revision"]))
    assert checked["state"] == "armed", checked
    cli("message", "send", "--text", "Registered report")


def develop(turn):
    task = cli("task", "claim")
    ident = task["task_id"]
    assert ident == os.environ["BATON_TASK_ID"] == turn["task"]["task_id"]
    assert task["run_id"] == turn["run_id"] and not task.get("misses"), task
    payload = turn["event"]["payload"]
    assert cli("context")["event"]["payload"] == payload
    if ident == "dev":
        if task["attempts"] == 1:
            assert "wakeup" not in payload
            Path(CANDIDATE).write_text(turn["run_id"] + "\n")
            # A rejected submission must leave materials private and the lease live.
            cli("task", "wait", ident, "--run-script", "missing", *WAIT_OPTIONS, fail=True)
            assert CANDIDATE not in {f["path"] for f in cli("file", "list", "p")}
            assert [w["key"] for w in cli("wakeup", "list")] == ["report"]
            assert not any(e.get("script_id") for e in cli("event", "list", "p"))
            waiting = cli("task", "wait", ident, "--run-script", "verify", *WAIT_OPTIONS)
            assert waiting["status"] == "waiting" and waiting["wait_kind"] == "wakeup", waiting
            assert waiting["wakeup_id"] and not waiting.get("question_id"), waiting
            assert waiting["attempts"] == 1 and not waiting.get("misses"), waiting
            return
        assert task["attempts"] == 2, task
        receipt = payload["wakeup"]
        assert receipt["reason"] == "condition_met" and receipt["task_id"] == ident, receipt
        assert turn["task"]["resume_receipt_id"] == receipt["receipt_id"]
        previous, event_id = Path(PROOF).read_text().split()
        assert previous == Path(CANDIDATE).read_text().strip() != turn["run_id"]
        rule = cli("wakeup", "get", receipt["key"])
        assert rule["trigger"]["condition"]["event_id"] == event_id, rule
        event = cli("event", "get", "p", event_id)
        assert event["state"] == "consumed" and event["script_id"] == "verify", event
    else:
        assert ident == "regression" and task["attempts"] == 1, task
        assert cli("task", "show", "dev")["status"] == "done"
        assert cli("wakeup", "get", "report")["state"] == "armed"
        assert not cli("wakeup", "history", "report")
    cli("task", "complete", ident, "--result", turn["run_id"])


def fixture(provider):
    sys.stdin.read()
    env = os.environ
    assert Path(env["BATON_CLI_PATH"]).samefile(BIN / "baton")
    assert env["BATON_API"] == (Path.home() / "api").read_text()
    assert env["BATON_PROJECT_ID"] == "p" and Path(env["BATON_ROOT"]).samefile(Path.cwd())
    turn = json.loads(Path(".alwayson/turn.json").read_bytes())
    event = turn["event"]
    assert env["BATON_RUN_ID"] == turn["run_id"]
    assert env["BATON_THREAD_ID"] == event["thread_id"]
    assert env["BATON_AGENT"] == turn["agent"] == provider
    if event["type"] == "task.pick":
        assert provider == "codex"
        develop(turn)
        print('{"type":"turn.completed"}')
        return

    assert provider == event["chat_agent"] == "claude", event
    assert event["thread_id"] == THREAD and turn["management"]["developer"] == "codex"
    assert cli("context")["event"]["payload"] == event["payload"]
    if event["type"] == "user.message":
        assert event["payload"]["text"] == "dispatch"
        dispatch(turn)
    else:
        assert event["type"] == "wakeup.fired" and event["source"] == "scheduler", event
        receipt = event["payload"]["wakeup"]
        if receipt["key"] == "report":
            assert receipt["instruction"] == "Report both tasks"
            assert all(cli("task", "show", t)["status"] == "done" for t in ("dev", "regression"))
        cli("message", "send", "--text", receipt["receipt_id"])
    print('{"type":"result","subtype":"success","result":"submitted"}')


def check_provider(root):
    error = root / "provider.error"
    if error.exists():
        raise AssertionError(error.read_text())


@contextmanager
def host(root):
    # No inherited session variables, provider binaries, credentials or default API.
    env = {"HOME": str(root), "TMPDIR": str(root), "PATH": str(root),
           "ALWAYSON_CODEX_BIN": str(root / "codex"),
           "ALWAYSON_CLAUDE_BIN": str(root / "claude"),
           "ALWAYSON_AO_BIN": str(BIN / "baton")}
    cmd = [BIN / "batond", "-addr", "127.0.0.1:0", "-data", root / "data",
           "-agent", "codex", "-long-work", "-session-timeout", "20s"]
    with subprocess.Popen(cmd, cwd=root, env=env, stderr=subprocess.PIPE, text=True) as proc:
        try:
            assert select.select([proc.stderr], [], [], 8)[0], "batond startup timed out"
            line = proc.stderr.readline()
            match = re.search(r"http://127\.0\.0\.1:\d+", line)
            assert match, line
            url = match[0] + "/api"
            (root / "api").write_text(url)
            call = partial(cli, env={**env, "BATON_API": url})
            health = call("health")
            assert all(health.get(k) for k in ("wakeups", "tasks", "chat", "bash")), health
            yield call
            assert proc.poll() is None
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=12)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
                raise
            check_provider(root)
            assert proc.returncode == 0, proc.stderr.read()


def wait_for(root, call, command, ready):
    # Poll only from the driver. A provider waiting on this project would hold its lease.
    end = time.monotonic() + 20
    while True:
        check_provider(root)
        result = call(*command)
        if ready(result):
            return result
        if time.monotonic() >= end:
            raise TimeoutError(command, result, call("run", "list", "p"))
        time.sleep(.08)


def delivered(root, call, key, reason):
    def consumed(rows):
        assert len(rows) <= 1, rows
        if not rows:
            return False
        assert rows[0]["state"] in ("pending", "claimed", "consumed"), rows
        return rows[0]["state"] == "consumed"

    receipt, = wait_for(root, call, ("wakeup", "history", "p", key), consumed)
    rule = call("wakeup", "get", "p", key)
    assert rule["state"] == "fired" and rule["receipt_id"] == receipt["receipt_id"], rule
    assert receipt["key"] == key and receipt["reason"] == reason, receipt
    run = call("run", "get", "p", receipt["run_id"])
    assert run["state"] == "completed", run
    event = call("event", "get", "p", run["event_id"])
    assert event["state"] == "consumed" and event["last_run_id"] == run["run_id"], event
    payload = event["payload"]["wakeup"]
    for field in ("key", "receipt_id", "revision", "reason", "instruction"):
        assert payload[field] == receipt[field], (event, receipt)
    target = rule["target"]
    if target["kind"] == "task":
        assert event["type"] == "task.pick" and run["task_id"] == target["task_id"], event
    else:
        assert event["type"] == "wakeup.fired" and event["event_id"] == receipt["event_id"], event
    if target["kind"] == "script":
        assert run["script_id"] == target["script_id"] and run["exit_code"] == 0, run
    if target["kind"] == "chat":
        assert event["thread_id"] == THREAD
        assert run["thread_id"] == THREAD and run["agent"] == "claude", run
        assert run["outcome"] == "send", run
        messages = call("thread", "get", "p", THREAD)["messages"]
        replies = [m["text"] for m in messages if m.get("event_id") == event["event_id"]]
        assert replies == [receipt["receipt_id"]], messages
    return receipt


def test_handoff(root, call):
    send = ("chat", "send", "p", "--thread", THREAD, "--agent", "claude",
            "--key", "release", "--text", "dispatch")
    source = call(*send)
    # chat send is asynchronous. The rule may not exist until dispatch commits.
    wait_for(root, call, ("event", "get", "p", source["event_id"]),
             lambda e: e["state"] == "consumed")
    report = delivered(root, call, "report", "condition_met")
    assert report["source_event_id"] == source["event_id"], report
    assert call(*send)["event_id"] == source["event_id"]
    runs = list(reversed(call("run", "list", "p")))
    assert [r["agent"] for r in runs] == [
        "claude", "codex", "bash", "codex", "codex", "claude"], runs
    assert all(r["state"] == "completed" for r in runs), runs
    chat, first, script, second, regression, resumed = runs
    assert chat["event_id"] == source["event_id"] and resumed["run_id"] == report["run_id"]
    assert first["task_id"] == second["task_id"] == "dev"
    assert regression["task_id"] == "regression"
    assert script["script_id"] == "verify" and script["exit_code"] == 0, script
    assert call("file", "get", "p", CANDIDATE)["content"] == first["run_id"] + "\n"
    proof = call("file", "get", "p", PROOF)["content"]
    assert proof.split() == [first["run_id"], script["event_id"]], proof

    waiting = first["task_receipt"]
    assert waiting["status"] == "waiting" and not waiting.get("misses"), waiting
    receipt = delivered(root, call, waiting["wakeup_id"], "condition_met")
    assert receipt["task_id"] == "dev" and receipt["run_id"] == second["run_id"], receipt
    done = call("task", "show", "p", "dev")
    assert done["status"] == "done" and done["result"] == second["run_id"], done
    assert done["attempts"] == 2 and not done.get("misses"), done
    assert not done.get("wakeup_id") and not done.get("wait_kind"), done
    call("task", "wait", "p", "dev", "--run", second["run_id"],
         "--run-script", "verify", *WAIT_OPTIONS, fail=True)
    print("PASS: Chat dispatch, duplicate registration, task wait, Bash proof and resume")


def failed_script(root, call, key):
    event = call("script", "run", "p", "broken", "--key", key)
    failed = wait_for(root, call, ("event", "get", "p", event["event_id"]),
                      lambda e: e["state"] == "failed")
    run = call("run", "get", "p", failed["last_run_id"])
    assert run["state"] == "failed" and run["exit_code"] == 7, run
    return event["event_id"]


def test_subscriptions(root, call):
    # A known terminal event is visible to until, but must not satisfy a new on.
    failed = failed_script(root, call, "before")
    create = ("wakeup", "create", "p", "--target", "chat", "--thread", THREAD)
    call(*create, "--key", "known", "--until-script-event", failed,
         "--state", "terminal", "--instruction", "Inspect this failed run")
    delivered(root, call, "known", "condition_met")
    assert call("wakeup", "get", "p", "known")["trigger"]["condition"]["event_id"] == failed

    watch = (*create, "--on", "script.failed", "--script-id", "broken",
             "--instruction", "Inspect next failure")
    for key in ("cancelled", "future"):
        rule = call(*watch, "--key", key)
        assert rule["state"] == "armed", rule
        if key == "cancelled":
            cancel = ("wakeup", "cancel", "p", key, "--revision")
            call(*cancel, str(rule["revision"] + 1), fail=True)
            assert call(*cancel, str(rule["revision"]))["state"] == "cancelled"
    assert not call("wakeup", "history", "p", "future")

    # Leave a relative deadline and a time-based script pending across restart.
    timer = ("wakeup", "create", "p", "--key", "tick", "--target", "script:tick", "--thread", "clock",
             "--after", "2s", "--instruction", "Record a single reminder")
    once = call(*timer)
    assert once["state"] == "armed" and call(*timer)["due_ms"] == once["due_ms"], once
    timeout = call(*watch, "--key", "deadline", "--expires-in", "2s", "--on-timeout", "wake")
    assert timeout["state"] == "armed", timeout
    call("project", "pause", "p")
    for key in ("tick", "deadline"):
        assert call("wakeup", "get", "p", key)["state"] == "armed", key
    return timeout["deadline"]


def test_restart(root, call, deadline):
    assert call("wakeup", "get", "p", "deadline")["deadline"] == deadline
    assert call("wakeup", "get", "p", "cancelled")["state"] == "cancelled"
    assert call("wakeup", "get", "p", "future")["state"] == "armed"
    assert not any(r.get("script_id") == "tick" for r in call("run", "list", "p"))
    call("project", "resume", "p")
    delivered(root, call, "deadline", "timeout")
    tick = delivered(root, call, "tick", "time")
    assert call("file", "get", "p", "artifacts/tick.txt")["content"].strip() == tick["event_id"]
    assert not call("wakeup", "history", "p", "future")
    failed_script(root, call, "after")
    delivered(root, call, "future", "event")

    # Recheck the whole ledger after further scheduling and a daemon restart.
    events = call("event", "list", "p")
    fired = [e for e in events if e["type"] == "wakeup.fired"]
    keys = sorted(e["payload"]["wakeup"]["key"] for e in fired)
    assert keys == ["deadline", "future", "known", "report", "tick"], events
    assert all(e["source"] == "scheduler" and e["attempts"] == 1 for e in fired), fired
    assert call("chat", "session", "p", THREAD)["turns"] == 1
    assert not call("wakeup", "history", "p", "cancelled")
    assert len(call("wakeup", "history", "p", "report")) == 1
    tasks = call("task", "list", "p")
    assert {t["task_id"]: t["attempts"] for t in tasks} == {"dev": 2, "regression": 1}, tasks
    assert all(t["status"] == "done" and not t.get("misses") for t in tasks), tasks
    print("PASS: known and future script failures, cancellation, restart, deadline and timer")


def verify(root):
    for name in ("codex", "claude"):
        provider = root / name
        command = shlex.join([sys.executable, "-I", str(Path(__file__).resolve()), "--fixture", name])
        provider.write_text("#!/bin/sh\nexec " + command + "\n")
        provider.chmod(0o700)
    (root / "bash").symlink_to("/bin/bash")
    with host(root) as call:
        call("project", "create", "p", "--title", "Wakeup", "--goal", "Offline handoff",
             "--agent", "codex")
        for name, body in (("verify", VERIFY), ("broken", b"exit 7\n"),
                           ("tick", b'echo "$BATON_EVENT_ID" > artifacts/tick.txt\n')):
            call("script", "put", "p", name, "--file", "-", "--repair=false", data=body)
        test_handoff(root, call)
        deadline = test_subscriptions(root, call)
    time.sleep(2.1)  # Both deadlines pass while the private daemon is offline.
    with host(root) as call:
        test_restart(root, call, deadline)


if __name__ == "__main__":
    if not __debug__:
        sys.exit("Run without -O")
    if sys.argv[1:2] == ["--fixture"]:
        try:
            fixture(sys.argv[2])
        except Exception:
            (Path.home() / "provider.error").write_text(traceback.format_exc())
            raise
    else:
        with tempfile.TemporaryDirectory() as folder:
            verify(Path(folder).resolve())
