"""Exercise the task scheduler with real batond, baton and an offline Codex."""

from contextlib import closing, contextmanager
from functools import partial
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import re
import select
import signal
import shlex
import subprocess
import sys
import tempfile
import time
import traceback


BIN = Path(__file__).resolve().parents[1] / "bin"
REPORT = "artifacts/report.txt"
NOTE = "work/colour.txt"
RETRIES = ("unfinished", "release", "crash")


def cli(*args, env=None, fail=False):
    client = os.environ["BATON_CLI_PATH"] if env is None else BIN / "baton"
    cwd = None if env is None else env["HOME"]
    p = subprocess.run([client, *args], cwd=cwd, env=env, capture_output=True, timeout=8)
    if fail:
        assert p.returncode > 0 and p.stderr, (args, p)
        return
    assert p.returncode == 0, (args, p.stderr, p.stdout)
    return json.loads(p.stdout)


def task_api(port, method, suffix="", data=None, *, reject=False):
    path = "/api/projects/p/tasks" + suffix
    body = None if data is None else json.dumps(data).encode()
    with closing(HTTPConnection("127.0.0.1", port, timeout=5)) as conn:
        conn.request(method, path, body, {"Content-Type": "application/json"})
        response = conn.getresponse()
        raw = response.read()
        if reject:
            assert 400 <= response.status < 500, (method, path, response.status, raw)
            return
        assert response.status == 200, (method, path, response.status, raw)
        assert response.headers.get_content_type() == "application/json"
        return json.loads(raw)


def ordinary_reply():
    # A valid provider response alone cannot complete a task.
    print('{"type":"item.completed","item":{"type":"agent_message","text":"Finished"}}')


def fixture():
    sys.stdin.read()
    env = os.environ
    assert env["BATON_API"] == (Path.home() / "api").read_text()
    assert Path(env["BATON_CLI_PATH"]).samefile(BIN / "baton")
    assert Path(env["BATON_ROOT"]).samefile(Path.cwd())
    turn = json.loads(Path(".alwayson/turn.json").read_bytes())
    event, run = turn["event"], turn["run_id"]
    assert turn["agent"] == "codex" and env["BATON_PROJECT_ID"] == "p"
    assert env["BATON_RUN_ID"] == run and env["BATON_THREAD_ID"] == event["thread_id"]
    if event["type"] == "work.continue":
        Path("artifacts/legacy.txt").write_text(turn["work"]["work_id"] + " delivered")
        if turn["work"]["work_id"] == "send":
            cli("message", "send", "--text", "submitted")
        else:
            cli("run", "silent")
        return
    ident = turn["task"]["task_id"]
    assert ident not in [t["task_id"] for t in cli("task", "ready")]

    assert env["BATON_TASK_ID"] == env["AO_TASK_ID"] == ident
    assert cli("context")["task"]["task_id"] == ident
    runs = cli("run", "list", "p")
    assert [r["run_id"] for r in runs if r["state"] == "running"] == [run], runs
    history = [r for r in runs if r["thread_id"] == event["thread_id"]]
    assert history[0]["run_id"] == run
    first = len(history) == 1
    if ident != "ask" or first:
        assert event["type"] == "task.pick", event
    if ident == "unclaimed":
        ordinary_reply()
        return

    # Exercise both the worker's implicit pick and an explicit task ID.
    args = () if ident == "high" else (ident,)
    task = cli("task", "claim", *args)
    assert task["task_id"] == ident and task["thread_id"] == event["thread_id"], task
    assert task["status"] == "running" and task["run_id"] == run, task
    assert not task.get("ready_ms") and not task.get("error"), task
    if ident == "restart":
        if first:
            # Handshake after a durable claim. The first instance is terminated
            # by the test driver, with a short upper bound for older binaries.
            parent = os.getppid()
            # A native CLI can itself be a wrapper. A second process in the
            # same group must also stop before automatic handoff.
            subprocess.Popen([sys.executable, "-I", "-c",
                              "import pathlib,time; time.sleep(.6); "
                              "pathlib.Path.home().joinpath('orphan-child').touch()"],
                             stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            (Path.home() / "claimed").write_text(run)
            end = time.monotonic() + 10
            while time.monotonic() < end:
                if os.getppid() != parent:
                    time.sleep(.2)
                    (Path.home() / "orphan").write_text(run)
                    return
                time.sleep(.03)
            raise TimeoutError("expected a simulated crash")
        assert len(history) == 2 and history[1]["state"] == "interrupted", history
        assert history[1]["run_id"] == (Path.home() / "claimed").read_text()
        assert task["attempts"] == 2
    if ident == "unfinished" and first:
        ordinary_reply()
        return
    if ident == "release" and first:
        released = cli("task", "release", ident)
        assert released["task_id"] == ident and released["status"] == "todo", released
        return
    if ident == "crash":
        if first:
            Path("artifacts/draft.txt").write_text("recover this")
            raise SystemExit(17)
        # Exercise the old lease while its replacement still owns this task.
        assert Path("artifacts/draft.txt").read_text() == "recover this"
        assert "artifacts/draft.txt" in turn["recovery"]["restored"]
        previous = history[1]["run_id"]
        assert previous != run and history[1]["state"] == "failed", history
        port = int(re.fullmatch(r"http://127\.0\.0\.1:(\d+)/api", env["BATON_API"])[1])
        api = partial(task_api, port)
        api("POST", "/claim", {"task_id": ident, "run_id": previous}, reject=True)
        for action in ("complete", "release"):
            api("POST", "/crash/" + action, {"run_id": previous}, reject=True)
        for action in ("complete", "block", "cancel", "reopen"):
            api("POST", "/crash/" + action, {"version": task["version"]}, reject=True)
        assert api("GET", "/crash") == task
    if ident == "ask":
        if first:
            Path(NOTE).write_text("colour=")
            cli("question", "ask", "--title", "Which colour?")
            return
        question, = turn["thread"]["questions"]
        assert question["state"] == "answered"
        reply = question["reply"]
        if event["type"] == "question.answered":
            assert event["payload"] == reply
        else:
            assert event["type"] == "task.pick", event
        answer, = reply["answers"]
        assert answer["text"] == "blue"
        Path(NOTE).write_text(Path(NOTE).read_text() + answer["text"])
    if ident == "high":
        Path(REPORT).write_text("high\n")
    if ident == "join":
        assert Path(REPORT).read_text() == "high\n"
        assert all(cli("task", "show", dep)["status"] == "done" for dep in ("high", "low"))
        Path(REPORT).write_text("high\njoined\n")
    result = () if ident == "low" else ("--result", run)
    done = cli("task", "complete", ident, *result)
    assert done["task_id"] == ident and done["status"] == "done", done


@contextmanager
def host(root, enabled=True, *, restart=False, crash=False):
    provider = root / "provider"
    command = shlex.join([sys.executable, "-I", str(Path(__file__).resolve()), "--fixture"])
    provider.write_text("#!/bin/sh\nexec " + command + "\n")
    provider.chmod(0o700)
    # Keep inherited sessions, other provider binaries and credentials out.
    env = {"HOME": str(root), "TMPDIR": str(root), "PATH": str(root),
           "ALWAYSON_CODEX_BIN": str(provider), "ALWAYSON_AO_BIN": str(BIN / "baton")}
    data = root / ("data" if enabled else "disabled")
    cmd = [BIN / "batond", "-addr", "127.0.0.1:0", "-data", data,
           "-agent", "codex", "-session-timeout", "20s"]
    if enabled:
        cmd.append("-long-work")
    with subprocess.Popen(cmd, cwd=root, env=env, stderr=subprocess.PIPE, text=True) as proc:
        try:
            assert select.select([proc.stderr], [], [], 8)[0], "batond startup timed out"
            line = proc.stderr.readline()
            match = re.search(r"http://127\.0\.0\.1:(\d+)", line)
            assert match, line
            url = match[0] + "/api"
            (root / "api").write_text(url)
            call = partial(cli, env={**env, "BATON_API": url})
            assert call("health").get("tasks", False) is enabled
            if not restart:
                call("project", "create", "p", "--title", "Tasks", "--goal", "Test handoff",
                     "--agent", "codex")
            yield call, partial(task_api, int(match[1]))
            assert proc.poll() is None
        finally:
            if crash:
                proc.kill()  # Only this isolated test daemon.
            else:
                proc.terminate()
            try:
                proc.wait(timeout=12)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
                raise
            if (root / "provider.error").exists():
                raise AssertionError((root / "provider.error").read_text())
            assert proc.returncode == (-signal.SIGKILL if crash else 0), proc.stderr.read()


def wait_for(root, api, ident, status):
    deadline = time.monotonic() + 25
    while time.monotonic() < deadline:
        if (root / "provider.error").exists():
            raise AssertionError((root / "provider.error").read_text())
        task = api("GET", "/" + ident)
        if task["status"] == status:
            return task
        assert task["status"] not in ("done", "blocked", "cancelled"), task
        time.sleep(.08)
    raise TimeoutError(ident, status, api("GET"))


def test_graph(root, call, api):
    call("project", "pause", "p")
    low = api("POST", data={"task_id": "low", "title": "Low", "priority": 0})
    assert low["thread_id"] == "low" and low["version"] == 1 and low["status"] == "todo"
    high = call("task", "add", "p", "--id", "high", "--title", "High", "--thread", "urgent",
                "--description", "Write report", "--acceptance", "Saved", "--priority", "80")
    assert high["thread_id"] == "urgent" and high["acceptance"] == "Saved"
    assert high["description"] == "Write report" and high["version"] == 1
    join = call("task", "add", "--id", "join", "--title", "Join", "--depends", "high,low",
                "--priority", "100", "--project", "p")
    assert set(join["depends_on"]) == {"high", "low"}
    high = api("PATCH", "/high", {"version": 1, "priority": 90})
    assert high["version"] == 2 and high["priority"] == 90
    api("PATCH", "/high", {"version": 1, "title": "stale"}, reject=True)
    api("PATCH", "/high", {"priority": 10}, reject=True)
    api("PATCH", "/high", {"version": 2, "priority": 101}, reject=True)
    assert call("task", "show", "high", "--project", "p") == high
    changed = call("task", "update", "p", "low", "--version", "1", "--depends", "high")
    assert changed["depends_on"] == ["high"]
    low = call("task", "update", "p", "low", "--clear-depends", "--title", "Independent")
    assert not low.get("depends_on") and low["title"] == "Independent"

    manual = call("task", "add", "p", "--id", "manual", "--title", "Manual")
    api("POST", "/manual/complete", {}, reject=True)
    api("POST", "/manual/start", {"version": manual["version"]}, reject=True)
    blocked = call("task", "block", "p", "manual", "--version", "1")
    assert blocked["status"] == "blocked"
    st = call("project", "status", "p")
    assert (st["pending"], st["pending_tasks"], st["blocked_tasks"]) == (0, 3, 1), st
    api("POST", "/manual/reopen", {"version": 1}, reject=True)
    assert call("task", "reopen", "p", "manual")["status"] == "todo"
    assert call("task", "cancel", "p", "manual")["status"] == "cancelled"
    call("task", "add", "p", "--id", "signed", "--title", "Sign off")
    signed = call("task", "complete", "p", "signed", "--result", "approved")
    assert signed["status"] == "done" and signed["result"] == "approved"
    call("task", "claim", "high", "--project", "p", fail=True)
    call("task", "release", "p", "high", fail=True)
    api("POST", "/claim", {"task_id": "high", "run_id": "not-live"}, reject=True)
    assert call("task", "ready", "p") == api("GET", "?ready=true") == [high, low]
    tasks = call("task", "list", "p")
    assert {t["task_id"] for t in tasks} == {"high", "low", "join", "manual", "signed"}
    assert {t["task_id"]: t for t in tasks} == {t["task_id"]: t for t in api("GET")}
    assert not call("run", "list", "p")

    call("project", "resume", "p")
    done = wait_for(root, api, "join", "done")
    runs = list(reversed(call("run", "list", "p")))
    assert [r["thread_id"] for r in runs] == ["urgent", "low", "join"], runs
    assert all(r["state"] == "completed" for r in runs), runs
    saved = call("file", "get", "p", REPORT)
    assert saved["content"] == "high\njoined\n"
    # Replay from the client after the terminal action, never from the worker.
    run = runs[-1]["run_id"]
    assert done["result"] == run
    revision = call("project", "status", "p")["revision"]
    assert call("task", "complete", "p", "join", "--run", run, "--result", run) == done
    assert api("GET", "/join") == done and call("file", "get", "p", REPORT) == saved
    assert call("project", "status", "p")["revision"] == revision


def test_handoff(root, call, api):
    call("task", "add", "p", "--id", "ask", "--title", "Choose colour")
    waiting = wait_for(root, api, "ask", "waiting")
    question, = call("question", "list", "p", "--state", "open")
    assert waiting["question_id"] == question["question_id"] and question["thread_id"] == "ask"
    assert not call("task", "ready", "p")
    assert call("file", "get", "p", NOTE)["content"] == "colour="

    # Other work can proceed while the question is open.
    call("project", "pause", "p")
    for ident in (*RETRIES, "unclaimed"):
        call("task", "add", "p", "--id", ident, "--title", ident)
    call("project", "resume", "p")
    for ident in RETRIES:
        wait_for(root, api, ident, "done")
    wait_for(root, api, "unclaimed", "blocked")
    assert api("GET", "/ask") == waiting
    assert not call("task", "ready", "p")
    call("question", "answer", "p", question["question_id"], "--text", "blue")
    wait_for(root, api, "ask", "done")
    assert call("file", "get", "p", NOTE)["content"] == "colour=blue"
    assert not call("question", "list", "p", "--state", "open")
    assert not call("task", "ready", "p")

    runs = call("run", "list", "p")
    assert len({r["run_id"] for r in runs}) == len(runs)
    for ident in (*RETRIES, "ask"):
        last, first = [r for r in runs if r["thread_id"] == ident]
        assert last["state"] == "completed" and last["run_id"] != first["run_id"]
        assert call("task", "show", "p", ident)["result"] == last["run_id"]
    missed = [r for r in runs if r["thread_id"] == "unclaimed"]
    assert len(missed) == 3, missed
    return question["request"]["resume"]["work_ref"]


def test_legacy_actions(root, call):
    for action in ("send", "silent"):
        call("work", "dispatch", "p", "--id", action, "--goal", "Legacy action test",
             "--output", "artifacts/legacy.txt", "--contains", action + " delivered", "--steps", "1")
        end = time.monotonic() + 10
        while time.monotonic() < end:
            if (root / "provider.error").exists():
                raise AssertionError((root / "provider.error").read_text())
            job = next(x for x in call("work", "list", "p") if x["work_id"] == action)
            if job["state"] != "ready":
                assert job["state"] == "completed", job
                break
            time.sleep(.08)
        else:
            raise TimeoutError(action)


def test_daemon_restart(root):
    root.mkdir()
    with host(root, crash=True) as (call, api):
        call("task", "add", "p", "--id", "restart", "--title", "Cold restart")
        end = time.monotonic() + 10
        while not (root / "claimed").exists():
            if time.monotonic() > end or (root / "provider.error").exists():
                raise TimeoutError("claim", api("GET"))
            time.sleep(.03)
        first = api("GET", "/restart")
        assert first["status"] == "running"
    with host(root, restart=True) as (call, api):
        task = wait_for(root, api, "restart", "done")
        assert task["attempts"] == 2 and task["result"] != first["run_id"]
        logs = call("logs", "p", "--task", "restart", "--kind", "run")["items"]
        assert any(r["run_id"] == first["run_id"] and r["state"] == "interrupted"
                   and r["previous"] == "running" for r in logs), logs
        assert any(r["run_id"] == task["result"] and r["state"] == "completed" for r in logs), logs
        api("POST", "/restart/complete", {"run_id": first["run_id"]}, reject=True)
        assert not call("task", "ready", "p")
        if sys.platform.startswith("linux"):
            assert not (root / "orphan").exists(), "old provider kept running after daemon death"
            assert not (root / "orphan-child").exists(), "provider child survived daemon death"
    print("PASS: daemon crash, CLI lifecycle, automatic recovery and fencing")


def verify(root):
    test_daemon_restart(root / "cold")
    with host(root, enabled=False) as (call, _):
        call("task", "list", "p", fail=True)
    with host(root) as (call, api):
        initial = {f["path"] for f in call("file", "list", "p")}
        test_graph(root, call, api)
        resume = test_handoff(root, call, api)
        files = {f["path"] for f in call("file", "list", "p")}
        assert files == initial | {REPORT, NOTE, resume, "artifacts/draft.txt"}, files
        test_legacy_actions(root, call)
    project = root / "data" / "p"
    unexpected = [p for p in project.rglob("*") if "task" in p.name.lower()]
    assert project.is_dir() and not unexpected, unexpected
    print("PASS: task graph, priority, saved materials, replay, retries, leases, Q&A and blocking")


if __name__ == "__main__":
    if not __debug__:
        sys.exit("Run without -O")
    if sys.argv[1:] == ["--fixture"]:
        try:
            fixture()
            print('{"type":"turn.completed"}')
        except Exception:
            (Path.home() / "provider.error").write_text(traceback.format_exc())
            raise
    else:
        with tempfile.TemporaryDirectory() as folder:
            verify(Path(folder).resolve())
