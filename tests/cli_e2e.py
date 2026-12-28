"""Exercise both compiled binaries and real Bash with a local Codex stand-in."""

import contextlib
import json
import os
import pathlib
import re
import subprocess
import tempfile
import time

BIN = pathlib.Path(__file__).resolve().parents[1] / "bin"
PROVIDER = r"""#!/bin/sh
set -eu
cat >/dev/null
case "$*" in *"--model gpt-6.3-astra --effort max -"*) :;; *) exit 12;; esac
cat >artifacts/count.sh <<'SCRIPT'
set -eu
if [[ $# -gt 0 && "$1" == --self-test ]]; then echo ALWAYSON_OK; exit 0; fi
printf '%s\n' "$AO_THREAD_ID"
SCRIPT
echo '{"type":"item.completed","item":{"type":"agent_message","text":"ready"}}'
echo '{"type":"turn.completed","usage":{"total_tokens":7}}'
"""


@contextlib.contextmanager
def start(root):
    provider = root.parent / "provider"
    provider.write_text(PROVIDER)
    provider.chmod(0o700)
    env = {
        "HOME": str(root.parent),
        "PATH": os.environ["PATH"],
        "ALWAYSON_CODEX_BIN": str(provider),
        "ALWAYSON_CODEX_MODEL": "gpt-6.3-astra",
        "ALWAYSON_CODEX_EFFORT": "max",
    }
    cmd = [
        BIN / "alwayson",
        "-addr",
        "127.0.0.1:0",
        "-web=",
        "-data",
        root,
        "-agent",
        "codex",
        "-long-work",
    ]
    with subprocess.Popen(cmd, env=env, stderr=subprocess.PIPE, text=True) as proc:
        try:
            base = (
                re.search(r"http://127\.0\.0\.1:\d+", proc.stderr.readline())[0]
                + "/api"
            )

            def ao(*args, data=None, raw=False, code=0):
                r = subprocess.run(
                    [BIN / "ao", *args],
                    check=False,
                    input=data,
                    capture_output=True,
                    env={**env, "AO_API": base},
                    timeout=25,
                )
                assert r.returncode == code, (args, r.stderr)
                if code:
                    assert r.stderr and not r.stdout
                    return r.stderr
                return r.stdout if raw else json.loads(r.stdout)

            yield ao
        finally:
            proc.terminate()
            proc.wait(timeout=15)
            assert not proc.returncode, proc.stderr.read()


def test(folder):
    with start(folder / "source") as ao:
        assert ao("health")["bash"]
        ao(
            "project",
            "create",
            "p",
            "--title",
            "CLI",
            "--goal",
            "test",
            "--agent",
            "codex",
        )
        assert ao("project", "list")[0]["project_id"] == "p"
        ao("script", "put", "p", "count", "--goal", "count", "--retry-safe")
        assert ao("script", "get", "p", "count")["timeout_seconds"] == 1800
        run = ["script", "run", "p", "count", "--key", "a"]
        assert ao(*run, "--stdout", raw=True) == b"main\n"
        assert ao(*run, "--wait")["exit_code"] == 0
        runs = ao("run", "list", "p")
        assert [r["phase"] for r in runs] == ["execute", "build"]
        assert (
            runs[1]["effort"] == "max"
            and runs[0]["script_sha256"] == runs[1]["script_sha256"]
        )
        assert b"409" in ao(*run, "--data", '{"different":1}', code=1)
        ao("script", "put", "p", "echo", "--file", "-", "--timeout", "17", data=b"cat\n")
        assert ao("script", "get", "p", "echo")["timeout_seconds"] == 17
        payload = b'{"id":9007199254740993,"text":"$HOME; $(do-not-run)"}'
        assert (
            ao(
                "script",
                "run",
                "p",
                "echo",
                "--data",
                "-",
                "--stdout",
                data=payload,
                raw=True,
            )
            == payload + b"\n"
        )
        ao(
            "script",
            "put",
            "p",
            "count",
            "--version",
            "2",
            "--file",
            "-",
            "--repair",
            "--retry-safe",
            data=b"exit 7\n",
        )
        e = ao("script", "run", "p", "count", "--thread", "repaired")
        assert (
            ao("event", "wait", "p", e["event_id"], "--stdout", raw=True)
            == b"repaired\n"
        )
        runs = ao("run", "list", "p")
        assert [r["phase"] for r in runs[:3]] == ["execute", "repair", "execute"]
        assert runs[2]["exit_code"] == 7
        ao("timer", "add", "p", "morning", "--daily", "09:00", "--script", "count")
        ao("timer", "cancel", "p", "morning", "--version", "1")
        ao("project", "pause", "p")
        archive = ao("project", "export", "p", raw=True)
        assert archive.startswith(b"PK")

    with start(folder / "target") as ao:
        assert ao("project", "import", "-", data=archive)["status"] == "frozen"
        ao("project", "activate", "p", "--source-stopped")
        assert ao("script", "get", "p", "count")["version"] == 4
        assert len(ao("script", "versions", "p", "count")) == 4
        assert ao("script", "version", "p", "count", "3")["content"] == "exit 7\n"
        ao(
            "timer",
            "add",
            "p",
            "now",
            "--script",
            "count",
            "--thread",
            "timer",
            "--at",
            "2020-01-01T00:00:00Z",
        )
        for _ in range(80):
            runs = ao("api", "GET", "/projects/p/runs")
            if runs[0].get("stdout") == "timer\n":
                break
            time.sleep(0.1)
        assert runs[0].get("stdout") == "timer\n" and len(runs) == 7
        assert sum(r["agent"] == "codex" for r in runs) == 2
        ao("script", "disable", "p", "count", "--version", "4")
        assert b"409" in ao("script", "run", "p", "count", code=1)
        print(
            "PASS: CLI, Bash, build, repair, idempotency, stdin, stdout, timers, versions, ZIP transfer"
        )


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("Run without -O")
    with tempfile.TemporaryDirectory() as tmp:
        test(pathlib.Path(tmp))
