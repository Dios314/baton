"""Run an isolated Always-on recovery test with a simulated CLI and no vendor calls."""

import concurrent.futures
import contextlib
import hashlib
import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request

# Read the current work state only. Earlier versions also appear in history.
FAKE = r"""#!/usr/bin/env python3
import json, pathlib, sys, uuid
sys.stdin.read()
P = pathlib.Path
turn = json.loads(P(".alwayson/turn.json").read_text())
w, ev = turn["work"], turn["event"]
n = w["version"] + 1
f = P(w["output"])
expected = "".join("task-%02d\n" % j for j in range(1, n))
if n == 16 and ev["type"] == "work.continue":
    action = {"alwayson":"ask_user", "question":"Please confirm the batch."}
    P(".alwayson/result.json").write_text(json.dumps(action))
else:
    if n == 16:
        assert ev["type"] == "question.answered"
        assert ev["payload"]["answers"][0]["text"] == "confirmed"
    wanted = expected + "task-%02d\n" % n
    if "recovery" in turn:
        assert n in [7, 33] and turn["recovery"]["restored"] == [str(f)]
        assert f.read_text() == wanted
        assert not P(".alwayson/result.json").exists()
    else:
        assert (f.read_text() if f.exists() else "") == expected
        f.write_text(wanted)
    if n in [7, 33] and "recovery" not in turn:
        P(".alwayson/result.json").write_text('{"alwayson":"checkpoint","summary":')
    else:
        control = "done.txt" if n == 40 else "progress.txt"
        P(".alwayson", control).write_text("Checked batch %d" % n)
print(json.dumps({"type":"result","subtype":"success","result":"ok","session_id":str(uuid.uuid4()),"usage":{"total_tokens":1}}))
"""


@contextlib.contextmanager
def host(root):
    fake = root.parent / "client"
    fake.write_text(FAKE)
    fake.chmod(0o700)
    env = {
        "PATH": os.environ["PATH"],
        "HOME": str(root.parent),
        "ALWAYSON_CODEBUDDY_BIN": str(fake),
        "ALWAYSON_CODEBUDDY_MODEL": "simulator",
    }
    cmd = [
        str(pathlib.Path(sys.argv[1]).resolve()),
        "-addr",
        "127.0.0.1:0",
        "-data",
        str(root),
        "-web=",
        "-agent",
        "codebuddy",
        "-long-work",
        "-session-timeout",
        "10s",
    ]
    with subprocess.Popen(
        cmd, env=env, cwd=root.parent, stderr=subprocess.PIPE, text=True
    ) as proc:
        try:
            line = proc.stderr.readline()
            address = re.search(r"http://127\.0\.0\.1:\d+", line)
            if not address:
                raise RuntimeError("Failed to start local test host: " + line)
            url = address.group(0) + "/api"

            def api(route, data=None, status=200):
                kind = (
                    "application/zip" if isinstance(data, bytes) else "application/json"
                )
                if data is not None and not isinstance(data, bytes):
                    data = json.dumps(data).encode()
                if not route.startswith("/"):
                    route = "/projects/batches/" + route
                req = urllib.request.Request(url + route, data, {"Content-Type": kind})
                opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
                try:
                    response = opener.open(req, timeout=10)
                except urllib.error.HTTPError as err:
                    response = err
                with response as r:
                    raw = r.read()
                    if status is None:
                        return r.status
                    assert r.status == status, (route, r.status, raw[:160])
                    if r.headers.get_content_type() == "application/zip":
                        return raw
                    return json.loads(raw)

            health = api("/health")
            assert health["agent"] == "codebuddy" and health["long_work"]
            assert any(
                a["name"] == "codebuddy"
                and a["available"]
                and a.get("model") == "simulator"
                for a in health["agents"]
            )
            yield api
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=12)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
                raise
            if proc.returncode:
                raise RuntimeError(proc.stderr.read())


def wait(api, target, version):
    deadline = time.monotonic() + 35
    while time.monotonic() < deadline:
        (w,) = api("work")
        if w["state"] != "ready":
            assert (w["state"], w["version"]) == (target, version), w
            print(target, "version", version, flush=True)
            return w
        time.sleep(0.05)
    raise TimeoutError(w)


def swarm(action):
    barrier = threading.Barrier(20, timeout=10)

    def one(_):
        barrier.wait()
        return action()

    with concurrent.futures.ThreadPoolExecutor(20) as pool:
        return list(pool.map(one, range(20)))


def retry(api, w):
    key = w["failed_event_id"]
    failed = api("runs")[0]
    assert failed["state"] == "failed" and failed["event_id"] == key
    path = "artifacts/batches.txt"
    assert failed["drafts"] == [path]
    draft = api("runs/" + failed["run_id"] + "/draft?path=" + path)
    current = api("file?path=" + path)
    assert draft["content"] == current["content"] + f"task-{w['version'] + 1:02d}\n"
    statuses = swarm(lambda: api("events/" + key + "/retry", {}, None))
    assert statuses.count(200) == 1 and statuses.count(409) == 19, statuses
    print("20 concurrent retry requests: 1 accepted, 19 rejected", flush=True)


def test(folder):
    with host(folder / "first") as api:
        api(
            "/projects",
            {
                "project_id": "batches",
                "title": "test",
                "goal": "Check batch sequence",
                "agent": "codebuddy",
            },
        )
        api(
            "work",
            {
                "work_id": "review",
                "thread_id": "main",
                "goal": "Produce 40 records",
                "output": "artifacts/batches.txt",
                "must_contain": "task-40",
                "max_steps": 40,
            },
        )
        wait(api, "failed", 6)
        api("pause", {})
        snap = api("export", {})

    with host(folder / "second") as api:
        assert api("/imports", snap)["status"] == "frozen"
        api("activate", {"source_stopped": True})
        retry(api, wait(api, "failed", 6))
        wait(api, "waiting_human", 15)
        assert api("status")["pending"] == 0

    with host(folder / "second") as api:
        wait(api, "waiting_human", 15)
        (q,) = api("questions")
        qid = q["question_id"]
        route = "questions/" + qid + "/answer"
        answer = {
            "question_id": qid,
            "question_rev": q["question_rev"],
            "answers": [{"id": "answer", "text": "confirmed"}],
        }
        receipts = swarm(lambda: api(route, answer)["answer_id"])
        assert len(set(receipts)) == 1
        api(route, {**answer, "answers": [{"id": "answer", "text": "wrong"}]}, 409)
        print(
            "20 concurrent answers: 1 receipt; conflicting answer rejected", flush=True
        )
        retry(api, wait(api, "failed", 32))
        work = wait(api, "completed", 40)
        runs, events = api("runs"), api("events")
        assert len(runs) == len({r["session_id"] for r in runs}) == 43
        assert all(
            r["model"] == "simulator" and r["usage_reported"] and r["tokens"] == 1
            for r in runs
        )
        assert len(events) == 41 and all(e["state"] == "consumed" for e in events)
        failed = {r["run_id"] for r in runs if r["state"] == "failed"}
        restored = {r["restored_from"] for r in runs if "restored_from" in r}
        assert len(failed) == 2 and failed == restored
        assert sum(r["state"] == "completed" for r in runs) == 41
        final = api("file?path=artifacts/batches.txt")["content"]
        assert final == "".join(f"task-{j:02d}\n" for j in range(1, 41))
        assert work["evidence_sha256"] == hashlib.sha256(final.encode()).hexdigest()
        for _ in range(100):
            out = api("outbox")
            if len(out) == 2 and all(m["state"] == "delivered" for m in out):
                break
            time.sleep(0.05)
        assert len(out) == 2 and all(m["state"] == "delivered" for m in out), out
        st = api("status")
        assert st["failed"] == st["pending"] == st["waiting"] == 0 and not st.get(
            "owner"
        )
        print(
            "PASS: 43 simulated sessions, 41 consumed events, 40 unique batches, 2 drafts, 2 notifications, no outstanding work"
        )


if __name__ == "__main__":
    if len(sys.argv) != 2 or not __debug__:
        sys.exit("Usage: python3 recovery_e2e.py /path/to/bin/alwayson (without -O)")
    with tempfile.TemporaryDirectory() as tmp:
        test(pathlib.Path(tmp))
