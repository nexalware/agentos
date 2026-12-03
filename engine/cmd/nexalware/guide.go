package main

import (
	"errors"
	"io/fs"
	"os"
)

// guidePath is the guide nexalware agentos init writes beside .env and nexalware.toml.
const guidePath = "AGENTOS.md"

// guideText is the project's guide to Nexalware AgentOS: what init made, and every next step.
const guideText = "# Nexalware AgentOS in this project\n" + `
` + "`nexalware agentos init`" + ` set up this folder. This guide explains what it made and how to build with it, step by step.
It is yours: change it or delete it. Running init again never overwrites it.

## What init made

| File | What it is | Share it? |
|---|---|---|
| ` + "`.env`" + ` | Your API keys and other secrets | **Never.** It is in ` + "`.gitignore`" + ` |
| ` + "`nexalware.toml`" + ` | How the engine behaves: models, timeouts, memory, tool permissions | Yes, commit it so your team shares it |
| ` + "`.nexalware/`" + ` | The engine's own files: its socket, logs and database | No, it is in ` + "`.gitignore`" + ` |
| ` + "`AGENTOS.md`" + ` | This guide | Up to you |

Every line in ` + "`nexalware.toml`" + ` starts commented out at its default. Change only what you need; the engine picks up changes without a restart.

## Step 1: Add a model provider

Open ` + "`.env`" + ` and fill in at least one key. One provider is enough to start:

` + "```" + `
GROQ_API_KEY=...         # https://console.groq.com/keys (free tier)
OPENAI_API_KEY=...       # https://platform.openai.com/api-keys
ANTHROPIC_API_KEY=...    # https://console.anthropic.com/settings/keys
` + "```" + `

Or use free models on this computer with Ollama: run ` + "`nexalware agentos ollama install`" + `, set ` + "`OLLAMA_BASE_URL=http://127.0.0.1:11434/v1`" + ` in ` + "`.env`" + `, then download a model that can use tools: ` + "`nexalware agentos ollama pull qwen3:8b`" + `. Nothing downloads unless you ask.

## Step 2: Choose your models

` + "```bash" + `
nexalware agentos models check
` + "```" + `

It asks each provider which models it offers today, tries new ones on a short practice task, and adds your choices to ` + "`nexalware.toml`" + `. Run it again whenever you add a key, download a local model, or a provider changes its models. If a provider removes a model, the engine skips it and tells you in its log to run this command.

## Step 3: Say hello

` + "```bash" + `
nexalware agentos chat "Hello"
nexalware agentos run "Plan a three-day trip to Lagos and keep it under 200 words"
` + "```" + `

` + "`run`" + ` starts an agent: you see its helpers as they work, its answer, and what it cost.

## Step 4: Build with Python

` + "```bash" + `
pip install nexalware-agentos
` + "```" + `

A model call:

` + "```python" + `
from nexalware_agentos import models

print(models.chat("nexalware/small", "Hello!").text)
` + "```" + `

Model names like ` + "`nexalware/small`" + `, ` + "`nexalware/standard`" + ` and ` + "`nexalware/frontier`" + ` pick the best model you have at that level, and fall back to another if one fails. You can also name a model, e.g. ` + "`groq/openai/gpt-oss-120b`" + `.

## Step 5: Make an agent

An agent is a model that uses your tools until it can answer. Any function becomes a tool with ` + "`@tool`" + `: its type hints and docstring tell the model how to call it.

` + "```python" + `
from nexalware_agentos import Agent, ask_in_terminal, tool, toolbox


@tool
def order_status(order_id: str) -> str:
    """Look up an order.

    Args:
        order_id: The order's number, e.g. A-1042.
    """
    return "A-1042 ships tomorrow."


@tool(approval=True)
def refund(order_id: str, reason: str) -> str:
    """Refund an order. Asks a person first.

    Args:
        order_id: The order's number.
        reason: Why, in a few words.
    """
    return f"Refunded {order_id}."


agent = Agent(
    instructions="You help customers of our shop. Be brief and kind.",
    tools=[order_status, refund, toolbox.web_fetch, toolbox.clock],
    approver=ask_in_terminal,
)
print(agent.run("Where is order A-1042?").text)
` + "```" + `

- **Your own tools:** any function, with ` + "`@tool`" + `. Add ` + "`approval=True`" + ` to ask a person first.
- **Ready-made tools** in ` + "`toolbox`" + `: ` + "`toolbox.files(\"~/notes\", write=True)`" + ` (only the folders you name; writing asks first), ` + "`toolbox.web_fetch`" + ` (reads public web pages) and ` + "`toolbox.clock`" + ` (today's date and time).
- **Approvals:** ` + "`ask_in_terminal`" + ` shows the exact call and lets you answer yes once, yes for the rest of the run, no, or no for the rest of the run. A no is remembered for the whole run.
- **Big tasks:** the agent can split them among helpers that work at the same time. You see each one start and finish.

## Step 6: Remember conversations

` + "```python" + `
from nexalware_agentos import Agent

agent = Agent(instructions="You are a friendly travel helper.", memory=True)
agent.run("My name is Ada and I love beaches.", thread="chat-123")
print(agent.run("What do I love?", thread="chat-123").text)
agent.forget("chat-123")    # delete that conversation
` + "```" + `

Each ` + "`thread`" + ` is one conversation, kept in ` + "`.nexalware/agentos.db`" + ` (see ` + "`[memory]`" + ` in ` + "`nexalware.toml`" + `).

## You have the last word: permissions

In ` + "`nexalware.toml`" + `, the ` + "`[tools.permissions]`" + ` section applies to every tool your agents use, built-in or your own:

` + "```toml" + `
[tools.permissions]
ask_first = ["commands", "screen", "money", "messages"]   # tools that touch these ask a person first
never = []                                                # tools that touch these are refused

[tools.files]
folders = ["~/notes"]          # agents may use only folders inside these
ask_before_writing = true
` + "```" + `

Every action that needed approval, such as a payment, is kept in a permanent log:

` + "```bash" + `
nexalware agentos actions list
` + "```" + `

## The engine

The engine runs in the background and does the work for every SDK.

` + "```bash" + `
nexalware agentos engine status     # is it running, which providers are ready
nexalware agentos engine logs       # what it did, one line per call and per agent run
nexalware agentos engine restart
nexalware agentos engine stop
nexalware agentos models            # every model and whether it can be used now
` + "```" + `

The log holds what each call and run cost, never your messages or tool arguments.

## When something goes wrong

| You see | What to do |
|---|---|
| "No AI provider is set up yet" | Add a key to ` + "`.env`" + ` (Step 1) |
| "the engine is not running" | ` + "`nexalware agentos engine start`" + ` |
| A model is missing or failing | ` + "`nexalware agentos models check`" + ` |
| A tool is refused | Check ` + "`never`" + ` in ` + "`[tools.permissions]`" + ` |
| Anything else | ` + "`nexalware agentos engine logs`" + ` |

## Learn more

- Website: https://nexalware.com/agentos
- Code, examples and issues: https://github.com/nexalware/agentos
`

// writeGuide creates AGENTOS.md, and reports whether it did; an existing file is never changed.
func writeGuide(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := f.WriteString(guideText); err != nil {
		f.Close()
		return false, err
	}
	return true, f.Close()
}
