"""Lays out an approval question so a person can read it at a terminal."""

from __future__ import annotations

import json
import os
import pydoc
import shutil
import sys
import unicodedata
from collections.abc import Callable, Sequence
from dataclasses import dataclass, field
from typing import Any, Literal, TextIO

PREVIEW_LINES = 40
BLOCK_LINES = 12
LEAST_LINES = 3
_HIDDEN = {"​", "‌", "‍", "⁠", "﻿"}
_COMMANDS = {"run_command", "start_command"}
_RISKY = {
    "delete": "Deletes files",
    "install_program": "Installs a program",
    "move": "Moves files",
}
_KINDS = {
    "write_file": "Changes files",
    "edit_file": "Changes files",
    "edit_files": "Changes files",
    "make_folder": "Changes files",
    "copy": "Changes files",
    "run_command": "Runs a command",
    "start_command": "Runs a command",
    "write_clipboard": "Uses your clipboard",
    "read_clipboard": "Uses your clipboard",
}

Kind = Literal["plain", "add", "remove", "command"]


def safe_text(text: str) -> str:
    r"""Make text from the agent harmless to print.

    Control characters, including the escape that starts terminal colour and cursor codes,
    and characters that reverse or hide text are shown as visible codes such as ``\x1b``,
    so a call's arguments cannot rewrite or hide part of the question. New lines and tabs stay.

    Args:
        text: Text that came from the model or a web page.

    Returns:
        The same text with every risky character made visible.
    """
    out = []
    for char in text:
        if char in "\n\t":
            out.append(char)
        elif char in _HIDDEN or unicodedata.category(char) in ("Cc", "Cf", "Zl", "Zp"):
            code = ord(char)
            out.append(f"\\x{code:02x}" if code < 0x100 else f"\\u{code:04x}")
        else:
            out.append(char)
    return "".join(out)


class Style:
    """Bold, dim and colour codes, empty when the terminal should not get them.

    Fields:
        on: Whether codes are written at all.
    """

    def __init__(self, stream: TextIO | None = None) -> None:
        """Decide whether to use colour for a stream.

        Colour is used only on a real terminal, never when NO_COLOR is set or TERM is
        ``dumb``, and on Windows only in terminals known to understand the codes.

        Args:
            stream: Where the question is printed; None turns colour off.
        """
        tty = stream is not None and hasattr(stream, "isatty") and stream.isatty()
        windows_ok = sys.platform != "win32" or bool(
            os.environ.get("WT_SESSION") or os.environ.get("TERM_PROGRAM")
        )
        self.on = (
            tty and windows_ok and "NO_COLOR" not in os.environ and os.environ.get("TERM") != "dumb"
        )

    def paint(self, code: str, text: str) -> str:
        """Wrap text in one colour code when codes are on.

        Args:
            code: The code's number list, e.g. ``1;31`` for bold red.
            text: The text to colour.
        """
        return f"\033[{code}m{text}\033[0m" if self.on else text

    def bold(self, text: str) -> str:
        """Return text in bold."""
        return self.paint("1", text)

    def dim(self, text: str) -> str:
        """Return text dimmed."""
        return self.paint("2", text)


_MARKS: dict[Kind, tuple[str, str]] = {
    "plain": ("│ ", "2"),
    "add": ("+ ", "32"),
    "remove": ("- ", "31"),
    "command": ("$ ", "1"),
}


@dataclass
class Part:
    """One labelled piece of a call: a short value on the label's line, or a block of lines.

    Fields:
        label: The argument's name, or a heading such as ``change 2``.
        lines: The value's lines, already made safe.
        kind: How block lines are marked: ``plain``, ``add`` (green +), ``remove`` (red -) or
            ``command`` (bold $).
        block: Show the lines under the label even when there is only one.
    """

    label: str
    lines: list[str] = field(default_factory=list)
    kind: Kind = "plain"
    block: bool = False


def _lines(value: Any) -> list[str]:
    """Turn one argument into its lines, exactly and in full."""
    if isinstance(value, str):
        text = safe_text(value)
    elif isinstance(value, (dict, list)):
        text = safe_text(json.dumps(value, indent=2, ensure_ascii=False))
    else:
        text = safe_text(json.dumps(value, ensure_ascii=False))
    lines = text.split("\n")
    if len(lines) > 1 and lines[-1] == "":
        lines.pop()
    return lines


def _part(name: str, value: Any, kind: Kind = "plain") -> Part:
    """Make the part for one argument; many-line and marked values become blocks."""
    lines = _lines(value)
    return Part(safe_text(name), lines, kind, block=kind != "plain" or len(lines) > 1)


def _file_change(change: dict[str, Any], label: str) -> list[Part]:
    """Show one file change: the path, then new content, or old text and its replacement."""
    parts = [Part(label, _lines(change.get("path", "")))]
    if "content" in change:
        parts.append(_part("content", change["content"], "add"))
    if "old_text" in change:
        parts.append(_part("old text", change["old_text"], "remove"))
    if "new_text" in change:
        parts.append(_part("new text", change["new_text"], "add"))
    parts += [
        _part(k, v)
        for k, v in change.items()
        if k not in ("path", "content", "old_text", "new_text")
    ]
    return parts


def parts_of(tool: str, arguments: dict[str, Any]) -> list[Part]:
    """Lay out a call's arguments in the way that suits its tool.

    File changes show added text in green and removed text in red; commands show the command
    line on its own after a ``$``; any other tool shows each argument as it is.

    Args:
        tool: The tool to be called.
        arguments: The exact arguments that will run if approved.

    Returns:
        The parts to print, in order.
    """
    if tool in ("write_file", "edit_file") and isinstance(arguments.get("path"), str):
        return _file_change(arguments, "path")
    changes = arguments.get("changes")
    if (
        tool == "edit_files"
        and isinstance(changes, list)
        and all(isinstance(c, dict) for c in changes)
    ):
        parts: list[Part] = []
        for number, change in enumerate(changes, 1):
            parts += _file_change(change, f"file {number}")
        return parts
    if tool in _COMMANDS and isinstance(arguments.get("command"), str):
        rest = [_part(k, v) for k, v in arguments.items() if k != "command"]
        return [_part("command", arguments["command"], "command"), *rest]
    return [_part(k, v) for k, v in arguments.items()]


def _render(parts: list[Part], style: Style, full: bool) -> tuple[list[str], bool]:
    """Print parts: each block up to ``BLOCK_LINES``, all up to ``PREVIEW_LINES``, unless full."""
    if not parts:
        return [f"  {style.dim('(no arguments)')}"], False
    width = max(len(p.label) for p in parts)
    budget = PREVIEW_LINES
    out: list[str] = []
    cut = False
    for part in parts:
        label = style.bold(part.label.ljust(width))
        if not part.block:
            out.append(f"  {label}  {part.lines[0] if part.lines else ''}")
            continue
        count = len(part.lines)
        out.append(f"  {label}  {style.dim(f'({count:,} line' + ('s)' if count != 1 else ')'))}")
        shown = part.lines if full else part.lines[: max(min(budget, BLOCK_LINES), LEAST_LINES)]
        budget -= len(shown)
        mark, code = _MARKS[part.kind]
        out += [f"    {style.paint(code, mark + line)}" for line in shown]
        if len(shown) < count:
            cut = True
            out.append(f"    {style.dim(f'… {count - len(shown):,} more lines')}")
    return out, cut


def heading(tool: str, effects: Sequence[str]) -> tuple[str, bool]:
    """Say in two or three words what kind of action this is, and whether it needs extra care.

    Args:
        tool: The tool to be called.
        effects: What the call can touch, e.g. ``("money",)``.

    Returns:
        The words, and True for actions that are hard to undo: spending money, deleting,
        moving or installing.
    """
    if "money" in effects:
        return "Spends money", True
    if tool in _RISKY:
        return _RISKY[tool], True
    return _KINDS.get(tool, "Approval needed"), False


def question(
    *,
    tool: str,
    wants: str,
    arguments: dict[str, Any],
    effects: Sequence[str],
    repeat: bool,
    amount: float | None,
    choices: Sequence[tuple[str, str]],
    style: Style,
    full: bool = False,
) -> tuple[str, bool]:
    """Build the whole approval question.

    Args:
        tool: The tool to be called.
        wants: What the agent asks to do, in plain words.
        arguments: The exact arguments that will run if approved.
        effects: What the call can touch.
        repeat: The same call already ran in this run.
        amount: The call's amount, when it has one.
        choices: Answer keys and what each means.
        style: Colour codes to use.
        full: Show every line instead of the first ``PREVIEW_LINES``.

    Returns:
        The text to print, and whether some lines were left out.
    """
    width = min(shutil.get_terminal_size((80, 24)).columns, 80)
    title, risky = heading(tool, effects)
    colour = "1;31" if risky else "1;33"
    rule = style.paint(colour, "─" * width)
    title = style.paint(colour, ("CAREFUL: " if risky else "") + title)
    body, cut = _render(parts_of(tool, arguments), style, full)
    lines = [
        "",
        rule,
        f"{title}  {style.dim('·')}  {safe_text(tool)}",
        rule,
        f"The agent wants to {style.bold(safe_text(wants))}.",
        "",
        *body,
    ]
    if amount is not None:
        lines += ["", f"  {style.bold('Amount')}  {amount:g}"]
    if repeat:
        lines += [
            "",
            style.paint("1;33", "  It already did exactly this in this run; yes does it again."),
        ]
    if cut:
        choices = [*choices, ("v", "see every line first (q closes the viewer)")]
    key_width = max(len(key) for key, _ in choices)
    lines += ["", "Your choices:"]
    lines += [f"  {style.paint('1;36', key.ljust(key_width))}  {words}" for key, words in choices]
    lines.append(rule)
    return "\n".join(lines), cut


def show_in_full(text: str, interactive: bool, page: Callable[[str], None] = pydoc.pager) -> None:
    """Show a long question in a scrolling viewer at a terminal, or print it otherwise.

    Args:
        text: The question with every line, without colour codes.
        interactive: Whether a person is at a terminal.
        page: The viewer; ``pydoc.pager`` uses ``less`` or ``more``.
    """
    if interactive:
        page(text)
    else:
        print(text, flush=True)
