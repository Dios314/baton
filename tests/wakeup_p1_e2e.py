"""Offline subscriptions regression. Run python3 tests/wakeup_p1_e2e.py after make server."""

from contextlib import contextmanager
from datetime import datetime
import hashlib
import json
from pathlib import Path
import re
import select
import subprocess
import sys
import tempfile
import time


BIN = Path(__file__).resolve().parents[1] / "bin"
REPORT = "artifacts/report.json"
GATE = "inputs/gate.txt"
VERIFY = r"""set -eu
[[ $BATON_SCRIPT_ID == verify && -n $BATON_EVENT_ID ]]
IFS= read -r payload
printf '%s\n' "$payload"
"""
CHECK = """set -eu
IFS= read -r gate < inputs/gate.txt
case "$gate" in
  waiting) echo '{"state":"unknown","fingerprint":"v0","summary":"waiting"}' ;;
  ready)   echo '{"state":"true","fingerprint":"v1","summary":"ready"}' ;;
  *) exit 9 ;;
esac
"""


@contextmanager
def host(root):
    # Keep the database across a restart, but never inherit a real API or provider.
    env = {"HOME": str(root), "TMPDIR": str(root), "PATH": str(root),
           "ALWAYSON_AO_BIN": str(BIN / "baton"), "ALWAYSON_CODEX_BIN": str(root / "codex")}
    cmd = [BIN / "batond", "-addr", "127.0.0.1:0", "-data", root / "data",
           "-agent", "codex", "-long-work", "-session-timeout", "15s"]
    with subprocess.Popen(cmd, env=env, cwd=root, stderr=subprocess.PIPE, text=True) as proc:
        try:
            assert select.select([proc.stderr], [], [], 8)[0], "batond startup timed out"
            line = proc.stderr.readline()
            match = re.search(r"http://127\.0\.0\.1:\d+", line)
            assert match, line
            api = match[0] + "/api"

            def call(*args, data=None, reject=None):
                result = subprocess.run([BIN / "baton", "--api", api, *args], cwd=root,
                                        env=env, input=data, capture_output=True, text=True, timeout=8)
                if reject is not None:
                    assert result.returncode == 1 and f"HTTP {reject}" in result.stderr, result
                    return
                assert result.returncode == 0, result
                return json.loads(result.stdout)

            health = call("health")
            for feature in ("bash", "wakeups", "wakeup_subscriptions", "signals", "wake_checks"):
                assert health.get(feature) is True, (feature, health)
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
            assert proc.returncode == 0, proc.stderr.read()


def wait_for(call, command, ready, timeout=10):
    end = time.monotonic() + timeout
    while True:
        result = call(*command)
        if ready(result):
            return result
        if time.monotonic() >= end:
            raise TimeoutError(command, result, call("run", "list", "p"))
        time.sleep(.15)


def millis(stamp):
    # Go emits RFC3339Nano. Python 3.10 expects 3 or 6 fractional digits.
    stamp = re.sub(r"\.([0-9]+)", lambda m: "." + m[1][:6].ljust(6, "0"), stamp)
    return int(datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp() * 1000)


def put(call, path, content):
    revision = call("project", "status", "p")["revision"]
    call("file", "put", "p", path, "--file", "-", "--revision", str(revision), data=content)


def subscribe(call, key, limit, *trigger):
    rule = call("wakeup", "create", "p", "--key", key, "--target", "script:verify",
                "--thread", "audit", "--instruction", "Verify " + key,
                "--mode", "repeat", "--max-fires", str(limit), *trigger)
    assert rule["state"] == "armed" and rule["mode"] == "repeat", rule
    assert rule["max_fires"] == limit and not rule.get("fires"), rule
    return rule


def action(call, verb, key, expected):
    rule = call("wakeup", "get", "p", key)
    updated = call("wakeup", verb, "p", key, "--revision", str(rule["revision"]))
    assert updated["state"] == expected, updated


def history(call, key):
    return sorted(call("wakeup", "history", "p", key), key=lambda r: r["sequence"])


def consumed(call, key, count, timeout=10):
    def ready(rows):
        assert len(rows) <= count, rows
        assert all(r["state"] in ("pending", "claimed", "consumed") for r in rows), rows
        return len(rows) == count and all(r["state"] == "consumed" for r in rows)

    rows = wait_for(call, ("wakeup", "history", "p", key), ready, timeout)
    latest = max(rows, key=lambda r: r["sequence"])
    rule = call("wakeup", "get", "p", key)
    assert rule["fires"] == count and rule["receipt_id"] == latest["receipt_id"], rule
    assert rule["state"] == ("fired" if count == rule["max_fires"] else "armed"), rule
    return latest


def emit(call, key, *, source="ci", success=True, reject=None):
    return call("signal", "emit", "p", "--source", source, "--type", "build.completed",
                "--key", key, "--data", json.dumps({"success": success}), reject=reject)


def webhook(call, key, *, kind="build.completed", success=True, reject=None, **fields):
    body = dict(type=kind, source_event_id=key, payload={"success": success}, **fields)
    return call("api", "POST", "/projects/p/webhooks/ci", json.dumps(body), reject=reject)


def signals(call):
    rule = subscribe(call, "build", 3, "--on", "signal", "--source", "ci",
                     "--type", "build.completed", "--cooldown", "3s")
    assert rule["cooldown_seconds"] == 3, rule
    webhook(call, "invalid", source="other", reject=400)
    other = emit(call, "first", source="other")
    ignored = webhook(call, "ignored", kind="build.started")
    assert not history(call, "build")
    assert not call("event", "list", "p") and not call("run", "list", "p")

    first = emit(call, "first")
    assert emit(call, "first") == webhook(call, "first") == first
    emit(call, "first", success=False, reject=409)
    webhook(call, "first", success=False, reject=409)
    assert len(history(call, "build")) == 1
    second = webhook(call, "second", source="ci")
    assert webhook(call, "second") == emit(call, "second") == second
    a, b = history(call, "build")
    assert a["event_id"] != b["event_id"] and a["trigger_key"] != b["trigger_key"], (a, b)
    latest = consumed(call, "build", 2)
    run = call("run", "get", "p", latest["run_id"])
    assert millis(run["started_at"]) >= millis(a["observed_at"]) + 3000, (a, run)
    print("PASS: signal and webhook routing, idempotency, conflicts and cooldown")
    return {("other", "first"): other, ("ci", "ignored"): ignored,
            ("ci", "first"): first, ("ci", "second"): second}


def check_signals(call, records):
    saved = call("signal", "list", "p")
    assert len(saved) == len(records), saved
    assert {(s["source"], s["source_event_id"]): s for s in saved} == records, saved
    for pair, record in records.items():
        encoded = json.dumps(pair, separators=(",", ":")).encode()
        assert record["signal_id"] == "sig-" + hashlib.sha256(encoded).hexdigest()[:48], record
        assert record["type"] == ("build.started" if pair[1] == "ignored" else "build.completed"), record
        assert record["payload"] == {"success": True}, record


def files(call):
    put(call, REPORT, '{"v":0}')
    watch = subscribe(call, "watch", 4, "--on", "file.changed", "--path", REPORT,
                      "--cooldown", "1m")
    changed = subscribe(call, "changed", 3, "--until-file", REPORT, "--state", "changed", "--next")
    put(call, REPORT, '{"v":0}')
    assert not history(call, "watch") and not history(call, "changed")
    put(call, REPORT, '{"v":1}')
    first = consumed(call, "watch", 1)
    prior = consumed(call, "changed", 1)
    put(call, REPORT, '{"v":1}')
    assert history(call, "watch") == [first] and history(call, "changed") == [prior]

    call("wakeup", "pause", "p", "changed", "--revision", str(changed["revision"] + 1), reject=409)
    action(call, "pause", "changed", "paused")
    put(call, REPORT, '{"v":2}')
    assert history(call, "changed") == [prior]
    # A long cooldown gives a deterministic unclaimed receipt without a busy agent.
    old, pending = history(call, "watch")
    assert old == first and pending["state"] == "pending", pending
    event = call("event", "get", "p", pending["event_id"])
    assert event["ready_ms"] >= millis(first["observed_at"]) + watch["cooldown_seconds"] * 1000
    action(call, "pause", "watch", "paused")
    old, withdrawn = history(call, "watch")
    assert old == first and withdrawn["receipt_id"] == pending["receipt_id"]
    assert withdrawn["state"] == "withdrawn" and not withdrawn.get("run_id"), withdrawn
    action(call, "cancel", "watch", "cancelled")
    print("PASS: content deduplication, pause with pending delivery, withdrawal and cancellation")


def restart(call, records, before):
    for key, rows in before.items():
        assert history(call, key) == rows, key
    assert call("wakeup", "get", "p", "watch")["state"] == "cancelled"
    assert call("wakeup", "get", "p", "changed")["state"] == "paused"
    assert call("wakeup", "get", "p", "build")["state"] == "armed"
    assert webhook(call, "first") == records["ci", "first"]
    assert emit(call, "second") == records["ci", "second"]
    assert history(call, "build") == before["build"]
    records["ci", "third"] = webhook(call, "third")
    consumed(call, "build", 3)
    records["ci", "past-limit"] = emit(call, "past-limit")
    assert len(history(call, "build")) == 3
    check_signals(call, records)

    # Catch up on v2 without another edit, then require a new digest to fire again.
    action(call, "resume", "changed", "armed")
    consumed(call, "changed", 2)
    put(call, REPORT, '{"v":2}')
    assert len(history(call, "changed")) == 2
    put(call, REPORT, '{"v":3}')
    consumed(call, "changed", 3)
    assert history(call, "watch") == before["watch"]
    print("PASS: restart, persistent deduplication, firing limit, resume and catch-up")


def bash_check(call):
    put(call, GATE, "waiting\n")
    rule = subscribe(call, "gate", 1, "--until-check", "probe", "--interval", "5s")
    condition = rule["trigger"]["condition"]
    assert condition["check_id"] == "probe" and condition["interval_seconds"] == 5, rule
    unknown = wait_for(call, ("wakeup", "get", "p", "gate"),
                       lambda w: w.get("check_state") == "unknown" and w.get("checked_at"))
    assert unknown["state"] == "armed" and not history(call, "gate"), unknown
    assert unknown["check_due_ms"] > millis(unknown["checked_at"]), unknown
    put(call, GATE, "ready\n")
    consumed(call, "gate", 1, timeout=24)
    done = call("wakeup", "get", "p", "gate")
    assert done["check_state"] == "true" and done["check_fingerprint"] == "v1", done
    assert done["check_summary"] == "ready", done
    print("PASS: published Bash check, unknown backoff and true result from updated input")


def ledger(call):
    events = {e["event_id"]: e for e in call("event", "list", "p")}
    runs = {r["run_id"]: r for r in call("run", "list", "p")}
    for key, count in (("build", 3), ("watch", 2), ("changed", 3), ("gate", 1)):
        rows = history(call, key)
        assert [r["sequence"] for r in rows] == list(range(1, count + 1)), rows
        for receipt in rows:
            assert receipt["key"] == key and not receipt.get("leader_id"), receipt
            assert key in receipt["lineage"] and len(receipt["lineage"]) <= 8, receipt
            reason = "condition_met" if key in ("changed", "gate") else "event"
            assert receipt["reason"] == reason, receipt
            event = events.pop(receipt["event_id"])
            assert event["type"] == "wakeup.fired" and event["source"] == "scheduler", event
            assert event["script_id"] == "verify" and "wakeups" not in event["payload"], event
            for field in ("key", "revision", "receipt_id", "sequence", "reason"):
                assert event["payload"]["wakeup"][field] == receipt[field], (receipt, event)
            if key == "watch" and receipt["sequence"] == 2:
                assert receipt["state"] == "withdrawn" and event["state"] == "suppressed", event
                assert not event["attempts"] and not event.get("last_run_id"), event
                continue
            assert receipt["state"] == event["state"] == "consumed", receipt
            assert event["attempts"] == 1 and event["last_run_id"] == receipt["run_id"], event
            run = runs.pop(receipt["run_id"])
            assert run["agent"] == "bash" and run["script_id"] == "verify", run
            assert run["state"] == "completed" and run["exit_code"] == 0, run
            assert run["event_id"] == event["event_id"] and json.loads(run["stdout"]) == event["payload"], run
    assert not events and not runs, (events, runs)
    print("PASS: all history reconciled with unique events and real Bash deliveries")


def verify(root):
    (root / "bash").symlink_to("/bin/bash")
    provider = root / "codex"
    provider.write_text("#!/bin/sh\nexit 97\n")
    provider.chmod(0o700)
    with host(root) as call:
        call("project", "create", "p", "--title", "Subscriptions", "--goal", "Offline P1",
             "--agent", "codex")
        for name, body in (("verify", VERIFY), ("probe", CHECK)):
            call("script", "put", "p", name, "--file", "-", "--repair=false", data=body)
        records = signals(call)
        files(call)
        before = {key: history(call, key) for key in ("build", "watch", "changed")}
    with host(root) as call:
        restart(call, records, before)
        bash_check(call)
        ledger(call)


if __name__ == "__main__":
    if not __debug__:
        sys.exit("Run without -O")
    with tempfile.TemporaryDirectory() as folder:
        verify(Path(folder).resolve())
