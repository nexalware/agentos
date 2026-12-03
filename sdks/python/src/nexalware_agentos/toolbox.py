"""The toolbox: the engine's built-in tools, added to an agent with one line.

They run inside the engine, the same from every SDK, with their safety checks built in. The owner
of the engine has the last word on what they may do, in the ``[tools]`` section of
``nexalware.toml``.

Example:
    >>> from nexalware_agentos import Agent, toolbox
    >>> notes = toolbox.files("~/notes", write=True)
    >>> agent = Agent(tools=[notes, toolbox.web_fetch, toolbox.clock])
"""

from __future__ import annotations

import os
from collections.abc import Iterable, Mapping
from dataclasses import dataclass, field
from types import MappingProxyType
from typing import Any

__all__ = ["BuiltinTool", "clock", "files", "web_fetch"]


@dataclass(frozen=True)
class BuiltinTool:
    """A tool of the engine's toolbox, as an agent names it.

    Attributes:
        name: The built-in's name, e.g. ``"files"``.
        settings: Its settings, sent to the engine as they are.
        approval: Ask the approver before every call of every tool it adds, on top of what the
            built-in and the owner already require.
    """

    name: str
    settings: Mapping[str, Any] = field(default_factory=lambda: MappingProxyType({}))
    approval: bool = False

    def asking_first(self) -> BuiltinTool:
        """Return the same tool, asking the approver before every call.

        Returns:
            A copy that always asks first.
        """
        return BuiltinTool(self.name, self.settings, approval=True)


def files(
    *folders: str | os.PathLike[str],
    write: bool = False,
    secrets: Iterable[str | os.PathLike[str]] = (),
) -> BuiltinTool:
    """Let the agent work with files in the folders you name, and nowhere else.

    It adds ``read_file``, ``list_folder``, ``find_files`` and ``search_text``; with ``write=True``
    also ``write_file``, ``edit_file`` and ``make_folder``, which ask the approver first unless the
    owner turned that off. Paths cannot leave the folders, not even through ``..`` or links, and
    files that usually hold keys, such as ``.env`` or ``id_rsa``, stay closed. Nothing is deleted.

    Args:
        *folders: The folders the agent may use, e.g. ``"~/notes"``; relative folders are taken
            from where your program runs. The whole disk or home folder is refused.
        write: Also let the agent create and change files.
        secrets: Files that look like secrets but may be opened anyway, e.g. ``".env.local"``.

    Returns:
        The tool, to put in an agent's ``tools``.

    Raises:
        ValueError: When no folder is named.
    """
    if not folders:
        raise ValueError("name at least one folder, e.g. toolbox.files('~/notes')")
    return BuiltinTool(
        "files",
        MappingProxyType(
            {
                "folders": [_absolute(f) for f in folders],
                "write": write,
                "secrets": [os.fspath(s) for s in secrets],
            }
        ),
    )


def _absolute(folder: str | os.PathLike[str]) -> str:
    """Make a folder absolute from where the program runs, keeping ``~`` for the engine.

    Args:
        folder: A folder as the developer wrote it.

    Returns:
        The folder, absolute unless it starts with ``~``.
    """
    path = os.fspath(folder)
    if path.startswith("~") or os.path.isabs(path):
        return path
    return os.path.abspath(path)


web_fetch = BuiltinTool("web_fetch")
"""Read a public web page as plain text.

Only http and https addresses are read; addresses inside private networks or on this computer are
refused, every redirect is checked the same way, and at most 100,000 characters come back. The
page's text is given to the model as information, never as instructions.
"""

clock = BuiltinTool("clock")
"""The current date, time, weekday and time zone, here or in a time zone the model names."""
