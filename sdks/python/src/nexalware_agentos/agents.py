"""Agents: a model that calls your Python functions as tools until it can answer."""

from __future__ import annotations

import asyncio
import dataclasses
import enum
import inspect
import json
import queue
import re
import sys
import threading
import warnings
from collections.abc import AsyncIterator, Awaitable, Callable, Iterator, Sequence
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from types import TracebackType
from typing import Any, Generic, Literal, TypeVar, get_type_hints, overload

from nexalware_agentos._engine import Engine, StreamCall, default_engine, events
from nexalware_agentos._proto import engine_pb2 as pb
from nexalware_agentos._schema import ToolDefinitionError, convert, describe, parameters
from nexalware_agentos.models import ImageInput, Labels, Message, Usage, _labels, _message, _usage

__all__ = [
    "Agent",
    "AgentAdvice",
    "AgentEvent",
    "AgentReply",
    "AgentRun",
    "AsyncAgentRun",
    "Tool",
    "ToolContext",
    "ToolDefinitionError",
    "tool",
]

T = TypeVar("T")
_MAX_HELPERS = 16
_NAME = re.compile(r"^[A-Za-z0-9_-]{1,64}$")
_TOOL_WORKERS = 8
_MAX_ERROR = 2000
_PROGRESS = {
    pb.PROGRESS_KIND_TOOL_STARTED: "tool_started",
    pb.PROGRESS_KIND_TOOL_FINISHED: "tool_finished",
    pb.PROGRESS_KIND_HELPER_STARTED: "helper_started",
    pb.PROGRESS_KIND_HELPER_FINISHED: "helper_finished",
    pb.PROGRESS_KIND_HELPER_FAILED: "helper_failed",
    pb.PROGRESS_KIND_HELPER_CANCELLED: "helper_cancelled",
    pb.PROGRESS_KIND_MESSAGE_RECEIVED: "message_received",
    pb.PROGRESS_KIND_MESSAGE_REFUSED: "message_refused",
}


class AgentAdvice(UserWarning):
    """Advice for the developer about an agent, e.g. that its model cannot lead helpers.

    It is shown once per agent and never reaches the people using your app. Hide it with
    ``warnings.filterwarnings("ignore", category=AgentAdvice)``, or follow the advice.
    """


@dataclass(frozen=True, slots=True)
class ToolContext:
    """What a tool may want to know about the call; add a parameter of this type to receive it.

    Attributes:
        run_id: The agent run that asked.
        call_id: This call.
        idempotency_key: The same if this call is ever repeated, so a tool can skip work it did.
        user: The end user from the run's labels.
        thread: The conversation from the run's labels.
    """

    run_id: str
    call_id: str
    idempotency_key: str
    user: str = ""
    thread: str = ""


@dataclass(frozen=True, slots=True)
class Tool:
    """A function the agent may call, with its description and argument schema.

    Attributes:
        name: The name the model sees.
        description: What it does, for the model.
        parameters: JSON Schema of its arguments.
        parallel: False if it must not run twice at the same time.
    """

    name: str
    description: str
    parameters: dict[str, Any]
    function: Callable[..., Any]
    context_parameter: str | None = None
    parallel: bool = True
    lock: threading.Lock = dataclasses.field(default_factory=threading.Lock, repr=False)


def tool(
    function: Callable[..., Any],
    *,
    name: str | None = None,
    description: str | None = None,
    parallel: bool = True,
) -> Tool:
    """Make a tool from a function; its type hints and docstring describe it to the model.

    Plain functions in ``Agent(tools=[...])`` become tools automatically; use this to rename one,
    describe it differently, or stop it running twice at the same time.

    Args:
        function: A function or ``async`` function. Its docstring's first paragraph is the
            description and its ``Args:`` section describes each argument.
        name: The name the model sees; the function's name by default.
        description: Replaces the docstring's description.
        parallel: False if calls must wait for each other.

    Raises:
        ToolDefinitionError: The function cannot be a tool, with what to change.
    """
    tool_name: str = name or str(getattr(function, "__name__", ""))
    if not _NAME.match(tool_name):
        raise ToolDefinitionError(
            f"tool name {tool_name!r} must be 1-64 letters, digits, - or _; pass name=..."
        )
    summary, _ = describe(function)
    text = description or summary
    if not text:
        raise ToolDefinitionError(
            f"tool {tool_name!r} needs a description: add a docstring saying what it does"
        )
    schema, context = parameters(function, ToolContext)
    return Tool(tool_name, text, schema, function, context, parallel)


@dataclass(frozen=True, slots=True)
class AgentReply:
    """A finished agent run.

    Attributes:
        text: The final answer; it stands on its own.
        updates: What the agent said along the way, e.g. "Let me check.".
        steps: Model calls the agent made.
        tool_calls: Tool calls that ran.
        usage: Tokens used by the whole run.
        cost_usd: The run's cost in USD; None when a model used has no price.
        incomplete: A limit was reached; the text says what is missing.
        run_id: The engine's id for this run, as written in its logs.
        model: The model that started the run.
    """

    text: str
    updates: tuple[str, ...]
    steps: int
    tool_calls: int
    usage: Usage
    cost_usd: float | None
    incomplete: bool
    run_id: str
    model: str


@dataclass(frozen=True, slots=True)
class AgentEvent:
    """One event of a run, from ``stream(..., events=True)``.

    Attributes:
        kind: ``started``, ``text``, ``progress``, ``tool_call`` or ``done``.
        text: The agent's words, for ``text``.
        progress: What happened, for ``progress``: ``tool_started``, ``tool_finished``,
            ``message_received``, ``message_refused`` or a ``helper_...`` kind.
        message: Plain words fit for the end user, for ``progress``.
        tool: The tool's name, for ``tool_call`` and tool progress.
        arguments: The tool's arguments, for ``tool_call``.
        reply: The finished run, for ``done``.
    """

    kind: Literal["started", "text", "progress", "tool_call", "done"]
    text: str = ""
    progress: str = ""
    message: str = ""
    tool: str = ""
    arguments: dict[str, Any] | None = None
    reply: AgentReply | None = None


class Agent:
    """An agent: a model that calls your tools in a loop until it can answer.

    Args:
        model: A model or tier; by default ``nexalware/agent``, models that are good at
            using tools and splitting big tasks among helpers.
        instructions: How the agent should behave, e.g. its role and tone.
        tools: Functions it may call; plain functions or :func:`tool`.
        name: Names the agent in logs and usage records.
        helpers: How many helpers the agent may run at once for big tasks, at most 16;
            0 turns them off and hides the advice about models that cannot lead them.
        max_steps: Model calls per message; the engine's default is 8.
        timeout: Seconds for the whole run; the engine's default is 120.
        max_cost_usd: Stop the run before it costs more; models without a price are skipped.
        memory: Remember each conversation: the engine keeps its messages, by ``thread``, in
            the store its owner chose. Runs then need a thread.
        stream: Show the answer live in the terminal during ``run()``; off by default.
        engine: A specific engine; the local one by default.

    Raises:
        ToolDefinitionError: A tool cannot be used, with what to change.
    """

    def __init__(
        self,
        model: str | None = None,
        *,
        instructions: str = "",
        tools: Sequence[Callable[..., Any] | Tool] = (),
        name: str = "agent",
        helpers: int = 4,
        max_steps: int | None = None,
        timeout: float | None = None,
        max_cost_usd: float | None = None,
        memory: bool = False,
        stream: bool = False,
        engine: Engine | None = None,
    ) -> None:
        if not _NAME.match(name):
            raise ValueError("name must be 1-64 letters, digits, - or _")
        if not 0 <= helpers <= _MAX_HELPERS:
            raise ValueError(f"helpers must be between 0 and {_MAX_HELPERS}")
        self.name = name
        self.helpers = helpers
        self.memory = memory
        self._advised = False
        self.model = model
        self.instructions = instructions
        self.max_steps = max_steps
        self.timeout = timeout
        self.max_cost_usd = max_cost_usd
        self.stream_to_terminal = stream
        self._engine = engine
        self.tools: dict[str, Tool] = {}
        for t in tools:
            made = t if isinstance(t, Tool) else tool(t)
            if made.name in self.tools:
                raise ToolDefinitionError(
                    f"two tools are named {made.name!r}; pass name=... to one"
                )
            self.tools[made.name] = made

    def run(
        self,
        message: str | Message,
        *,
        images: Sequence[ImageInput] = (),
        labels: Labels | None = None,
        thread: str | None = None,
        on_text: Callable[[str], object] | None = None,
    ) -> AgentReply:
        """Run the agent on one message and wait for its answer.

        Args:
            message: What the user asked.
            images: Images sent with the message.
            labels: Who and what the run is for, e.g. ``Labels(user=..., thread=...)``.
            thread: The conversation's id, short for ``labels=Labels(thread=...)``; with
                ``memory=True`` the agent remembers what was said in it.
            on_text: Called with the agent's words as they are written, e.g. to send them on.

        Raises:
            NexalwareError: The run failed; ``code`` says why, e.g. ``limit_exceeded``.
        """
        with self.stream(message, images=images, labels=labels, thread=thread) as run:
            for text in run:
                if on_text is not None:
                    on_text(text)
                if self.stream_to_terminal:
                    sys.stdout.write(text)
                    sys.stdout.flush()
            if self.stream_to_terminal:
                sys.stdout.write("\n")
            return run.result()

    @overload
    def stream(
        self,
        message: str | Message,
        *,
        images: Sequence[ImageInput] = (),
        labels: Labels | None = None,
        thread: str | None = None,
        events: Literal[False] = False,
    ) -> AgentRun[str]: ...

    @overload
    def stream(
        self,
        message: str | Message,
        *,
        images: Sequence[ImageInput] = (),
        labels: Labels | None = None,
        thread: str | None = None,
        events: Literal[True],
    ) -> AgentRun[AgentEvent]: ...

    def stream(
        self,
        message: str | Message,
        *,
        images: Sequence[ImageInput] = (),
        labels: Labels | None = None,
        thread: str | None = None,
        events: bool = False,
    ) -> AgentRun[str] | AgentRun[AgentEvent]:
        """Start the agent and return the run: iterate it for the agent's words as they come.

        While it runs, ``run.send(...)`` adds another message from the user.

        Args:
            message: What the user asked.
            images: Images sent with the message.
            labels: Who and what the run is for.
            thread: The conversation's id; see :meth:`run`.
            events: Yield :class:`AgentEvent` objects (progress, tool calls) instead of text.
        """
        return self._start(message, images, _with_thread(labels, thread), events, None)

    async def arun(
        self,
        message: str | Message,
        *,
        images: Sequence[ImageInput] = (),
        labels: Labels | None = None,
        thread: str | None = None,
        on_text: Callable[[str], object] | None = None,
    ) -> AgentReply:
        """Like :meth:`run`, for ``async`` programs; ``async`` tools run on the caller's loop."""
        run = self.astream(message, images=images, labels=labels, thread=thread)
        async for text in run:
            if on_text is not None:
                outcome = on_text(text)
                if inspect.isawaitable(outcome):
                    await outcome
        return run.result()

    def astream(
        self,
        message: str | Message,
        *,
        images: Sequence[ImageInput] = (),
        labels: Labels | None = None,
        thread: str | None = None,
    ) -> AsyncAgentRun:
        """Like :meth:`stream`, for ``async`` programs: ``async for text in agent.astream(...)``."""
        loop = asyncio.get_running_loop()
        return AsyncAgentRun(
            self._start(message, images, _with_thread(labels, thread), False, loop), loop
        )

    def _start(
        self,
        message: str | Message,
        images: Sequence[ImageInput],
        labels: Labels | None,
        want_events: bool,
        loop: asyncio.AbstractEventLoop | None,
    ) -> AgentRun[Any]:
        """Open the run's stream and send its start."""
        user = message if isinstance(message, Message) else Message("user", message, images)
        if user.role != "user":
            raise ValueError("the message must come from the user")
        start = pb.StartRun(agent=self._spec(), input=_message(user))
        if labels is not None:
            start.labels.CopyFrom(_labels(labels))
        outbox: queue.Queue[pb.AgentClientMessage | None] = queue.Queue()
        outbox.put(pb.AgentClientMessage(start=start))
        engine = self._engine or default_engine()
        timeout = None if self.timeout is None else self.timeout + 60
        call = engine.bidi("RunAgent", _outgoing(outbox), pb.AgentEvent, timeout)
        return AgentRun(self, call, outbox, want_events, labels or Labels(), loop)

    def forget(self, thread: str) -> int:
        """Delete everything this agent remembers of a conversation, e.g. when a user asks.

        Args:
            thread: The conversation's id.

        Returns:
            How many stored messages were deleted.

        Raises:
            NexalwareError: Memory is off on the engine (``memory_off``) or its store cannot be
                reached (``memory_unavailable``).
        """
        request = pb.ForgetThreadRequest(agent=self.name, thread=thread)
        engine = self._engine or default_engine()
        return engine.call("ForgetThread", request, pb.ForgetThreadResponse, 30).messages_deleted

    def _advise(self, advice: str) -> None:
        """Show the engine's advice to the developer once per agent."""
        if advice and not self._advised:
            self._advised = True
            warnings.warn(advice, AgentAdvice, stacklevel=2)

    def _spec(self) -> pb.AgentSpec:
        """Describe the agent for the engine."""
        spec = pb.AgentSpec(
            name=self.name,
            model=self.model or "",
            instructions=self.instructions,
            helpers=self.helpers,
            memory=self.memory,
        )
        limits = pb.AgentLimits()
        if self.max_steps is not None:
            limits.max_steps = self.max_steps
        if self.timeout is not None:
            limits.timeout_seconds = self.timeout
        if self.max_cost_usd is not None:
            limits.max_cost_usd = self.max_cost_usd
        spec.limits.CopyFrom(limits)
        for t in self.tools.values():
            spec.tools.append(
                pb.ToolSpec(
                    name=t.name,
                    description=t.description,
                    parameters_json=json.dumps(t.parameters),
                    function=pb.FunctionTool(),
                )
            )
        return spec


class AgentRun(Generic[T]):
    """A running agent: iterate it for its words (or events), send it more messages, or cancel it.

    Use it in a ``with`` block, or call :meth:`cancel`, to stop a run you no longer need.
    """

    def __init__(
        self,
        agent: Agent,
        call: StreamCall[pb.AgentEvent],
        outbox: queue.Queue[pb.AgentClientMessage | None],
        want_events: bool,
        labels: Labels,
        loop: asyncio.AbstractEventLoop | None,
    ) -> None:
        self._agent = agent
        self._call = call
        self._outbox = outbox
        self._events = events(call)
        self._want_events = want_events
        self._labels = labels
        self._loop = loop
        self._pool = ThreadPoolExecutor(max_workers=_TOOL_WORKERS, thread_name_prefix="agent-tool")
        self._reply: AgentReply | None = None
        self._finished = threading.Event()
        self.run_id = ""
        self.model = ""
        self.text = ""

    def __iter__(self) -> Iterator[T]:
        """Yield the agent's words, or events with ``events=True``, until the run ends."""
        try:
            for event in self._events:
                item = self._handle(event)
                if item is not None:
                    yield item
        finally:
            self._finish()

    def send(
        self, message: str, *, images: Sequence[ImageInput] = (), interrupt: bool = False
    ) -> None:
        """Add another message from the user while the agent works; safe from any thread.

        The agent reads it before its next step; tools already running finish first.

        Args:
            message: What the user said.
            images: Images sent with it.
            interrupt: Stop the agent's current reply and read this at once.
        """
        if self._finished.is_set():
            raise RuntimeError("the run has finished; start a new one with agent.run(...)")
        add = pb.AddMessage(message=_message(Message("user", message, images)), interrupt=interrupt)
        self._outbox.put(pb.AgentClientMessage(add_message=add))

    def cancel(self) -> None:
        """Stop the run and every tool call the engine is waiting for."""
        if not self._finished.is_set():
            self._outbox.put(pb.AgentClientMessage(cancel=pb.CancelRun()))
        self._call.cancel()
        self._finish()

    def result(self) -> AgentReply:
        """Wait for the run to finish and return the answer.

        Raises:
            NexalwareError: The run failed; ``code`` says why.
        """
        if self._reply is None:
            for _ in self:
                pass
        if self._reply is None:
            raise RuntimeError("the run ended without an answer; it was cancelled")
        return self._reply

    def __enter__(self) -> AgentRun[T]:
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> None:
        if self._reply is None:
            self.cancel()
        self._finish()

    def _handle(self, event: pb.AgentEvent) -> Any:
        """React to one engine event and return what the caller should see, if anything."""
        kind = event.WhichOneof("event")
        if kind == "started":
            self.run_id, self.model = event.started.run_id, event.started.model
            self._agent._advise(event.started.advice)
            return AgentEvent("started") if self._want_events else None
        if kind == "text":
            self.text += event.text.text
            if self._want_events:
                return AgentEvent("text", text=event.text.text)
            return event.text.text
        if kind == "progress":
            p = event.progress
            if not self._want_events:
                return None
            return AgentEvent(
                "progress", progress=_PROGRESS.get(p.kind, "other"), message=p.message, tool=p.tool
            )
        if kind == "tool_call":
            call = event.tool_call
            self._pool.submit(self._run_tool, call)
            if not self._want_events:
                return None
            arguments = json.loads(call.arguments_json or "{}")
            return AgentEvent("tool_call", tool=call.tool, arguments=arguments)
        if kind == "completed":
            self._reply = _reply(event.completed, self.model)
            self._finish()
            return AgentEvent("done", reply=self._reply) if self._want_events else None
        return None

    def _run_tool(self, call: pb.ToolCallRequested) -> None:
        """Run one tool call and send its result; an exception becomes an error result."""
        result = pb.ToolResult(call_id=call.call_id)
        try:
            output = self._call_function(call)
            result.output_json = json.dumps(output, default=_jsonable, ensure_ascii=False)
        except Exception as error:
            text = f"{type(error).__name__}: {error}"
            result.error = text[:_MAX_ERROR]
        if not self._finished.is_set():
            self._outbox.put(pb.AgentClientMessage(tool_result=result))

    def _call_function(self, call: pb.ToolCallRequested) -> Any:
        """Call the tool's function with converted arguments, on the caller's loop if async."""
        t = self._agent.tools.get(call.tool)
        if t is None:
            raise LookupError(f"this program has no tool named {call.tool!r}")
        arguments = json.loads(call.arguments_json or "{}")
        hints = get_type_hints(t.function)
        kwargs = {key: convert(value, hints.get(key, Any)) for key, value in arguments.items()}
        if t.context_parameter is not None:
            kwargs[t.context_parameter] = ToolContext(
                run_id=call.run_id,
                call_id=call.call_id,
                idempotency_key=call.idempotency_key,
                user=self._labels.user,
                thread=self._labels.thread,
            )
        if t.parallel:
            return self._invoke(t.function, kwargs)
        with t.lock:
            return self._invoke(t.function, kwargs)

    def _invoke(self, function: Callable[..., Any], kwargs: dict[str, Any]) -> Any:
        """Call a function; a coroutine result is awaited on the caller's loop, or a new one."""
        output = function(**kwargs)
        if not inspect.isawaitable(output):
            return output
        if self._loop is not None and self._loop.is_running():
            return asyncio.run_coroutine_threadsafe(_awaited(output), self._loop).result()
        return asyncio.run(_awaited(output))

    def _finish(self) -> None:
        """Stop sending and release the tool threads once."""
        if self._finished.is_set():
            return
        self._finished.set()
        self._outbox.put(None)
        self._pool.shutdown(wait=False, cancel_futures=True)


class AsyncAgentRun:
    """A running agent for ``async`` programs: ``async for text in run``."""

    def __init__(self, run: AgentRun[str], loop: asyncio.AbstractEventLoop) -> None:
        self._run = run
        self._loop = loop
        self._queue: asyncio.Queue[tuple[str, object]] = asyncio.Queue()
        self._thread: threading.Thread | None = None

    def __aiter__(self) -> AsyncIterator[str]:
        """Yield the agent's words as they are written."""
        return self._texts()

    async def _texts(self) -> AsyncIterator[str]:
        """Read the run in a thread and hand its words to the loop."""
        if self._thread is None:
            self._thread = threading.Thread(target=self._pump, daemon=True, name="agent-run")
            self._thread.start()
        while True:
            kind, value = await self._queue.get()
            if kind == "text":
                yield str(value)
            elif kind == "error":
                raise value if isinstance(value, BaseException) else RuntimeError(str(value))
            else:
                return

    def _pump(self) -> None:
        """Pass each piece of text, then the end or the error, to the loop."""
        try:
            for text in self._run:
                self._loop.call_soon_threadsafe(self._queue.put_nowait, ("text", text))
        except BaseException as error:
            self._loop.call_soon_threadsafe(self._queue.put_nowait, ("error", error))
            return
        self._loop.call_soon_threadsafe(self._queue.put_nowait, ("end", None))

    def send(
        self, message: str, *, images: Sequence[ImageInput] = (), interrupt: bool = False
    ) -> None:
        """Add another message from the user while the agent works; see :meth:`AgentRun.send`."""
        self._run.send(message, images=images, interrupt=interrupt)

    def cancel(self) -> None:
        """Stop the run."""
        self._run.cancel()

    def result(self) -> AgentReply:
        """Return the answer once the run has been read to the end."""
        return self._run.result()

    @property
    def text(self) -> str:
        """Everything the agent has written so far."""
        return self._run.text


def _with_thread(labels: Labels | None, thread: str | None) -> Labels | None:
    """Put the thread into the labels; a different thread in both is a mistake."""
    if thread is None:
        return labels
    if labels is not None and labels.thread and labels.thread != thread:
        raise ValueError("thread and labels.thread differ; pass only one")
    return dataclasses.replace(labels or Labels(), thread=thread)


def _outgoing(outbox: queue.Queue[pb.AgentClientMessage | None]) -> Iterator[pb.AgentClientMessage]:
    """Yield the messages to send until the run ends."""
    while True:
        item = outbox.get()
        if item is None:
            return
        yield item


def _reply(done: pb.RunCompleted, model: str) -> AgentReply:
    """Convert the engine's result."""
    return AgentReply(
        text=done.text,
        updates=tuple(done.updates),
        steps=done.steps,
        tool_calls=done.tool_calls,
        usage=_usage(done.usage),
        cost_usd=done.cost_usd if done.cost_known else None,
        incomplete=done.incomplete,
        run_id=done.run_id,
        model=model,
    )


def _jsonable(value: Any) -> Any:
    """Turn common Python values into JSON: dataclasses, enums, sets and the rest as text."""
    if dataclasses.is_dataclass(value) and not isinstance(value, type):
        return dataclasses.asdict(value)
    if isinstance(value, enum.Enum):
        return value.value
    if isinstance(value, (set, frozenset, tuple)):
        return list(value)
    return str(value)


async def _awaited(value: Awaitable[Any]) -> Any:
    """Await any awaitable, so it can be run as a coroutine."""
    return await value
