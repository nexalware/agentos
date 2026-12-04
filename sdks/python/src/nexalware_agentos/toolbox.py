"""The toolbox: the engine's built-in tools, added to an agent with one line.

They run inside the engine, the same from every SDK, with their safety checks built in. An agent
starts in the folder your program runs in: it may change files there without asking, and asks the
person first before deleting anything, changing files in another folder, using the internet from a
command, or installing software. It can only use the home folder and the folder your program runs
in, unless you name other folders with ``can_only_use``.

Example:
    >>> from nexalware_agentos import Agent, ask_in_terminal, toolbox
    >>> agent = Agent(tools=[toolbox.computer], approver=ask_in_terminal)
    >>> agent.run("Cut the first 30 seconds of every video in ~/Videos/trip")
"""

from __future__ import annotations

import os
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from types import MappingProxyType
from typing import Any, Literal

__all__ = [
    "AskingTool",
    "BuiltinTool",
    "clipboard",
    "clock",
    "computer",
    "files",
    "notify",
    "open",
    "screenshot",
    "terminal",
    "web_fetch",
]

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
    """A built-in that can be told how often to ask and which folders it can use.

    Used as it is, it asks before deleting, installing, using the internet from a command, and
    changing files outside the folder the program runs in; and it can only use the home folder
    and the folder the program runs in.

    Example:
        >>> toolbox.computer(can_only_use=["~/projects"], ask="everything")
    """

    def __call__(
        self,
        *,
        ask: Ask | None = None,
        can_only_use: str | os.PathLike[str] | Sequence[str | os.PathLike[str]] | None = None,
    ) -> AskingTool:
        """Return the same tool, asking more or less often, or kept to some folders.

        Args:
            ask: ``"everything"`` asks before every action. ``"nothing"`` asks only before opening
                files that hold keys or changing system folders; use it only on a computer you
                can throw away.
            can_only_use: The only folders the agent may read or change, e.g. ``["~/projects"]``;
                one folder or a list. The folder the program runs in must be inside one of them.
                When the computer's owner also set ``agents_can_only_use`` in nexalware.toml,
                the agent may only use folders both allow.

        Returns:
            A copy with these settings, keeping any set before.

        Raises:
            ValueError: When ask is neither "everything" nor "nothing", or can_only_use is empty.
        """
        settings = dict(self.settings)
        if ask is not None:
            if ask not in ("everything", "nothing"):
                raise ValueError('ask must be "everything" or "nothing"')
            settings["ask"] = ask
        if can_only_use is not None:
            if isinstance(can_only_use, (str, os.PathLike)):
                can_only_use = [can_only_use]
            folders = [os.fspath(f) for f in can_only_use]
            if not folders or any(not f.strip() for f in folders):
                raise ValueError('can_only_use needs at least one folder, e.g. ["~/projects"]')
            settings["can_only_use"] = folders
        return AskingTool(self.name, MappingProxyType(settings), self.approval)


computer = AskingTool("computer")
"""Everything an agent needs to use this computer: the terminal, files, the screen, clipboard,
apps and notifications, web pages and the clock.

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

screenshot = BuiltinTool("screenshot")
"""A picture of the main screen, shown to the model; the person is asked first, every time.

The agent's model must be able to see pictures; if it cannot, the agent is told so instead.
"""

clipboard = BuiltinTool("clipboard")
"""Read the clipboard's text, or put text on it for the person to paste; both ask first."""

open = BuiltinTool("open")
"""Open a file in its usual app, a web link in the browser, or (on macOS) an app by name.

The person is asked first. Programs and scripts are never opened this way.
"""

notify = BuiltinTool("notify")
"""A notification on this computer's screen, e.g. to say a long task is done; at most 20 a task."""

clock = BuiltinTool("clock")
"""The current date, time, weekday and time zone, here or in a time zone the model names."""
