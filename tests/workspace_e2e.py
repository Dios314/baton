"""One host in charge of two real workspaces, with an offline Codex fixture."""
from contextlib import contextmanager
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tempfile
import time

BIN = Path(__file__).resolve().parents[1] / "bin"
SCRIPT = r'''set -eu
if [ "$PWD" != "$BATON_WORKSPACE" ] || [ "$PWD" = "$BATON_ROOT" ]; then exit 1; fi
test -f "$BATON_ROOT/.alwayson/turn.json"
test "$(cat identity)" = "$BATON_PROJECT_ID"
touch started
for _ in {1..300}; do
    if [ -e resume ]; then break; fi
    sleep .05
done
test -e resume
cat identity > bash-result
cat identity > "$BATON_ROOT/artifacts/answer.txt"
pwd
'''


def fixture():
    base = Path(os.environ["BATON_ROOT"])
    assert base != Path.cwd() == Path(os.environ["BATON_WORKSPACE"])
    assert Path(os.environ["BATON_SKILL_PATH"]).is_file()
    assert json.loads((base / ".alwayson/turn.json").read_bytes())["event"]["type"]
    ident = Path("identity").read_text()
    assert ident == os.environ["BATON_PROJECT_ID"]
    Path("agent-result").write_text(ident)
    subprocess.run([os.environ["BATON_CLI_PATH"], "message", "send", "--text", ident],
                   check=True, stdout=subprocess.DEVNULL)
    print('{"type":"turn.completed"}')


def eventually(check):
    end = time.monotonic() + 8
    while time.monotonic() < end:
        if check():
            return
        time.sleep(.05)
    raise AssertionError("timeout: " + str(check))


@contextmanager
def host(root):
    runner = root / "codex"
    runner.write_text("#!/bin/sh\nexec " + shlex.join(
        [sys.executable, "-I", str(Path(__file__).resolve()), "--fixture"]) + ' "$@"\n')
    runner.chmod(0o700)
    env = {"HOME": str(root), "PATH": os.environ["PATH"], "ALWAYSON_CODEX_BIN": str(runner)}
    cmd = [BIN / "batond", "-addr", "127.0.0.1:0", "-data", root / "data",
           "-agent", "codex", "-long-work", "-session-timeout", "30s"]
    with subprocess.Popen(cmd, env=env, stderr=subprocess.PIPE, text=True) as proc:
        try:
            api = re.search(r"http://127\.0\.0\.1:\d+", proc.stderr.readline())[0] + "/api"

            def cli(*args, cwd=root, data=None):
                result = subprocess.run([BIN / "baton", *args], cwd=cwd, text=True, input=data,
                                        capture_output=True, timeout=15,
                                        env={**env, "BATON_API": api})
                assert not result.returncode, (args, result.stderr, result.stdout)
                return json.loads(result.stdout)
            yield cli, api
            assert proc.poll() is None
        finally:
            proc.terminate()
            proc.wait(timeout=8)


def verify(root):
    repos = {"first": root / "app a", "second": root / "项目 b"}
    for name, path in repos.items():
        (path / "src").mkdir(parents=True)
        (path / "identity").write_text(name)
        (path / "AGENTS.md").write_text("unchanged")
    with host(root) as (cli, api):
        for name, path in repos.items():
            expected = {"project_id": name, "path": str(path)}
            assert cli("init", name, "--title", "Repo-" + name, cwd=path) == expected
            assert cli("init", cwd=path) == expected
            assert cli("here", cwd=path / "src") == expected
            event = cli("chat", "send", name, "--text", name, "--agent", "codex")
            assert cli("event", "wait", name, event["event_id"], "--timeout", "10")["outcome"] == "send"
            assert (path / "agent-result").read_text() == name
            cli("script", "put", name, "check", "--file", "-", data=SCRIPT)

        # The second project owns the newest chat. The TUI must still select first.
        tmux = ["tmux", "-S", str(root / "tmux"), "-f", "/dev/null"]

        def active():
            return subprocess.run([*tmux, "has-session", "-t", "work"],
                                  stderr=subprocess.DEVNULL).returncode == 0

        try:
            subprocess.run([*tmux, "new-session", "-d", "-s", "work", "-x", "115", "-y", "32",
                            "-c", repos["first"] / "src", "env", "TERM=xterm-256color", "BATON_API=" + api, BIN / "baton"],
                           check=True)
            def shown():
                return subprocess.check_output([*tmux, "capture-pane", "-pt", "work"], text=True)
            eventually(lambda: "Repo-first" in shown() and "app a" in shown())
            events = {p: cli("script", "run", p, "check")["event_id"] for p in repos}
            eventually(lambda: all((path / "started").exists() for path in repos.values()))
            subprocess.run([*tmux, "send-keys", "-t", "work", "End", "Enter"], check=True)
            eventually(lambda: not active())
        finally:
            if active():
                subprocess.run([*tmux, "kill-session", "-t", "work"], check=True)
        for name, path in repos.items():
            assert not (path / "bash-result").exists()
            (path / "resume").touch()
            run = cli("event", "wait", name, events[name], "--timeout", "10")
            assert run["stdout"].strip() == str(path)
            assert (path / "bash-result").read_text() == name
            assert cli("file", "get", name, "artifacts/answer.txt")["content"] == name
            assert (path / "AGENTS.md").read_text() == "unchanged"
            assert not any((path / p).exists() for p in (".alwayson", ".agents", "artifacts", "work"))

    with host(root) as (cli, _):
        for name, path in repos.items():
            assert cli("here", cwd=path / "src")["project_id"] == name
            cli("project", "unbind", name)
            assert cli("here", cwd=path) == {}
            assert (path / "identity").read_text() == name
            assert cli("project", "bind", name, cwd=path)["path"] == str(path)
    print("PASS: shared daemon, two working directories, concurrent Bash, TUI exit and restart")


if __name__ == "__main__":
    if sys.argv[1:2] == ["--fixture"]:
        fixture()
    else:
        with tempfile.TemporaryDirectory() as folder:
            verify(Path(folder).resolve())
