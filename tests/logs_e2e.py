"""Trace a real Bash failure, wakeup, Q&A, retries and restarts via JSON logs."""

import json
from pathlib import Path
import select
import subprocess
import tempfile
import time

from cli_e2e import BIN, start
from tasks_e2e import host, wait_for


CANARY = "private-log-canary"


def check(page):
    rows = page["items"]
    seqs = [row["seq"] for row in rows]
    assert seqs == sorted(set(seqs)) and not page["gap"], page
    assert CANARY not in json.dumps(page)
    for row in rows:
        assert row["kind"] and row["action"] and row["at"].endswith("Z"), row
    return rows


def scripts(root):
    with start(root) as cli:
        h = cli("health")
        assert h["logs"] and h["system_logs"], h
        cli("project", "create", "p", "--title", CANARY, "--goal", CANARY, "--agent", "codex")
        cli("env", "set", "p", "STAGE", CANARY)
        conflict = cli("env", "set", "p", "STAGE", "stale", "--revision", "1", code=1)
        cli("script", "put", "p", "bad", "--file", "-", "--repair=false", data=b'cat >&2\nexit 7\n')
        args = ("script", "run", "p", "bad", "--key", CANARY, "--data", json.dumps({"p": CANARY}))
        event = cli(*args)["event_id"]
        cli("event", "wait", "p", event, "--timeout", "8", code=1)
        assert cli(*args)["event_id"] == event
        rows = check(cli("logs", "p", "--event", event))
        assert [r["state"] for r in rows if r["kind"] == "event" and r["action"] != "duplicate"] == [
            "pending", "claimed", "failed"
        ], rows
        assert rows[-1]["action"] == "duplicate", rows
        failed, = [r for r in rows if r["kind"] == "run" and r["state"] == "failed"]
        assert failed["exit_code"] == 7 and failed["reason"] and failed["script_id"] == "bad", failed
        assert check(cli("logs", "p", "--reason", "script_exit", "--state", "failed")) == [failed]
        assert check(cli("logs", "p", "--event-type", "script.run"))[0]["event_id"] == event
        assert any(r["action"] == "launch" and r["run_id"] == failed["run_id"] for r in rows)
        assert failed in check(cli("logs", "p", "--level", "error", "--run", failed["run_id"]))

        cli("script", "put", "p", "tick", "--file", "-", "--repair=false", data=b"true\n")
        cli("wakeup", "create", "p", "--key", "tick", "--target", "script:tick",
            "--thread", "clock", "--after", "1s", "--instruction", CANARY)
        deadline = time.monotonic() + 10
        while True:
            receipts = cli("wakeup", "history", "p", "tick")
            if receipts and receipts[0]["state"] == "consumed":
                break
            assert time.monotonic() < deadline, receipts
            time.sleep(.1)
        receipt, = receipts
        rows = check(cli("logs", "p", "--receipt", receipt["receipt_id"], "--kind", "wakeup_receipt"))
        assert [r["state"] for r in rows] == ["pending", "claimed", "consumed"], rows
        assert rows[-1]["run_id"] == receipt["run_id"]
        assert rows[-1] in check(cli("logs", "p", "--wakeup", "tick"))

        all_rows = check(cli("logs", "p", "--limit", "500"))
        assert not any(r["kind"] == "worker" for r in all_rows), all_rows
        after, collected = 0, []
        while True:
            page = cli("logs", "p", "--after", str(after), "--limit", "3")
            collected.extend(check(page))
            assert page["next"] > after
            after = page["next"]
            if not page["more"]:
                break
        assert collected == all_rows
        assert check(cli("logs", "p", "--before", str(after), "--limit", "2")) == all_rows[-3:-1]
        system = check(cli("logs", "--system", "--limit", "500"))
        bad, = [r for r in system if r.get("status") == 409]
        assert b"409" in conflict and bad["request_id"].encode() in conflict, conflict
        assert bad["project_id"] == "p" and bad["reason"] and "{" in bad["route"], bad
        assert check(cli("logs", "--system", "--request", bad["request_id"])) == [bad]
        assert check(cli("logs", "--system", "--limit", "500")) == system
    with start(root) as cli:
        assert failed in check(cli("logs", "p", "--event", event))
        lifecycle = check(cli("logs", "--system", "--kind", "daemon"))
        assert [r["action"] for r in lifecycle][:3] == ["start", "stop", "start"], lifecycle


def agents(root):
    with host(root) as (cli, api):
        url = (root / "api").read_text()
        cursor = cli("logs", "p")["latest"]
        cmd = [BIN / "baton", "--api", url, "logs", "p", "--follow", "--after", str(cursor),
               "--task", "ask", "--kind", "task", "--limit", "1"]
        with subprocess.Popen(cmd, stdout=subprocess.PIPE, bufsize=0) as follow:
            try:
                cli("task", "add", "p", "--id", "ask", "--title", CANARY)
                question = wait_for(root, api, "ask", "waiting")["question_id"]
                cli("question", "answer", "p", question, "--text", "blue")
                wait_for(root, api, "ask", "done")
                expected = check(cli("logs", "p", "--task", "ask", "--kind", "task"))
                assert {"running", "waiting", "done"} <= {r["state"] for r in expected}
                for row in expected:
                    assert select.select([follow.stdout], [], [], 5)[0], "follow stalled"
                    assert json.loads(follow.stdout.readline()) == row
            finally:
                follow.terminate()
                follow.wait(timeout=5)
        rows = check(cli("logs", "p", "--question", question, "--kind", "question"))
        assert [r["state"] for r in rows if r["state"] != r.get("previous")] == ["open", "answered"], rows
        assert rows[-1]["task_id"] == "ask" and rows[-1]["receipt_id"], rows
        assert not any(word in json.dumps(rows) for word in ("Which colour?", "blue"))
        cli("task", "add", "p", "--id", "crash", "--title", CANARY)
        assert wait_for(root, api, "crash", "done")["attempts"] == 2
        rows = check(cli("logs", "p", "--task", "crash", "--kind", "run"))
        transitions = [r for r in rows if r["state"] != r.get("previous")]
        assert [r["state"] for r in transitions] == ["running", "failed", "running", "completed"], rows
        first, failure, retry, done = transitions
        assert failure["reason"] and first["run_id"] == failure["run_id"]
        assert done["run_id"] == retry["run_id"] != first["run_id"]


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as folder:
        scripts(Path(folder) / "scripts")
        agents(Path(folder))
    print("PASS: JSON timeline, deduplication, redaction, filters, wakeup, restart, follow, Q&A and retry")
