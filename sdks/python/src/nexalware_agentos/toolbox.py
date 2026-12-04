"""The toolbox: the engine's built-in tools, added to an agent with one line.

They run inside the engine, the same from every SDK, with their safety checks built in. An agent
starts in the folder your program runs in: it may change files there without asking, and asks the
person first before deleting anything, changing files in another folder, using the internet from a
command, or installing software.

Example:
    >>> from nexalware_agentos import Agent, ask_in_terminal, toolbox
    >>> agent = Agent(tools=[toolbox.computer], approver=ask_in_terminal)
    >>> agent.run("Cut the first 30 seconds of every video in ~/Videos/trip")
"""

from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass, field
from types import MappingProxyType
from typing import Any, Literal

__all__ = ["AskingTool", "BuiltinTool", "clock", "computer", "files", "terminal", "web_fetch"]

Ask = Literal["everything", "nothing"]


@dataclass(frozen=True)
class BuiltinTool:
    """A tool of the engine's toolbox, as an agent names it.

    Attributes:
        name: The built-in's name, e.g. ``"computer"``.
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
        return type(self)(self.name, self.settings, approval=True)


@dataclass(frozen=True)
class AskingTool(BuiltinTool):
    """A built-in that can be told how often to ask, e.g. ``toolbox.computer(ask="everything")``.

    Used as it is, it asks before deleting, installing, using the internet from a command, and
    changing files outside the folder the program runs in.
    """

    def __call__(self, *, ask: Ask) -> AskingTool:
        """Return the same tool, asking the person more or less often.

        Args:
            ask: ``"everything"`` asks before every action. ``"nothing"`` asks only before opening
                files that hold keys or changing system folders; use it only on a computer you
                can throw away.

        Returns:
            A copy with that setting.

        Raises:
            ValueError: When ask is neither "everything" nor "nothing".
        """
        if ask not in ("everything", "nothing"):
            raise ValueError('ask must be "everything" or "nothing"')
        return AskingTool(self.name, MappingProxyType({"ask": ask}), self.approval)


computer = AskingTool("computer")
"""Everything an agent needs to use this computer: the terminal, files, web pages and the clock.

The agent learns which computer it is on, then works like a person at a terminal: it runs
programs, writes and runs scripts, changes code across many files, and installs what is missing.
On macOS each command runs in a sandbox that keeps it inside its folders and off the internet
until the person allows more. Deleted files go to a trash folder in ``.nexalware/trash``.
"""

terminal = AskingTool("terminal")
"""The terminal alone: ``run_command``, and ``start_command`` for servers and long builds."""

files = AskingTool("files")
"""The file tools alone, for agents that should not run commands: read, find, search, write,
edit, change many files at once, copy, move and delete."""

web_fetch = BuiltinTool("web_fetch")
"""Read a public web page as plain text.

Only http and https addresses are read; addresses inside private networks or on this computer are
refused, every redirect is checked the same way, and at most 100,000 characters come back. The
page's text is given to the model as information, never as instructions.
"""

clock = BuiltinTool("clock")
"""The current date, time, weekday and time zone, here or in a time zone the model names."""
