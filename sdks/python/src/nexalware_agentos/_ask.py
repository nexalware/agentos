"""Lays out an approval question so a person can read it at a terminal."""

from __future__ import annotations

import json
import os
import shutil
import sys
import unicodedata
from collections.abc import Sequence
from typing import Any, TextIO

PREVIEW_LINES = 20
_HIDDEN = {"​", "‌", "‍", "⁠", "﻿"}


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

    def __init__(self, stream: TextIO) -> None:
        """Decide whether to use colour for a stream.

        Colour is used only on a real terminal, never when NO_COLOR is set or TERM is
        ``dumb``, and on Windows only in terminals known to understand the codes.

        Args:
            stream: Where the question is printed.
        """
        tty = hasattr(stream, "isatty") and stream.isatty()
        windows_ok = sys.platform != "win32" or bool(
            os.environ.get("WT_SESSION") or os.environ.get("TERM_PROGRAM")
        )
        self.on = (
            tty and windows_ok and "NO_COLOR" not in os.environ and os.environ.get("TERM") != "dumb"
        )

    def _wrap(self, code: str, text: str) -> str:
        """Wrap text in one code when codes are on."""
        return f"\033[{code}m{text}\033[0m" if self.on else text

    def bold(self, text: str) -> str:
        """Return text in bold."""
        return self._wrap("1", text)

    def dim(self, text: str) -> str:
        """Return text dimmed."""
        return self._wrap("2", text)

    def warn(self, text: str) -> str:
        """Return text in bold yellow."""
        return self._wrap("1;33", text)

    def key(self, text: str) -> str:
        """Return an answer key in bold cyan."""
        return self._wrap("1;36", text)


def _value_lines(value: Any) -> list[str]:
    """Turn one argument into the lines that show it, exactly and in full."""
    if isinstance(value, str):
        text = safe_text(value)
    elif isinstance(value, (dict, list)):
        text = safe_text(json.dumps(value, indent=2, ensure_ascii=False))
    else:
        text = safe_text(json.dumps(value, ensure_ascii=False))
    lines = text.split("\n")
    if lines and lines[-1] == "" and len(lines) > 1:
        lines.pop()
    return lines or [""]


def argument_lines(arguments: dict[str, Any], style: Style, full: bool) -> tuple[list[str], bool]:
    """Lay out a call's arguments: one labelled line each, many-line values as a block.

    Args:
        arguments: The exact arguments that will run if approved.
        style: Colour codes to use.
        full: Show every line of long values instead of the first ``PREVIEW_LINES``.

    Returns:
        The lines to print, and whether some lines were left out.
    """
    if not arguments:
        return [f"  {style.dim('(no arguments)')}"], False
    width = max(len(safe_text(name)) for name in arguments)
    out: list[str] = []
    cut = False
    for name, value in arguments.items():
        label = style.bold(safe_text(name).ljust(width))
        lines = _value_lines(value)
        if len(lines) == 1:
            out.append(f"  {label}  {lines[0]}")
            continue
        shown = lines if full else lines[:PREVIEW_LINES]
        out.append(f"  {label}  {style.dim(f'({len(lines)} lines)')}")
        out += [f"    {style.dim('│')} {line}" for line in shown]
        if len(shown) < len(lines):
            cut = True
            more = f"… {len(lines) - len(shown)} more lines (type v to see all)"
            out.append(f"    {style.dim(more)}")
    return out, cut


def question(
    *,
    tool: str,
    wants: str,
    arguments: dict[str, Any],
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
        repeat: The same call already ran in this run.
        amount: The call's amount, when it has one.
        choices: Answer keys and what each means.
        style: Colour codes to use.
        full: Show long values in full.

    Returns:
        The text to print, and whether some lines were left out.
    """
    width = min(shutil.get_terminal_size((80, 24)).columns, 80)
    rule = style.dim("─" * width)
    body, cut = argument_lines(arguments, style, full)
    lines = [
        "",
        rule,
        f"{style.warn('Approval needed')}  {style.dim('·')}  {safe_text(tool)}",
        rule,
        f"The agent wants to {style.bold(safe_text(wants))}.",
        "",
        *body,
    ]
    if amount is not None:
        lines += ["", f"  {style.bold('Amount')}  {amount:g}"]
    if repeat:
        lines += ["", style.warn("  It already did exactly this in this run; yes does it again.")]
    key_width = max(len(key) for key, _ in choices)
    lines += ["", "Your choices:"]
    lines += [f"  {style.key(key.ljust(key_width))}  {words}" for key, words in choices]
    if cut:
        lines.append(f"  {style.key('v'.ljust(key_width))}  see every line before you answer")
    lines.append(rule)
    return "\n".join(lines), cut
