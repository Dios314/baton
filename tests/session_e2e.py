"""Exercise session actions through the compiled server, CLI and a local provider."""

import concurrent.futures
import contextlib
import functools
import json
import os
import re
import select
import shlex
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import traceback
from pathlib import Path

BIN = Path(__file__).resolve().parents[1] / "bin"
ATTACHMENT = "artifacts/quote.txt"
QUOTE = "货款 100，运费 10\n"


def cli(*args, env=None, raw=False, conflict=False):
    if env is None:
        env = os.environ
    proc = subprocess.run(
        [env["AO_CLI_PATH"], *args],
        check=False,
        env=env,
        capture_output=True,
        timeout=5,
    )
    if conflict:
        assert proc.returncode == 1 and b"409" in proc.stderr and not proc.stdout, proc
        return
    assert proc.returncode == 0, (args, proc.stderr)
    return proc.stdout if raw else json.loads(proc.stdout)


def ask_concurrently(thread):
    Path(ATTACHMENT).write_text(QUOTE)
    Path("work/order.txt").write_text(thread)
    options = [
        "--option",
        "含运费",
        "--option",
        "不含运费",
        "--content-file",
        ATTACHMENT,
        "--attachment",
        ATTACHMENT,
    ]
    start = threading.Barrier(4, timeout=3)

    def ask():
        start.wait()
        return cli("question", "ask", "--title", "计入运费？", *options)

    with concurrent.futures.ThreadPoolExecutor(max_workers=start.parties) as pool:
        jobs = [pool.submit(ask) for _ in range(start.parties)]
        replies = [job.result() for job in jobs]
    assert replies[0]["state"] == "open" and replies[0]["thread_id"] == thread
    assert all(q == replies[0] for q in replies), replies
    cli("question", "ask", "--title", "不同问题", *options, conflict=True)
    cli("context", conflict=True)
    # The workspace after submission must never be collected a second time.
    Path(ATTACHMENT).write_text("late edit")


def session_turn():
    env = os.environ
    turn = json.loads(Path(".alwayson/turn.json").read_bytes())
    event = turn["event"]
    for key in (
        "API",
        "CLI_PATH",
        "ROOT",
        "PROJECT_ID",
        "THREAD_ID",
        "EVENT_ID",
        "RUN_ID",
        "AGENT",
        "SKILL_PATH",
    ):
        assert env["BATON_" + key] == env["AO_" + key]
    assert env["AO_API"] == (Path.home() / "api").read_text()
    client = Path(env["AO_CLI_PATH"])
    assert client.is_absolute() and client.samefile(BIN / "ao")
    assert Path(env["AO_ROOT"]).samefile(Path.cwd())
    assert env["AO_PROJECT_ID"] == turn["project"]["project_id"] == "p"
    assert env["AO_THREAD_ID"] == event["thread_id"] == turn["thread"]["thread_id"]
    assert env["AO_EVENT_ID"] == event["event_id"]
    assert env["AO_RUN_ID"] == turn["run_id"]
    assert env["AO_AGENT"] == turn["agent"] == "codex"
    assert cli("context") == turn
    skill = Path(env["AO_SKILL_PATH"])
    assert skill.is_absolute() and skill.stat().st_size > 0
    assert cli("skill", "show", raw=True) == skill.read_bytes()
    return turn


def provider():
    sys.stdin.read()
    turn = session_turn()
    event = turn["event"]
    exit_code = 0
    if "script" in turn:
        script = turn["script"]
        assert os.environ["AO_SCRIPT_ID"] == script["script_id"] == "report"
        assert script["phase"] == "build" and event["type"] == "script.run"
        if "answer" not in script:
            cli("question", "ask", "--title", "Group?")
        else:
            assert script["answer"] == turn["thread"]["questions"][0]["reply"]
            group = script["answer"]["answers"][0]["text"]
            Path(script["path"]).write_text(
                "if [[ ${1:-} == --self-test ]]; then echo ALWAYSON_OK; exit 0; fi\n"
                f"echo {shlex.quote(group)}\n"
            )
    elif "work" in turn:
        work = turn["work"]
        assert os.environ["AO_WORK_ID"] == work["work_id"] == "review"
        output = Path(work["output"])
        if work["version"] == 0:
            output.write_text("draft\n")
            cli("work", "checkpoint", "--summary", "draft saved")
        else:
            assert work["version"] == 1 and work["progress"] == "draft saved"
            assert output.read_text() == "draft\n"
            if event["type"] == "work.continue":
                cli("question", "ask", "--title", "Approval?")
            else:
                assert event["type"] == "question.answered"
                assert event["payload"]["question_id"] == work["question_id"]
                output.write_text(
                    output.read_text() + event["payload"]["answers"][0]["text"]
                )
                cli("work", "complete", "--summary", "reviewed")
    elif event["type"] == "user.message":
        ask_concurrently(event["thread_id"])
        exit_code = event["payload"]["exit_code"]
    else:
        assert event["type"] == "question.answered"
        (question,) = turn["thread"]["questions"]
        assert question["state"] == "answered" and question["reply"] == event["payload"]
        (answer,) = event["payload"]["answers"]
        if event["thread_id"] == "standalone":
            Path("work/note.txt").write_text(answer["text"])
            cli("run", "silent")
        else:
            assert turn["context"][ATTACHMENT] == Path(ATTACHMENT).read_text() == QUOTE
            assert Path("work/order.txt").read_text() == event["thread_id"]
            choices = question["request"]["questions"][0]["options"]
            (selected,) = answer["selected"]
            label = next(o["label"] for o in choices if o["id"] == selected)
            cli("message", "send", "--text", label)

    # A valid final reply after a terminal command is accounting data only.
    print(
        '{"type":"item.completed","item":{"type":"agent_message","text":"late reply"}}'
    )
    print('{"type":"turn.completed","usage":{"total_tokens":7}}')
    return exit_code


@contextlib.contextmanager
def host(root):
    # No inherited session, credentials or vendor executables on PATH.
    (root / "bash").symlink_to(shutil.which("bash"))
    fake = root / "provider"
    command = shlex.join(
        [sys.executable, "-I", str(Path(__file__).resolve()), "--provider"]
    )
    fake.write_text("#!/bin/sh\nexec " + command + "\n")
    fake.chmod(0o700)
    env = {
        "PATH": str(root),
        "HOME": str(root),
        "TMPDIR": str(root),
        "ALWAYSON_CODEX_BIN": str(fake),
        "ALWAYSON_AO_BIN": str(BIN / "ao"),
        "AO_API": "http://127.0.0.1:1/wrong",
    }
    cmd = [
        BIN / "alwayson",
        "-addr",
        "127.0.0.1:0",
        "-web=",
        "-data",
        root / "data",
        "-agent",
        "codex",
        "-long-work",
        "-session-timeout",
        "8s",
    ]
    with subprocess.Popen(
        cmd, cwd=root, env=env, stderr=subprocess.PIPE, text=True
    ) as proc:
        try:
            assert select.select([proc.stderr], [], [], 5)[0], "host startup timed out"
            line = proc.stderr.readline()
            match = re.search(r"http://127\.0\.0\.1:\d+", line)
            assert match, line
            api = match[0] + "/api"
            (root / "api").write_text(api)
            yield functools.partial(
                cli, env={"AO_API": api, "AO_CLI_PATH": str(BIN / "ao")}
            )
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
                raise
            if proc.returncode:
                raise RuntimeError(proc.stderr.read())
            error = root / "provider.error"
            if error.exists():
                raise AssertionError(error.read_text())


def settled(ao, thread, *outcomes):
    # A commit can precede provider exit. Wait for the final usage receipt and
    # local delivery before inspecting the outbox or answering a question.
    deadline = time.monotonic() + 9
    while True:
        runs = [r for r in reversed(ao("run", "list", "p")) if r["thread_id"] == thread]
        assert all(r["state"] in ("running", "completed") for r in runs), runs
        if len(runs) >= len(outcomes) and all(
            r["state"] == "completed" and (r["agent"] == "bash" or r.get("tokens") == 7)
            for r in runs
        ):
            assert [r["outcome"] for r in runs] == list(outcomes), runs
            assert len({r["run_id"] for r in runs}) == len(runs)
            messages = ao("thread", "get", "p", thread)["messages"]
            if all(m["state"] == "delivered" for m in messages):
                return runs, list(reversed(messages))
        if time.monotonic() > deadline:
            raise TimeoutError(thread, runs, ao("outbox", "list", "p"))
        time.sleep(0.04)


def open_question(ao, thread, *prior):
    runs, messages = settled(ao, thread, *prior, "ask")
    (question,) = ao("question", "list", "p", "--state", "open")
    (message,) = messages
    assert question["thread_id"] == thread and message["kind"] == "question"
    assert question["question_id"] == message["question_id"] == runs[-1]["question_id"]
    assert message["text"] == question["request"]["context"]
    return question


def test_question(ao, exit_code):
    thread = f"order-{exit_code}"
    request = {
        "thread_id": thread,
        "source_event_id": thread,
        "type": "user.message",
        "payload": {"exit_code": exit_code},
    }
    event = ao("event", "send", "p", json.dumps(request))
    q = open_question(ao, thread)
    req = q["request"]
    assert req["context"] == QUOTE and req["attachments"] == [ATTACHMENT]
    assert req["questions"][0]["title"] == "计入运费？"
    for path in (ATTACHMENT, req["resume"]["work_ref"]):
        saved = ao("file", "get", "p", path)
        assert saved["file"]["revision"] == q["refs"][path]
        if path == ATTACHMENT:
            assert saved["content"] == QUOTE
        else:
            assert json.loads(saved["content"]) == req

    args = ["question", "answer", "p", q["question_id"], "--select"]
    first, second = req["questions"][0]["options"]
    receipt = ao(*args, second["id"])
    assert ao(*args, second["id"]) == receipt
    ao(*args, first["id"], conflict=True)
    (asked, sent), (card, reply) = settled(ao, thread, "ask", "send")
    assert asked["event_id"] == event["event_id"] != sent["event_id"]
    answer = ao("event", "get", "p", sent["event_id"])
    assert answer["type"] == "question.answered" and answer["payload"] == receipt
    assert card["question_id"] == q["question_id"]
    assert reply["text"] == "不含运费" and reply["event_id"] == sent["event_id"]


def test_standalone(ao):
    args = [
        "question",
        "ask",
        "p",
        "--thread",
        "standalone",
        "--key",
        "note",
        "--title",
    ]
    q = ao(*args, "Note?")
    assert q["state"] == "open" and ao(*args, "Note?") == q
    ao(*args, "Other?", conflict=True)
    # Let the standalone card reach the feed before an answer can suppress it.
    _, (card,) = settled(ao, "standalone")
    assert card["question_id"] == q["question_id"]
    ao("question", "answer", "p", q["question_id"], "--text", "confirmed")
    _, (card,) = settled(ao, "standalone", "silent")
    assert card["question_id"] == q["question_id"]
    assert ao("file", "get", "p", "work/note.txt")["content"] == "confirmed"


def test_work(ao):
    spec = {
        "work_id": "review",
        "thread_id": "job",
        "goal": "review draft",
        "output": "artifacts/review.txt",
        "must_contain": "approved",
        "max_steps": 2,
    }
    ao("work", "create", "p", json.dumps(spec))
    q = open_question(ao, "job", "silent")
    (work,) = ao("work", "list", "p")
    assert work["state"] == "waiting_human" and work["version"] == 1
    assert work["question_id"] == q["question_id"] and q["work_id"] == "review"
    ao("question", "answer", "p", q["question_id"], "--text", "approved")
    _, (_, notice) = settled(ao, "job", "silent", "ask", "silent")
    (work,) = ao("work", "list", "p")
    assert work["state"] == "completed" and work["version"] == 2
    assert work["progress"] == "reviewed" and spec["output"] in notice["text"]
    saved = ao("file", "get", "p", spec["output"])
    assert saved["content"] == "draft\napproved"
    assert saved["file"]["sha256"] == work["evidence_sha256"]


def test_script(ao):
    ao("script", "put", "p", "report", "--goal", "print group")
    event = ao("script", "run", "p", "report", "--thread", "build", "--key", "first")
    q = open_question(ao, "build")
    assert q["script_event_id"] == event["event_id"]
    assert ao("event", "get", "p", event["event_id"])["state"] == "waiting_human"
    ao("question", "answer", "p", q["question_id"], "--text", "sales")
    runs, (_, result) = settled(ao, "build", "ask", "silent", "send")
    assert [r["phase"] for r in runs] == ["build", "build", "execute"]
    assert all(r["event_id"] == event["event_id"] for r in runs)
    assert runs[2]["agent"] == "bash" and runs[2]["exit_code"] == 0
    assert runs[2]["stdout"] == result["text"] == "sales\n"
    assert runs[1]["script_sha256"] == runs[2]["script_sha256"]


def main():
    with tempfile.TemporaryDirectory() as tmp, host(Path(tmp).resolve()) as ao:
        ao(
            "project",
            "create",
            "p",
            "--title",
            "Sessions",
            "--goal",
            "test",
            "--agent",
            "codex",
        )
        test_question(ao, 0)
        test_question(ao, 19)
        test_standalone(ao)
        test_work(ao)
        test_script(ao)
        assert all(e["state"] == "consumed" for e in ao("event", "list", "p"))
        messages = ao("outbox", "list", "p")
        assert len(messages) == 9 and all(m["attempts"] == 1 for m in messages)
    print(
        "PASS: session context, skill, concurrent questions, answers, send, silent, work, script"
    )


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("Run without -O")
    if sys.argv[1:] == ["--provider"]:
        try:
            sys.exit(provider())
        except Exception:
            (Path.home() / "provider.error").write_text(traceback.format_exc())
            raise
    main()
