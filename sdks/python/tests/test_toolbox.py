from __future__ import annotations

import json
import os
from pathlib import Path

import pytest

from nexalware_agentos import (
    Agent,
    ApprovalRequest,
    Engine,
    NexalwareError,
    ToolDefinitionError,
    toolbox,
)

MODEL = "fake/echo-2026"
pytestmark = pytest.mark.filterwarnings("ignore::nexalware_agentos.AgentAdvice")


def calls(*pairs: tuple[str, dict[str, object]]) -> str:
    """Script the fake model to ask for these tool calls."""
    return "call:" + json.dumps([list(p) for p in pairs])


def test_files_and_clock_run_in_the_engine(engine: Engine, tmp_path: Path) -> None:
    (tmp_path / "notes.md").write_text("Buy rice.")
    agent = Agent(MODEL, tools=[toolbox.files(tmp_path), toolbox.clock], engine=engine)
    reply = agent.run(calls(("read_file", {"path": "notes.md"}), ("clock", {})))
    assert "Buy rice." in reply.text
    assert "weekday" in reply.text
    assert reply.tool_calls == 2


def test_writing_asks_the_approver_first(engine: Engine, tmp_path: Path) -> None:
    asked: list[ApprovalRequest] = []

    def owner(request: ApprovalRequest) -> bool:
        asked.append(request)
        return bool(request.arguments["path"] == "yes.md")

    agent = Agent(MODEL, tools=[toolbox.files(tmp_path, write=True)], approver=owner, engine=engine)
    agent.run(calls(("write_file", {"path": "yes.md", "content": "approved"})))
    agent.run(calls(("write_file", {"path": "no.md", "content": "declined"})))
    assert [a.tool for a in asked] == ["write_file", "write_file"]
    assert asked[0].effects == ("files",)
    assert (tmp_path / "yes.md").read_text() == "approved"
    assert not (tmp_path / "no.md").exists()


def test_files_stay_inside_their_folders(engine: Engine, tmp_path: Path) -> None:
    inside = tmp_path / "inside"
    inside.mkdir()
    (tmp_path / "private.txt").write_text("not for agents")
    (inside / ".env").write_text("KEY=secret")
    agent = Agent(MODEL, tools=[toolbox.files(inside)], engine=engine)
    reply = agent.run(
        calls(("read_file", {"path": "../private.txt"}), ("read_file", {"path": ".env"}))
    )
    assert "not for agents" not in reply.text and "KEY=secret" not in reply.text
    assert "outside the allowed folders" in reply.text or "leaves the allowed folders" in reply.text
    assert "keys or passwords" in reply.text


def test_relative_folders_are_taken_from_the_program(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.chdir(tmp_path)
    made = toolbox.files("notes", "~/docs", write=True, secrets=[".env.local"])
    assert made.settings["folders"] == [os.path.join(str(tmp_path), "notes"), "~/docs"]
    assert made.settings["write"] is True and made.settings["secrets"] == [".env.local"]
    assert toolbox.web_fetch.asking_first().approval
    with pytest.raises(ValueError):
        toolbox.files()


def test_built_in_mistakes_are_clear(engine: Engine, tmp_path: Path) -> None:
    with pytest.raises(ToolDefinitionError, match="added twice"):
        Agent(MODEL, tools=[toolbox.clock, toolbox.clock], engine=engine)
    agent = Agent(MODEL, tools=[toolbox.files(tmp_path / "missing")], engine=engine)
    with pytest.raises(NexalwareError, match="does not exist"):
        agent.run("hi")
