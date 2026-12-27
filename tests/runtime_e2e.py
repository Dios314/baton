"""Run the compiled CLI against five local provider fixtures and real Bash."""

import contextlib
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import zipfile


BIN = Path(__file__).resolve().parents[1] / "bin"
NATIVE = {
    "codebuddy": (".codebuddy", "CODEBUDDY.md"),
    "claude": (".claude", "CLAUDE.md"),
    "qodercli": (".qoder", "AGENTS.md"),
    "codex": (".agents", "AGENTS.md"),
    "agy": (".agents", ".agents/rules/baton.md"),
}


def fixture():
    env = os.environ
    agent = env["BATON_AGENT"]
    root, rules = NATIVE[agent]
    turn = json.loads(Path(".alwayson/turn.json").read_bytes())
    assert not any(k.startswith("BATON_SECRET_") for k in env)
    assert env["BATON_PROFILE"] == turn["runtime"]["profile"] == "dev"
    assert env["STAGE"] == "dev" and env["EXTRA"] == "yes"
    assert "release notes" in Path(rules).read_text()
    assert Path(env["BATON_NATIVE_SKILL_PATH"]).samefile(f"{root}/skills/baton/SKILL.md")
    assert Path(f"{root}/skills/release/docs/note.txt").read_text() == "word"
    assert "release" in turn["runtime"]["skills"]
    assert sys.argv[sys.argv.index("--model") + 1] == "fixture-model"
    secret = env["PROBE_TOKEN"]
    assert secret not in json.dumps(turn) and secret not in repr(sys.argv)
    if agent == "codex":
        path = Path(env["CODEX_HOME"]) / "config.toml"
        data = path.read_text()
        assert "mcp_servers.fixture" in data and secret in data
    else:
        if agent == "agy":
            path = Path(sys.argv[sys.argv.index("--add-dir") + 1]) / ".agents/mcp_config.json"
        else:
            path = Path(sys.argv[sys.argv.index("--mcp-config") + 1])
        servers = json.loads(path.read_bytes())["mcpServers"]
        assert servers["fixture"]["env"]["TOKEN"] == secret
        assert servers["remote"]["headers"]["Authorization"] == "Bearer " + secret
    assert path.stat().st_mode & 0o777 == 0o600
    proof = hashlib.sha256(secret.encode()).hexdigest()
    Path("artifacts/probe.txt").write_text(agent + " " + proof)
    if agent == "codex":
        print(json.dumps({"type": "item.completed", "item": {"type": "agent_message", "text": "ok"}}))
        print(json.dumps({"type": "turn.completed"}))
    elif agent == "agy":
        print(json.dumps({"status": "SUCCESS", "response": "ok"}))
    else:
        print(json.dumps({"type": "result", "subtype": "success", "result": "ok"}))


@contextlib.contextmanager
def serve(root, pin):
    root.mkdir()
    provider = root / "fixture"
    provider.write_text(f"#!{sys.executable}\nimport runpy\nrunpy.run_path({str(Path(__file__).resolve())!r})['fixture']()\n")
    provider.chmod(0o700)
    env = {"PATH": os.environ["PATH"], "HOME": str(root), "BATON_SECRET_PROBE": pin}
    for agent in NATIVE:
        env["ALWAYSON_" + agent.upper() + "_BIN"] = str(provider)
    cmd = [BIN / "batond", "-addr", "127.0.0.1:0", "-data", root / "data", "-agent", "codebuddy"]
    with subprocess.Popen(cmd, env=env, stderr=subprocess.PIPE) as proc:
        try:
            api = re.search(rb"http://127\.0\.0\.1:\d+", proc.stderr.readline())[0].decode() + "/api"

            def call(*args, raw=False, data=None, fail=False):
                p = subprocess.run([BIN / "baton", "--api", api, *args], env=env, input=data,
                                   capture_output=True, timeout=15)
                assert (p.returncode != 0) == fail, (args, p.stderr)
                assert pin.encode() not in p.stderr and pin.encode() not in p.stdout
                if not fail:
                    return p.stdout if raw else json.loads(p.stdout)

            yield call
        finally:
            proc.terminate()
            proc.wait(timeout=10)


def invoke(cli, agent, secret):
    v = cli("profile", "inspect", "p")
    assert v["ready"] and v["agent"]["name"] == agent and v["skills"]["release"]["version"] == "1"
    ev = cli("event", "send", "p", json.dumps({"source": "test", "type": "user.message",
             "thread_id": "dev", "source_event_id": agent + str(v["revision"]), "payload": {}}))
    r = cli("event", "wait", "p", ev["event_id"], "--timeout", "10")
    assert r["agent"] == agent and r["model"] == "fixture-model"
    assert r["runtime"]["skills"] == v["skills"]
    content = cli("file", "get", "p", "artifacts/probe.txt")["content"]
    assert content == agent + " " + hashlib.sha256(secret.encode()).hexdigest()


def check_env_editor(cli):
    # Project-only reveal must preserve stored references and never resolve a host secret.
    assert cli("health")["environment_editor"]
    current = cli("env", "list", "p")
    assert current["items"] == ["EXTRA", "PROBE_TOKEN", "STAGE"]
    assert current["profile_keys"] == ["STAGE"]
    assert "secret.PROBE" not in json.dumps(current)
    cli("env", "reveal", "p", fail=True)
    old = cli("env", "reveal", "p", "--show-values")
    assert old["project_id"] == "p" and old["revision"] == current["revision"]
    assert old["items"] == {"EXTRA": "yes", "STAGE": "base", "PROBE_TOKEN": "${secret.PROBE}"}
    rev = str(old["revision"])
    new = dict(old["items"], STAGE="pre-release", REGION="try=me #literal")
    payload = json.dumps(new).encode()
    cli("env", "replace", "p", "-", data=payload, fail=True)
    for bad in (b'{"EXTRA":null}', b'{"A":"a","A":"b"}', b'{"A":"a","PATH":"bad"}',
                b'{"EXTRA":"applied?","PROBE_TOKEN":"plaintext"}'):
        cli("env", "replace", "p", "-", "--revision", rev, data=bad, fail=True)
    assert cli("env", "reveal", "p", "--show-values") == old
    saved = cli("env", "replace", "p", "-", "--revision", rev, data=payload)
    assert saved == {"ok": True, "revision": int(rev) + 1}
    cli("env", "replace", "p", "-", "--revision", rev, data=b"{}", fail=True)
    latest = cli("env", "reveal", "p", "--show-values")
    assert latest["items"] == new and latest["active"] == "dev"
    for view in (cli("env", "list", "p"), cli("project", "overview", "p"), cli("profile", "inspect", "p")):
        assert "try=me" not in json.dumps(view) and "secret.PROBE" not in json.dumps(view)
    print("PASS: opt-in environment reveal, atomic replace, profile precedence, stale revision rejection")


def verify(root):
    with serve(root / "first", "fixture-pin-one") as cli:
        cli("project", "create", "p", "--title", "Runtime", "--goal", "Test")
        assert cli("env", "list", "p")["items"] == []
        assert cli("profile", "inspect", "p")["env_keys"] == []
        cli("env", "set", "p", "MAX_TOKENS", "100")
        assert cli("env", "list", "p")["items"] == ["MAX_TOKENS"]
        cli("env", "unset", "p", "MAX_TOKENS")
        original = cli("file", "get", "p", "AGENTS.md")["content"]
        rev = cli("project", "status", "p")["revision"]
        cli("file", "put", "p", "inputs/rules.md", "--file", "-", "--revision", str(rev), data=b"release notes")
        cli("env", "set", "p", "STAGE", "base")
        cli("env", "set", "p", "EXTRA", "yes")
        cli("env", "set", "p", "PROBE_TOKEN", "${secret.PROBE}")
        cli("env", "set", "p", "STAGE", "stale", "--revision", str(rev), fail=True)
        cli("env", "set", "p", "PROBE_TOKEN", "plaintext", fail=True)
        cli("env", "set", "p", "BATON_API", "stale", fail=True)
        cli("env", "set", "p", "PATH", "/tmp", fail=True)
        cli("profile", "put", "p", "broken", '{"skills":["none"]}', fail=True)
        cli("mcp", "add", "p", "bad", '{"url":"http://me:abc@example.org"}', fail=True)
        cli("api", "POST", "/projects/p/runtime", json.dumps({
            "op": "skill.install", "name": "bad", "value": {"files": {"SKILL.md": "safe", "../escape": "no"}}
        }), fail=True)
        skill = root / "release"
        (skill / "docs").mkdir(parents=True)
        (skill / "SKILL.md").write_text("Read docs/note.txt")
        (skill / "docs/note.txt").write_text("word")
        cli("skill", "install", "p", skill, "--version", "1")
        cli("mcp", "add", "p", "fixture", '{"command":"true","env":{"TOKEN":"${secret.PROBE}"}}')
        cli("mcp", "add", "p", "remote", json.dumps({"url": "https://example.invalid/mcp",
            "headers": {"Authorization": "Bearer ${secret.PROBE}"}}))
        cli("profile", "put", "p", "dev", json.dumps({"model": "fixture-model", "env": {"STAGE": "dev"},
            "instructions": ["inputs/rules.md"]}))
        cli("skill", "bind", "p", "dev", "release")
        cli("mcp", "bind", "p", "dev", "fixture")
        cli("mcp", "bind", "p", "dev", "remote")
        cli("profile", "use", "p", "dev")
        assert cli("project","status","p")["active_profile"] == "dev"
        assert cli("context","p")["runtime"]["profile"] == "dev"
        cli("profile","put","p","coding", '{"provider":"codebuddy","reasoning":"max"}')
        cli("profile","use","p","coding")
        assert cli("profile","inspect","p")["agent"]["effort"] == "max"
        assert cli("project","status","p")["profile_agent"] == "codebuddy"
        cli("profile","use","p","dev")
        cli("skill", "remove", "p", "release", fail=True)
        check_env_editor(cli)
        for agent in NATIVE:
            cli("project", "agent", "p", agent)
            invoke(cli, agent, "fixture-pin-one")
        assert cli("file", "get", "p", "AGENTS.md")["content"] == original
        cli("env", "set", "p", "MISSING_TOKEN", "${secret.NEED}")
        preflight = cli("profile", "inspect", "p")
        assert not preflight["ready"] and preflight["missing"] == ["secret.NEED"]
        ev = cli("event", "send", "p", '{"type":"user.message","source":"test","source_event_id":"missing","thread_id":"dev","payload":{}}')
        cli("event", "wait", "p", ev["event_id"], "--timeout", "10", fail=True)
        r = cli("run", "list", "p")[0]
        assert "secret.NEED" in r["error"] and not r.get("external")
        cli("script", "put", "p", "judge", "--file", "-", data=b'set -eu\ntest -z "${PROBE_TOKEN-}${BATON_SECRET_PROBE-}${STAGE-}${BATON_PROFILE-}"\ntest ! -d .agents\necho isolated\n')
        assert cli("script", "run", "p", "judge", "--stdout", raw=True).strip() == b"isolated"
        cli("env", "unset", "p", "MISSING_TOKEN")
        cli("project", "pause", "p")
        archive = cli("project", "export", "p", raw=True)
        with zipfile.ZipFile(io.BytesIO(archive)) as z:
            assert b"${secret.PROBE}" in z.read(".baton/runtime.json")
            assert all(b"fixture-pin-one" not in z.read(path) for path in z.namelist())
    with serve(root / "second", "fixture-pin-two") as cli:
        assert cli("project", "import", "-", data=archive)["status"] == "frozen"
        cli("profile", "clear", "p", fail=True)
        cli("project", "activate", "p", "--source-stopped")
        invoke(cli, "agy", "fixture-pin-two")
        cli("profile", "clear", "p")
        cli("skill", "unbind", "p", "dev", "release")
        cli("skill", "remove", "p", "release")
        assert set(cli("skill", "list", "p")["items"]) == {"baton"}
    print("PASS: 5 native session fixtures, runtime profiles, secret rotation, ZIP migration, Bash isolation")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as folder:
        verify(Path(folder))
