# Nexalware AgentOS

**Build AI agents that run on your own machines, with your own keys.**

[![PyPI](https://img.shields.io/pypi/v/nexalware-agentos?label=pypi)](https://pypi.org/project/nexalware-agentos/)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue)](LICENSE)

AgentOS is an open-source engine for AI applications. Install it with `pip`, and your code gets one simple API for every major AI model, with voice included. If a model fails, another one answers. It runs on a laptop, a server or a Raspberry Pi, and your keys, prompts and data stay with you. Nothing is sent to Nexalware.

<!-- demo video goes here -->

*Alisa, a voice assistant built with AgentOS in about 250 lines of Python. [See the code.](examples/alisa)*

> **Early preview (0.1).** Models, voice and drivers work today. Agents, tools, memory and workflows are next. Expect changes before 1.0.

## What you get

- **Every model, one API.** OpenAI, Anthropic, Groq, Ollama and any OpenAI-compatible server. Switch models by changing one string.
- **Answers that keep coming.** Ask for a quality level (`nexalware/frontier`, `standard` or `small`). If a provider is down or rate-limited, another model of the same level answers, and the conversation carries on.
- **Voice built in.** Speech to text and text to speech through the same API, with the same fallback.
- **Add any model with a driver.** A driver is a small program, in any language, that plugs a new model into the engine. The engine runs it in a clean environment with only the secrets it needs, and restarts it if it crashes. `nexalware agentos driver new` creates one and `driver test` checks it.
- **Embed it in Go.** Run the whole engine inside your own Go program, with no separate process.
- **Runs anywhere.** One small binary with no other dependencies: macOS, Linux, Windows and boards like the Raspberry Pi.
- **Your data stays yours.** Keys are read only from your own environment, and nothing is downloaded unless you ask.

## Quick start (Python)

```bash
pip install nexalware-agentos
nexalware agentos init        # creates .env, protects it in .gitignore, starts the engine
```

Add at least one provider key to `.env`, then:

```python
from nexalware_agentos import models

reply = models.chat("nexalware/standard", "Explain MQTT in one sentence.")
print(reply.text)

with models.stream("nexalware/standard", "Write a haiku about sensors.") as stream:
    for text in stream:
        print(text, end="", flush=True)
```

TypeScript and Go SDKs are on the way.

## Examples

| Example | What it shows |
|---|---|
| [Alisa](examples/alisa) | A voice assistant you talk to out loud: speech to text, chat with fallback, text to speech |
| [Embedded engine](engine/examples/embedded) | Running the engine inside a Go program |

## How it works

```
your code ──► SDK ──► AgentOS engine ──► OpenAI · Anthropic · Groq · Ollama · …
                         │
                         ├─ quality levels, fallback, circuit breakers, voice
                         └─ drivers ──► your own models, in any language
```

Your code imports a small SDK. The SDK talks to the engine, which runs in the background on the same machine and does the real work: choosing a model, retrying, falling back and keeping track of usage. Settings live in `.env` and `nexalware.toml`, and changes apply without a restart.

Every SDK talks to the engine over the same [AgentOS protocol](proto), so it behaves the same in every language. A shared [conformance suite](engine/conformance) proves it, and anyone writing a new SDK can run it too. Drivers use their own [driver protocol](proto/nexalware/agentos/driver/v1/driver.proto); see the [engine README](engine#drivers) to write one.

## Repository layout

| Path | What it is |
|---|---|
| [`engine/`](engine) | The Go engine and the `nexalware` command-line tool |
| [`proto/`](proto) | The AgentOS protocol |
| [`sdks/python/`](sdks/python) | The Python SDK |
| [`engine/conformance/`](engine/conformance) | The SDK conformance suite |
| [`examples/`](examples) | Example applications |
| [`docs/adr/`](docs/adr) | Architecture decisions |

## Contributing

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) to set up the engine and the SDK, and follow the [Code of Conduct](CODE_OF_CONDUCT.md). Report security issues privately as described in [SECURITY.md](SECURITY.md).

## License

Licensed under the [Apache License 2.0](LICENSE).
