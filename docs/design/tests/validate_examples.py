"""Validate the static design fixtures, without making model or network calls."""
import csv
import hashlib
import json
import re
from pathlib import Path

from jsonschema import Draft7Validator, FormatChecker

BASE = Path(__file__).resolve().parents[1]
PROJECT = BASE / "example-project"
TESTS = BASE / "tests"


def read(path):
    return json.loads(path.read_text(encoding="utf-8"))


def sample(name):
    return read(TESTS / (name + ".json"))


def validate():
    if not __debug__:
        raise RuntimeError("Run without Python optimization so checks are active.")
    checks = {}
    for schema_path in sorted((BASE / "contracts").glob("*.schema.json")):
        schema = read(schema_path)
        Draft7Validator.check_schema(schema)
        checks[schema["title"]] = Draft7Validator(schema, format_checker=FormatChecker())

    project = read(PROJECT / "project.json")
    checks["project"].validate(project)
    for loc in project["read_order"]:
        assert (PROJECT / loc).is_file()
    manifest = read(PROJECT / "manifest.json")
    state = read(PROJECT / "state/snapshot.json")
    assert state["revision"] == project["revision"] == manifest["revision"]
    assert state["project_id"] == project["project_id"] == manifest["project_id"]
    assert {p.relative_to(PROJECT).as_posix() for p in PROJECT.rglob("*") if p.is_file()} == {
        f["path"] for f in manifest["files"]
    } | {"manifest.json"}
    for row in manifest["files"]:
        data = (PROJECT / row["path"]).read_bytes()
        assert len(data) == row["bytes"]
        assert hashlib.sha256(data).hexdigest() == row["sha256"]

    for name in ("initial-event", "mail-event", "stale-event", "answer-event"):
        evt = sample(name)
        checks["event"].validate(evt)
        assert evt["project_id"] == project["project_id"]
        assert evt["thread_id"] == state["threads"][0]["thread_id"]
    assert {r["event_id"] for r in state["receipts"]} == {
        sample("initial-event")["event_id"], sample("mail-event")["event_id"]
    }
    details = read(PROJECT / state["threads"][0]["work_ref"])
    card = state["questions"][0]
    question, answer = sample("ask-user"), sample("answer")
    checks["ask-user"].validate(question)
    checks["answer"].validate(answer)
    checks["run-proposal"].validate(sample("silent-example"))
    checks["run-proposal"].validate(dict(outcome="ask", request=question["input"], changes=[], timers=[]))
    checks["run-proposal"].validate(dict(outcome="send", message="已更新对照表", changes=[], timers=[]))
    assert not checks["run-proposal"].is_valid(dict(outcome="silent", message="x", changes=[], timers=[]))
    assert not checks["answer"].is_valid(dict(answer, question_rev=0))
    assert not checks["ask-user"].is_valid(dict(question, input=dict(question["input"], questions=[])))

    assert card["request"] == question["input"]
    assert details["state"] == "waiting_human" and card["state"] == "open"
    assert details["open_question"] == card["question_id"] == answer["question_id"]
    assert card["question_rev"] == answer["question_rev"]
    assert details["work_rev"] == card["work_rev"]
    assert details["resume_step"] == card["request"]["resume"]["step"]
    assert details == read(PROJECT / card["request"]["resume"]["work_ref"])
    assert len(state["outbox"]) == 1 and state["outbox"][0]["ref"] == card["question_id"]
    assert state["outbox"][0]["status"] == "delivered"
    expired = sample("stale-event")["payload"]
    assert state["timers"][0]["timer_id"] == expired["timer_id"]
    assert state["timers"][0]["version"] > expired["version"]
    assert state["timers"][0]["state"] == "cancelled"
    resumed = sample("answer-event")["payload"]
    assert all(resumed[k] == v for k, v in answer.items())
    item, reply = question["input"]["questions"][0], answer["answers"][0]
    assert reply["id"] == item["id"] and len(reply["selected"]) == 1
    basis = reply["selected"][0]
    assert basis in {opt["id"] for opt in item["options"]}
    assert basis not in {opt["id"] for opt in item["options"] if opt.get("recommended")}
    estimate = read(PROJECT / "artifacts/calculation.json")
    assert estimate["document_id"] == details["input_rev"] == card["input_rev"]
    assert estimate["goods"] == estimate["price_per_unit"] * estimate["quantity"]
    assert estimate["landed"] == estimate["goods"] + estimate["shipping"]
    expected = sample("expected")
    assert basis == expected["basis"] and expected["amount"] == estimate[basis]
    with (TESTS / expected["expected"]).open(encoding="utf-8", newline="") as stream:
        rows = list(csv.DictReader(stream))
    assert len(rows) == 1 and int(rows[0]["比较金额"]) == expected["amount"]
    assert rows[0]["答复ID"] == resumed["answer_id"]
    doc = (BASE / "DESIGN.zh-CN.md").read_text(encoding="utf-8")
    inline = [json.loads(raw) for raw in re.findall(r"```json\n(.*?)\n```", doc, re.S)]
    assert inline == [sample("mail-event"), question, sample("silent-example"), answer]
    assert [test["id"] for test in sample("cases")] == [f"A{i:02}" for i in range(1, 16)]
    print("OK: 5 schemas, sample structures, manifest, cross-references, amounts and 15 case definitions.")


if __name__ == "__main__":
    validate()
