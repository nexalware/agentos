# ADR 0009: Agents that use the computer

**Status:** Accepted; steps 1 to 4 built
**Date:** 2026-12-04
**Replaces:** phase T2 of [ADR 0008](0008-built-in-tools-and-permissions.md), and its `[tools.files]` folder list

## In plain words

An agent should be able to do real work on the computer it runs on, the way a coding assistant does: run programs, write and run scripts, change code across many files, install what it needs, edit videos and images with the computer's own programs, open apps, search the web and read documentation.

The developer writes no commands, no folder lists and no settings:

```python
agent = Agent(
    instructions="You help me with my computer.",
    tools=[toolbox.computer],
    approver=ask_in_terminal,
)
agent.run("Cut the first 30 seconds of every video in ~/Videos/trip into a new folder")
```

The person stays in control. The agent works freely in the folder the program runs in. Deleting, going to another folder, using the network from a command and installing anything ask first, with answers like *yes*, *yes for this task*, *always* or *no*.

## Context

ADR 0008 planned `run_command` as a program-and-arguments tool with folder lists in `nexalware.toml`. Talking it through showed three problems:
- Developers, especially beginners, do not know which commands to allow. Nobody sets command lists for a coding assistant either: it writes its own commands from what its model learned, and the person approves.
- `nexalware.toml` is hard to read. Permissions belong next to the tools in code, and mostly in the person's own answers.
- A program-without-shell tool is too weak: pipes, scripts and installs are what make an agent capable.

What makes a coding assistant capable is small: it is told what computer it is on, it has a shell tool and tools for files and the web, and every action passes a permission check. The model already knows the commands.

## Decision

### 1. Every agent knows its computer

At the start of every run, the engine tells the model, whatever tools the agent has:
- the operating system and version, the chip and the shell
- the time zone and today's date
- the folder the program runs in, the agent's starting folder
- the programs it found (`git`, `python3`, `node`, `go`, `ffmpeg`, `docker`…) and the installers it found (Homebrew, apt, winget, pip, npm)
- free disk space

It is part of the engine, not a tool, so it cannot be forgotten. Because it goes to the model provider, the home folder is always written as `~`, so the person's account name is never sent. The SDK sends the program's folder with each run.

### 2. The toolbox

| Tool | What it gives the agent |
|---|---|
| `toolbox.computer` | **Everything below in one line.** The usual choice: it gives the agent the computer |
| `toolbox.terminal` | The shell alone: `run_command` in the computer's real shell (zsh or bash, PowerShell on Windows), and background commands (start, read output, stop) for servers and long builds |
| `toolbox.files` | The file tools alone, for agents that should not run commands |
| `toolbox.web_search` | Free web search (section 7) |
| `toolbox.web_fetch` | Reads a page or PDF, keeping headings, code and links; long pages in parts |
| `toolbox.read_site` | Reads a documentation site from a starting page, on that site only, up to a page limit |
| `toolbox.screenshot` | A picture of the screen; always asks |
| `toolbox.clipboard` | Reads or sets the clipboard; asks |
| `toolbox.open` | Opens a file, app or link in its usual app; asks |
| `toolbox.notify` | A desktop notification |
| `toolbox.clock` | Already built |

**File tools:** read a file or some of its lines, read many files at once, list a folder as a tree, find files by pattern, search inside files, write, edit, change several files in one step (all or nothing), make a folder, move, delete. Deleted files go to a trash folder in `.nexalware/trash`, never straight away.

Mouse and keyboard control comes later, with its own design.

### 3. Where the agent may work

- **Its starting folder** (where the program runs): reading, writing and running commands need no approval.
- **Anywhere else:** the first time, the engine asks: *"The agent wants to change files in ~/Videos. Allow?"* The person tells the agent about other folders in the chat. No folder is set in code.
- **Deleting** asks, inside the starting folder too. This covers the delete tool and commands that are plainly deletes (`rm`, `rmdir`, `del`, `Remove-Item`, `git clean`, `find … -delete`). Builds and tools that tidy their own temporary files are not stopped; that is a known limit.
- **Network from a command and installing** ask (section 5).
- **Always ask:** secret files (`.env`, `~/.ssh`, keys, password stores) and system folders, even inside an approved folder.

**How it is enforced.** On macOS and Linux, each command runs inside the operating system's sandbox. The sandbox lets it change only its approved folders and gives it no network. The model can say a command needs more (another folder, the network). The engine asks the person for exactly that, and the sandbox grants only that. If a command is blocked, the model is told why and how to ask. On Windows, which has no comparable sandbox, every command asks unless the person chose *always* for it. Where no sandbox is available on Linux, it behaves like Windows.

The environment a command sees holds no keys from `.env`.

### 4. Approvals

| Answer | Covers |
|---|---|
| **yes** | This one action |
| **yes for this task** | The same kind of action, in the same place, for the rest of this run |
| **always** | The same kind of action in that folder and the folders inside it, for this agent, in future runs too |
| **no** | Declined, and remembered for the run (already built) |

- *Always* is per folder and per kind of action. A new folder asks again once. There is no "always, everywhere".
- For commands outside the sandbox (Windows), *always* covers that program, e.g. `git`, never every command.
- *Always* answers are kept in the engine's folder (see "As built (step 2)"). `nexalware agentos approvals list` shows them and `nexalware agentos approvals forget` takes one back.
- Developers can still change what asks, per tool, in plain words: `toolbox.computer(ask="everything")`, or `ask="nothing"` for throwaway machines. A beginner never needs these.

### 5. Installing what is missing

The agent sees what is missing from the computer information or from a "command not found" error. It installs it the usual way for that computer: `brew install ffmpeg`, `pip install` inside the project's environment, `npm install`, `winget install`.

- Every install asks, in plain words: *"The agent wants to install ffmpeg with Homebrew. Allow?"* On yes it installs and carries on; on no it stops and says what it could not do. Nothing downloads on its own.
- Installs that need an administrator password (`sudo apt install`) are never run by the engine. It shows the exact command for the person to run, and the agent continues when they have.

### 6. Questions from the operating system

Some actions make the operating system ask the person itself, e.g. *"Terminal wants to control Safari"*, or access to the screen, camera or contacts. The engine never answers these windows; they protect the person from programs like it.
- While the window waits, the engine tells the person: *"macOS is asking whether to let Terminal control Safari. Please answer the macOS window."* It names the app that started the engine, which is the name macOS shows.
- **Allowed:** the command finishes and the agent carries on.
- **Denied:** the engine recognises the error, stops the agent from trying again in this task, and explains how to change it later, e.g. *System Settings → Privacy & Security → Automation*, because macOS asks only once.
- Password prompts (`sudo`, Windows administrator approval) and computers with no screen are reported the same way.

### 7. Free web search

AgentOS does not pay for or require a search service:
1. **The model's own search**, when the developer's model provider offers it with the model.
2. **SearXNG on the person's computer**, free and private, installed only when they run `nexalware agentos searxng install`. It can be blocked by search engines at times, and the error says so.
3. **Anything else** a developer adds with `@tool` or a tool driver.

Web pages and search results reach the model marked as content from the web, not instructions. After a run has read the web, its next command that changes something asks, even where it would not have.

### 8. Choosing a model that can do this

- `nexalware agentos models check` adds a short commands test, so the engine knows which models use the terminal well.
- If the developer names a model that failed it for an agent with `toolbox.computer` or `toolbox.terminal`, they see one plain warning at the start, e.g. *"qwen3:8b often makes mistakes with commands. nexalware/agent is more reliable."* The run goes ahead: it is their choice.
- With a `nexalware/…` name, the engine picks the cheapest model that passed the commands test.

### 9. `nexalware.toml`

Permissions no longer need it. It keeps two optional lines for the person who runs the engine, as a last safety stop: `never = ["commands"]` and the like, and `agents_can_only_use = ["~/projects"]`, folders agents can never leave even with a yes. The generated file is shortened to the settings people actually change. `ask_first` is still read; `[tools.files]` was dropped before release.

## Phases

| Step | What |
|---|---|
| 1 | Computer information, `toolbox.computer`, `toolbox.terminal` and the file tools with move, delete, trash and multi-file changes, the folder rule and the sandbox |
| 2 | The new approval answers and saved *always* approvals (built) |
| 3 | Questions from the operating system, installs and administrator prompts (built for macOS) |
| 4 | `screenshot`, `clipboard`, `open`, `notify` (built) |
| 5 | `web_search`, the new `web_fetch`, `read_site` |
| 6 | The commands test in `models check` and the warning |

Each step is tested and committed on its own.

**As built (step 1).** `tools.Session` holds one run's starting folder, what the person allowed for the rest of the run, and its background commands; helpers and agents used as tools share it. Each built-in call reports its needs from its arguments (`change`, `delete`, `secret`, `system`, `network`, `install`, `command`); the agent loop asks only for what is missing, grants it for the run on a yes for the task, and runs the call with an approved context. Paths are judged after links are followed, and every change runs inside an `os.Root` at the folder that bounds it, so a link swapped in later cannot lead it elsewhere. Temporary folders may be changed freely; deleting asks everywhere. Secrets, system folders and installs ask every time. On macOS commands run under `sandbox-exec` with a profile written per call: writes only to the allowed folders, temporary folders and caches; never to `.nexalware`, `nexalware.toml` or `.env`; no reading of keys; no internet unless allowed. Installs run outside the sandbox once approved. Linux has no sandbox yet (bubblewrap or Landlock comes later), so there, as on Windows, every command asks. The engine's folder is protected for the whole run. `agents_can_only_use` refuses every path, command folder and `write_folders` outside the owner's folders (temporary folders excepted); on macOS the sandbox also keeps commands from reading the rest of the home folder, apart from the settings and caches programs need. Helpers share the session, so the person's answers and the sandbox cover them too, and every file change holds a per-file lock for the run, so two helpers never change one file at once; commands are not locked. A live test has an agent split three bug fixes among three helpers. Agents with these tools get 50 steps and 30 minutes unless the developer sets limits. `[tools.files]` was removed, since it was never released.

**As built (step 2).** `ApprovalRequired.can_approve_always` and `ApprovalDecision.always`. *Always* is offered only when everything asked is a change, delete, internet or command need, the tool does not ask every time, and the call is not a repeat. The answers live in `.nexalware/approvals.json` (owner-only, written atomically), keyed by the name of the program's agent, the kind and the place; the engine reads them when each task starts, so `approvals forget` holds from the next task. They are a JSON file rather than database rows so the command-line tool can list and remove them without a running engine, and so they never mix with agent data. Folder rules are checked before saved answers, so a saved answer never reaches past `can_only_use` or `agents_can_only_use`.

Two changes came with step 2. **Folders in code:** `toolbox.computer`, `terminal` and `files` take `can_only_use=[...]`; left out it is the home folder and the starting folder. The session keeps what every list of the run has in common, the owner's included, so the strictest wins, and the agent is told the result. Reading system folders stays allowed, since programs need them and they hold nothing personal. On macOS, when the result is narrower than the home folder, the sandbox keeps commands from reading the rest of it. **Commands take turns:** a run-wide lock lets one command run alone, or file changes side by side (each still holding its per-file lock), so a helper's command never overwrites a file another helper is changing. Background commands are not covered, since they would hold the lock until stopped.

**As built (step 3).** On macOS, `questions` reads a command for what may make the system ask: AppleScript or JavaScript for Automation naming an app (`automation:<app>`), keystrokes and clicks through System Events (Accessibility), and `screencapture` (Screen Recording). The app named is the one macOS asks on behalf of, read from `__CFBundleIdentifier` or `TERM_PROGRAM`. If such a command is still running after 3 seconds, a `PROGRESS_KIND_SYSTEM_ASKING` event tells the person which window to answer; tools receive a way to do this through their context (`tools.WithTell`). A refusal is recognised from the command's output (-1743, -25211, "could not create image from display"), the model gets a note saying where to change it in System Settings and not to try again, and the session refuses the same question for the rest of the task. Installs name what and with what ("install ffmpeg with Homebrew"). `sudo` was already refused with the command shown to the person. Windows administrator prompts and screenless computers are left to step 3's follow-up, since there is nothing to detect without a sandbox there yet.

**As built (step 4).** Four built-ins, each also part of `toolbox.computer`:
- `screenshot` (`Touches: screen`, asks every time) captures the main screen with the system's own program (`screencapture` on macOS, PowerShell on Windows, `grim`, `gnome-screenshot`, `spectacle`, `scrot` or `import` on Linux), shrinks it to at most 1568 pixels on its longer side as a JPEG, and shows it to the model. Tools pass pictures through their context (`tools.WithPictures`); the agent loop moves them out of the tool result, which providers accept only as text, into one user message after the results, marked as what the screen showed, not instructions. If neither the agent's model nor its fallbacks can see pictures, the result says so and the run goes on. Memory keeps only a note, never the picture. The macOS Screen Recording question is handled as in step 3.
- `read_clipboard` and `write_clipboard` (`Touches: clipboard`, a new owner category that asks first by default, since clipboards hold passwords), at most 100,000 characters.
- `open` (asks first) opens a file in its usual app, an `http`, `https` or `mailto` link, or on macOS an app by name. Programs, scripts, installers and link files are refused, so `open` can never run code; files follow the same folder and secret rules as reading.
- `notify` shows a desktop notification without asking, at most 20 per task.

**Telling the person, wherever they are.** Messages for the person, such as a macOS window waiting for their answer, are `Progress` events, so every SDK receives them. In Python, `Agent(notifier=...)` receives each as a `Notice`; the default, `tell_in_terminal`, prints it, and a developer passes their own function to reach a web page, chat app or phone, or `None` for silence.

## Not done yet

To come back to, with the user:
- **Windows administrator prompts and computers with no screen** (step 3): nothing reliable to detect until a sandbox exists on those systems.
- **A real macOS window test** (step 3): run an agent with `toolbox.computer` and ask it to "open Safari and tell me the title of the front tab"; the person should see the notice while the macOS window waits. Needs the person at the screen.
- **A live screenshot test** (step 4): it sends a picture of the person's screen to a model provider, so it runs only when the person chooses to, e.g. "take a screenshot and tell me which apps are open".
- **Linux sandbox** (bubblewrap or Landlock), so commands there stop asking every time.
- **Mouse and keyboard control**, with its own design.

## Consequences

- AgentOS agents can do real work on a computer with one line of tools, and the developer writes no commands.
- The engine now runs arbitrary commands for agents. Its safety rests on the sandbox, the approvals and the person's answers, and its tests must cover escapes from the folder, the network, secrets, deletes and denied prompts.
- The sandbox differs by operating system: macOS and Linux limit commands to approved folders; Windows asks before every command. The docs say this plainly.
- How well an agent uses the computer depends on its model. The commands test and the warning make that visible instead of surprising.
