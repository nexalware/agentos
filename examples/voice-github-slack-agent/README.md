# Voice GitHub and Slack agent: push your code and tell your community, by voice

A Siri-style agent on your computer. It sleeps until you say "agent", asks what you want, does the work with an agent, and tells you out loud what it did.

```
You:     "Agent"
Agent:   "Yes? What do you want me to do?"
You:     "Push the code to GitHub and tell the Slack community what we built."
Agent:   "Working on it."
           ● Ran git status
           ● Ran git log origin/main..HEAD --oneline
Agent:   "Before I go on, I need to use the internet from a command: git push. Say yes, no, or yes for this task."
You:     "Yes."
           ● Ran git push
Agent:   "Before I go on, I need to send a message in Slack. Say yes or no."
You:     "Yes."
Agent:   "Done. I pushed three commits to main and posted an update in announcements
          about the new commands test and voice approvals."
```

> **Needs AgentOS 0.2.0a2**, the release with MCP servers. It is not out yet; this example is written against it.

## What it shows

| AgentOS feature | Used for |
|---|---|
| `toolbox.computer` | Git, files and everything else on this computer, starting in your project folder (`start_in_folder=`) |
| `MCP(...)` with `url=` | GitHub's and Slack's own MCP servers on the internet: nothing to install |
| `run_without_asking`, `never_use_these_tools`, `use_only_these_tools` | Reading runs freely; pushing and posting ask; risky tools are never offered |
| `ask_to_sign_in=` | The first time, you sign in to GitHub and Slack in your browser with your own accounts. No tokens to copy. |
| `approver=` | Asking you out loud before any change, and listening for yes or no |
| `notifier=` | Every command and file change shown in the terminal; anything you must do is also said out loud |
| `audio.transcribe`, `audio.speak` | Understanding you, and answering in a voice |
| `memory=True` | It remembers the day's conversation, so "and post that in Slack too" works |
| `run.send(...)`, `run.cancel()` | Call it while it works to add something or say "stop" |

The wake name is heard by a small offline model ([Vosk](https://alphacephei.com/vosk/)), so nothing you say leaves your computer until you say "agent".

## The files

| File | What it does |
|---|---|
| `main.py` | Checks everything is ready, then starts |
| `assistant.py` | The loop: wait for the name, ask, work in the background, report |
| `brain.py` | The agent: its instructions and tools |
| `servers.py` | GitHub and Slack as MCP servers, and which tools run without asking |
| `ears.py` | The microphone: the wake name, recording, speech to text |
| `mouth.py` | The voice |
| `approvals.py` | Yes or no by voice |
| `sign_in.py` | Opening the GitHub or Slack sign-in page |
| `settings.py` | The name, voice, project folder and Slack channel |

## Run it

You need Python 3.10 or newer, a microphone and speakers.

**Step 1.** Install:

```bash
cd examples/voice-github-slack-agent
python -m venv venv
source venv/bin/activate            # Windows: venv\Scripts\activate
pip install -r requirements.txt
nexalware agentos init              # creates .env and starts the engine
```

**Step 2.** Download the wake-name model (about 40 MB), once:
1. Download https://alphacephei.com/vosk/models/vosk-model-small-en-us-0.15.zip
2. Unzip it into a `models` folder here, so you have `models/vosk-model-small-en-us-0.15/`

**Step 3.** Put your AI keys in `.env`:

```
GROQ_API_KEY=...          # hearing you and the voice
ANTHROPIC_API_KEY=...     # the agent's thinking (any model that passed the commands test works)
```

No GitHub or Slack keys: you sign in with your own accounts the first time they are used.

**Step 4.** Open `settings.py` and set:
- `PROJECT_FOLDER`: the project you want pushed
- `SLACK_CHANNEL`: where your community updates go
- `NAME` and `WAKE_WORDS`, if you want to wake it with another word

**Step 5.** Start it:

```bash
python main.py
```

Say "agent", wait for "Yes?", then say what you want. Say "agent" again while it works to add something or to say "stop". Say "goodbye", or press Ctrl+C, to end.

**The first time:**
- Your system asks to let your terminal use the microphone. Allow it.
- When the agent first uses GitHub or Slack, your browser opens the sign-in page. Sign in and approve; the agent carries on by itself. The engine keeps the sign-in encrypted on this computer and renews it, so you are not asked again.

## What it may do

- **Without asking:** read files, run commands that only look (like `git status`), and read GitHub and Slack.
- **Asks out loud first:** `git push` (it uses the internet), posting in Slack, deleting files, installing anything, and changes outside your project folder.
- **Never:** force-push (its instructions), and the GitHub tools in `never_use_these_tools` are not even offered to it.

Answer "yes", "no", or "yes for this task" to allow the same kind of action until the task ends. Silence or anything unclear counts as no.

To see every tool GitHub or Slack offers before choosing which run without asking:

```bash
nexalware agentos mcp tools --url https://api.githubcopilot.com/mcp/
nexalware agentos mcp tools --url https://mcp.slack.com/mcp
```

Or from Python, which also shows which tools the agent gets with the settings in `servers.py`:

```bash
python -c "import servers; [print(t.name, t.offered, t.asks_first) for t in servers.github.tools()]"
```

## When something goes wrong

You only ever hear plain words, like "Something went wrong, so I stopped." The details go to `assistant.log` in this folder. Problems found before starting (a missing model, a wrong folder, a server that cannot be reached) are printed with numbered steps.
