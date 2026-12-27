#!/usr/bin/env bash
set -euo pipefail
exec python3 -I - "$@" <<'PY'
import base64
import gzip
import hashlib
import io
import json
import os
from pathlib import Path, PureWindowsPath
import re
import select
import signal
import subprocess as sp
import sys
import tempfile


def safe(root, name):
    parts = name.split("/")
    if (PureWindowsPath(name).drive or "\\" in name or
            any(part in ("", ".", "..") for part in parts)):
        raise ValueError("invalid relative path")
    for part in parts:
        root = root / part
        if root.is_symlink():
            raise ValueError("symlink in path")
    return root


def unpack(root, raw):
    files = json.loads(raw.decode("utf-8"))
    if not isinstance(files, dict) or not files:
        raise ValueError("expected a source map")
    for name, content in files.items():
        if not isinstance(content, str):
            raise ValueError("expected UTF-8 text")
        path = safe(root, name)
        path.parent.mkdir(parents=True, exist_ok=True)
        with path.open("xb") as f:
            f.write(content.encode("utf-8"))


def decoded(source):
    raw = source.read_bytes()
    if source.suffix == ".json":
        return raw
    compressed = base64.b64decode(raw.strip(), validate=True)
    limit = 32 << 20
    with gzip.GzipFile(fileobj=io.BytesIO(compressed)) as reader:
        data = reader.read(limit + 1)
    if len(data) > limit:
        raise ValueError("source map exceeds 32 MiB")
    return data


def source_map(root):
    for prefix in ("artifacts/candidate", "inputs/source"):
        choices = [safe(root, prefix + ext) for ext in (".json", ".gz.b64")]
        found = [p for p in choices if p.is_file()]
        if len(found) > 1:
            raise ValueError("ambiguous source map: " + prefix)
        if found:
            return found[0], decoded(found[0])
    raise FileNotFoundError("missing source map")


def self_test(root):
    original = b'{"src/a":"ok"}'
    source = root / "inputs/source.json"
    source.parent.mkdir()
    source.write_bytes(original)
    assert source_map(root) == (source, original)
    packed = root / "artifacts/candidate.gz.b64"
    packed.parent.mkdir()
    packed.write_bytes(base64.b64encode(gzip.compress(original, mtime=0)))
    assert source_map(root) == (packed, original)
    (root / "artifacts/candidate.json").write_bytes(original)
    try:
        source_map(root)
    except ValueError:
        pass
    else:
        raise AssertionError("ambiguous candidates accepted")
    unpack(root, b'{"src/a":"ok"}')
    assert (root / "src/a").read_bytes() == b"ok"
    (root / "link").symlink_to(root / "src")
    for name in ("/bad", "a/../bad", "link/bad", "C:/bad"):
        try:
            unpack(root, json.dumps({name: "bad"}).encode())
        except ValueError:
            continue
        raise AssertionError(name)
    print("ALWAYSON_OK")


def verify(tmp, repo):
    env = {k: os.environ[k] for k in ("PATH", "HOME", "GOPATH", "GOCACHE", "GOMODCACHE")
           if k in os.environ}
    env.update(GOENV="off", GOPROXY="off", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", TMPDIR=str(tmp))
    sp.run(["make", "server"], cwd=repo, env=env, timeout=240, check=True,
           stdout=sys.stderr)
    server, cli, skill = "batond", "baton", "baton"
    if not (repo / "bin/batond").exists():
        server, cli, skill = "alwayson", "ao", "always-on"

    # Keep the parent project, API and connector settings out of the child.
    env = {"PATH": os.environ["PATH"], "HOME": str(tmp), "TMPDIR": str(tmp)}
    proc = sp.Popen([repo / "bin" / server, "-addr", "127.0.0.1:0", "-agent", "demo",
                     "-web=", "-data", tmp / "data"], cwd=tmp, env=env,
                    stdout=sp.DEVNULL, stderr=sp.PIPE)
    try:
        if not select.select([proc.stderr], [], [], 10)[0]:
            raise TimeoutError("server startup")
        match = re.search(rb"http://127\.0\.0\.1:\d+", proc.stderr.readline())
        if not match:
            raise RuntimeError("missing loopback address")
        api = match[0].decode() + "/api"

        def run(*args):
            return sp.check_output([repo / "bin" / cli, "--api", api, *args],
                                   cwd=tmp, env=env, timeout=5)

        health = json.loads(run("health"))
        assert health["ok"] is True and health["agent"] == "demo"
        embedded = run("skill", "show").strip()
        assert embedded and embedded == (repo / "skills" / skill / "SKILL.md").read_bytes().strip()
        project = "selfhost"
        created = json.loads(run("project", "create", project, "--title", "Baton", "--goal", "Verify"))
        assert created["project_id"] == project
        title = "Baton selfhost?"
        qid = json.loads(run("question", "ask", project, "--title", title))["question_id"]
        card = json.loads(run("question", "get", project, qid))
        assert qid and card["question_id"] == qid and card["state"] == "open"
        assert card["request"]["questions"][0]["title"] == title
        return dict(ok=True, server=server, cli=cli, agent="demo", health=True, skill=skill,
                    project_id=project, question_id=qid, state=card["state"])
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=12)
        except sp.TimeoutExpired:
            proc.kill()
            proc.wait()
            raise
        proc.stderr.close()


signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
with tempfile.TemporaryDirectory(prefix="baton-selfhost-") as folder:
    tmp = Path(folder).resolve()
    if sys.argv[1:] == ["--self-test"]:
        self_test(tmp)
        sys.exit(0)
    source, raw = source_map(Path())
    repo = tmp / "repo"
    unpack(repo, raw)
    report = verify(tmp, repo)
    report.update(source=str(source), sha256=hashlib.sha256(raw).hexdigest())

result = json.dumps(report, separators=(",", ":"))
output = safe(Path(), "artifacts/selfhost.json")
output.parent.mkdir(exist_ok=True)
output.write_text(result + "\n", encoding="utf-8")
print(result)
PY
