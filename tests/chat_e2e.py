"""Offline Chat exercise using the compiled daemon, CLI and all five adapters."""

import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tempfile
import time
import traceback


BIN = Path(__file__).resolve().parents[1] / "bin"
PROVIDERS = ("codex", "claude", "qodercli", "agy", "codebuddy")


def cli(*args, env=None, fail=False):
    p = subprocess.run([BIN / "baton", *args], capture_output=True, timeout=10, env=env)
    assert bool(p.returncode) == fail, (args, p.stdout, p.stderr)
    if not fail:
        return json.loads(p.stdout)


def fixture():
    turn = json.loads(Path(".alwayson/turn.json").read_bytes())
    name = os.environ["BATON_AGENT"]
    assert name == turn["agent"] and os.environ["BATON_PROFILE"] == "dev"
    assert os.environ["STAGE"] == "local"
    assert "work dispatch" in Path(os.environ["BATON_SKILL_PATH"]).read_text()
    assert ("dev-model" in sys.argv) == (name == "codebuddy")
    ev = turn["event"]
    if "work" not in turn:
        m = turn["management"]
        assert m["developer"] == "codebuddy" and m["long_work"]
        assert cli("context")["management"] == m
    if ev["thread_id"] == "queue-test":
        text = ev["payload"]["text"]
        if text in ("long", "stop", "skip"):
            # Tell the caller the session is bound before it starts steering.
            (Path.home() / text).touch()
            until = time.monotonic() + 8
            while not (Path.home() / "read-now").exists():
                assert time.monotonic() < until
                time.sleep(0.02)
            if text == "long":
                additions = cli("chat", "pull")
                assert [x["payload"]["text"] for x in additions] == ["correction"], additions
                text += "+" + additions[0]["payload"]["text"]
        cli("message", "send", "--text", text)
    elif "work" in turn:
        assert "management" not in turn
        assert name == "codebuddy" and "chat_agent" not in ev
        assert turn["work"]["thread_id"] == "chat"
        Path(turn["work"]["output"]).write_text("ACCEPTED")
        cli("work", "complete", "--summary", "done")
    elif ev["type"] == "question.answered":
        assert name == ev["chat_agent"] == "claude"
        assert ev["payload"]["answers"][0]["text"] == "blue"
        cli("message", "send", "--text", "answered with blue")
    else:
        text = ev["payload"]["text"]
        if text == "ask":
            cli("question", "ask", "--title", "Colour?")
        elif text == "review":
            row, = m["recent_work"]
            assert row["state"] == "completed" and row["output"] == "artifacts/proof.txt"
            cli("message", "send", "--text", "verified by " + name)
        elif text == "dispatch":
            assert name == "codex"
            args = ("work", "dispatch", "--goal", "Create proof", "--output",
                    "artifacts/proof.txt", "--contains", "ACCEPTED", "--steps", "2")
            task = cli(*args)
            assert task["state"] == "ready" and task["thread_id"] == "chat"
            assert cli(*args) == task
            cli("message", "send", "--text", "created " + task["work_id"])
        else:
            assert text == name
            if name == "claude":
                assert any(m["text"] == "hello codex" for m in turn["thread"]["messages"])
            cli("message", "send", "--text", "hello " + name)
    if name == "codex":
        print('{"type":"turn.completed"}')
    elif name == "agy":
        print('{"status":"SUCCESS","response":"late"}')
    else:
        print('{"type":"result","subtype":"success","result":"late"}')


def verify(call):
    assert call("health")["chat"]
    call("project", "create", "p", "--title", "Chat", "--goal", "Keep project settings")
    call("profile", "put", "p", "dev", json.dumps({
        "provider": "codebuddy", "model": "dev-model", "env": {"STAGE": "local"}}))
    call("profile", "use", "p", "dev")
    send = ("chat", "send", "p")
    for name in PROVIDERS:
        args = (*send, "--agent", name, "--text", name, "--key", "ping-" + name)
        e = call(*args)
        assert e["thread_id"] == "chat" and e["chat_agent"] == name
        assert call(*args)["event_id"] == e["event_id"]
        run = call("event", "wait", "p", e["event_id"], "--timeout", "8")
        assert run["agent"] == name and run["outcome"] == "send"
    call(*send, "--agent", "claude", "--text", "codex", "--key", "ping-codex", fail=True)
    call(*send, "--agent", "unavailable", "--text", "test", fail=True)
    assert not call("work", "list", "p")
    assert len(call("chat", "history", "p")["events"]) == len(PROVIDERS)
    assert not call("thread", "get", "p", "main")["events"]

    def settle(n, outcome):
        end = time.monotonic() + 10
        while time.monotonic() < end:
            records = call("run", "list", "p")
            if len(records) == n and records[0]["state"] == "completed":
                assert records[0]["outcome"] == outcome, records[0]
                return records[0]
            assert not any(r["state"] == "failed" for r in records), records
            time.sleep(0.05)
        raise AssertionError((n, records))

    call(*send, "--agent", "claude", "--text", "ask")
    settle(6, "ask")
    q, = call("question", "list", "p", "--state", "open")
    assert not call("outbox", "list", "p"), "Chat messages and questions must stay in Chat"
    call("question", "answer", "p", q["question_id"], "--text", "blue")
    assert settle(7, "send")["agent"] == "claude"
    call(*send, "--agent", "codex", "--text", "dispatch")
    assert settle(9, "silent")["agent"] == "codebuddy"
    w, = call("work", "list", "p")
    assert w["state"] == "completed" and w["version"] == 1
    assert call("file", "get", "p", w["output"])["content"] == "ACCEPTED"
    end = time.monotonic() + 5
    while time.monotonic() < end:
        history = call("chat", "history", "p")
        delivered = [m["text"] for m in history["messages"] if m["state"] == "delivered"]
        if any(w["output"] in text and w["work_id"] in text for text in delivered):
            break
        time.sleep(0.05)
    else:
        raise AssertionError(history)
    assert "created " + w["work_id"] in delivered and "answered with blue" in delivered
    assert call("project", "status", "p")["profile_agent"] == "codebuddy"
    call(*send, "--text", "review")
    assert settle(10, "send")["agent"] == "codebuddy"
    assert any(m.get("agent") == "codex" for m in history["messages"])
    print("PASS: 5 Chat adapters, history, resume, one dispatch, dev delivery")


def verify_queue(call, root):
    def send(text, *args):
        return call("chat", "send", "p", "--agent", "codex", "--thread", "queue-test",
                    "--key", "queue-" + text, "--text", text, *args)

    def history():
        return call("thread", "get", "p", "queue-test")

    def active(text):
        send(text)
        until = time.monotonic() + 6
        while not (root / text).exists():
            assert time.monotonic() < until
            time.sleep(0.02)
        return history()["active_chat_run_id"]

    def change(entry, action, **fields):
        args = ["chat", "queue", "p", "--thread", "queue-test", "--event", entry["event_id"],
                "--action", action]
        if "text" in fields:
            args.extend(["--text", fields["text"]])
        if "run_id" in fields:
            args.extend(["--run", fields["run_id"]])
        call(*args)

    def wait(entry):
        return call("event", "wait", "p", entry["event_id"], "--timeout", "8")

    current = active("long")
    later = send("later")
    correction = send("correction", "--steer-run", current)
    assert send("correction", "--steer-run", current)["event_id"] == correction["event_id"]
    change(send("drop"), "cancel")
    change(later, "edit", text="edited")
    assert len(history()["chat_queue"]) == 2
    (root / "read-now").touch()
    wait(later)
    assert call("event", "get", "p", correction["event_id"])["last_run_id"] == current
    assert [m["text"] for m in history()["messages"]] == ["edited", "long+correction"]
    (root / "read-now").unlink()
    current = active("stop")
    first, urgent = send("first"), send("urgent")
    change(urgent, "now", run_id=current)
    wait(first)
    assert call("run", "get", "p", current)["state"] == "interrupted"
    assert [m["text"] for m in history()["messages"]][:2] == ["first", "urgent"]
    current = active("skip")
    missed = send("fallback", "--steer-run", current)
    (root / "read-now").touch()
    assert wait(missed)["run_id"] != current
    assert [m["text"] for m in history()["messages"]][:2] == ["fallback", "skip"]
    assert not history().get("chat_queue")
    assert not any(m["thread_id"] == "queue-test" for m in call("outbox", "list", "p"))
    print("PASS: same-run steering, edit, cancel, send now, queue order and Outbox isolation")


def main(root):
    program = root / "provider"
    command = shlex.join([sys.executable, "-I", str(Path(__file__).resolve()), "--fixture"])
    program.write_text("#!/bin/sh\nexec " + command + ' "$@"\n')
    program.chmod(0o700)
    env = {"HOME": str(root), "PATH": os.environ["PATH"]}
    for name in PROVIDERS:
        env["ALWAYSON_" + name.upper() + "_BIN"] = str(program)
    cmd = [BIN / "batond", "-addr", "127.0.0.1:0", "-data", root / "data",
           "-agent", "codebuddy", "-long-work", "-session-timeout", "10s"]
    with subprocess.Popen(cmd, env=env, stderr=subprocess.PIPE, text=True) as p:
        try:
            first = p.stderr.readline()
            api = re.search(r"http://127\.0\.0\.1:\d+", first)[0] + "/api"
            def call(*args, **kwargs):
                return cli("--api", api, *args, env=env, **kwargs)
            verify(call)
            verify_queue(call, root)
        finally:
            p.terminate()
            p.wait(timeout=8)
            if (root / "error").exists():
                raise AssertionError((root / "error").read_text())


if __name__ == "__main__":
    if sys.argv[1:2] == ["--fixture"]:
        try:
            fixture()
        except Exception:
            (Path.home() / "error").write_text(traceback.format_exc())
            raise
    else:
        with tempfile.TemporaryDirectory() as folder:
            main(Path(folder))
