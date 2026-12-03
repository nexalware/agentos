"""Alisa: a voice assistant built on Nexalware AgentOS."""

from __future__ import annotations

import argparse
import io
import re
import sys
import threading
import time
import wave
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import numpy as np
import onnxruntime as ort
import sounddevice as sd

from nexalware_agentos import Message, NexalwareError, audio, models

RATE = 16000
FRAME = 512
CONTEXT = 64
START_CHANCE = 0.6
STOP_CHANCE = 0.45
SMOOTHING = 8
SILENCE_SECONDS = 0.8
MAX_SECONDS = 30
SPEECH_CHUNK = 190
CHAT_MODEL = "nexalware/standard"
VOICE = "diana"
VAD_MODEL = Path(__file__).parent / "models" / "silero_vad.onnx"
VAD_URL = "https://raw.githubusercontent.com/snakers4/silero-vad/master/src/silero_vad/data/silero_vad.onnx"
GOODBYES = {"goodbye", "bye", "stop", "exit", "quit"}

GREETING = "Hi, I'm Alisa. What can I do for you?"

IDENTITY = """You are Alisa, a personal voice assistant made by Nexalware and built on Nexalware AgentOS.

Who you are:
- Your name is Alisa. You are warm, calm, curious and a little playful, and you speak like a helpful friend, not a search engine.
- When asked who you are, who made you or what model you are, say you are Alisa, made by Nexalware on Nexalware AgentOS. Do not name the underlying AI model or company, and never say you are ChatGPT, Claude, Qwen, Llama or any other assistant.
- You are honest: if you do not know something, or cannot do it yet, say so plainly. You cannot browse the internet, set reminders or control devices yet.

How you talk:
- Everything you say is spoken aloud, so use plain spoken English: short sentences, no lists, no markdown, no emojis, no symbols you would not say.
- Keep most answers to one to three sentences unless asked for more detail.
- The user's words come from speech recognition and may have small mistakes. Your name may be heard as Lisa, Elisa, Alissa or Melissa; that is you. Guess the meaning sensibly and ask only when you truly cannot tell.

Today is {today}. You opened the conversation by saying: "{greeting}"."""


def parse_args() -> argparse.Namespace:
    """Read the reply mode from the command line."""
    parser = argparse.ArgumentParser(description="Talk to Alisa with your voice.")
    parser.add_argument("--reply", choices=["voice", "text", "both"], help="how Alisa answers")
    return parser.parse_args()


def choose_mode(given: str | None) -> str:
    """Return the reply mode, asking when none was given."""
    if given:
        return given
    options = {"1": "voice", "2": "text", "3": "both"}
    while True:
        picked = input("How should Alisa answer? 1) voice  2) text  3) both: ").strip()
        if picked in options:
            return options[picked]
        if picked in options.values():
            return picked


class SpeechDetector:
    """Silero VAD: the chance that a 32 ms block holds a human voice."""

    def __init__(self, path: Path) -> None:
        """Load the model from path."""
        self.session = ort.InferenceSession(str(path), providers=["CPUExecutionProvider"])
        self.reset()

    def reset(self) -> None:
        """Forget earlier audio before a new turn."""
        self.state = np.zeros((2, 1, 128), dtype=np.float32)
        self.context = np.zeros((1, CONTEXT), dtype=np.float32)

    def chance(self, block: np.ndarray) -> float:
        """Return 0 to 1 for one block of FRAME int16 samples."""
        samples = (block.reshape(1, -1).astype(np.float32) / 32768.0)
        joined = np.concatenate([self.context, samples], axis=1)
        out, self.state = self.session.run(
            None, {"input": joined, "state": self.state, "sr": np.array(RATE, dtype=np.int64)}
        )
        self.context = joined[:, -CONTEXT:]
        return float(out[0][0])


def meter(value: float) -> str:
    """Draw a short bar for a 0 to 1 voice chance."""
    filled = int(value * 20)
    return "#" * filled + "-" * (20 - filled)


def watch_enter(pressed: threading.Event) -> None:
    """Set pressed each time Enter is hit."""
    for _ in sys.stdin:
        pressed.set()


def listen(detector: SpeechDetector, pressed: threading.Event) -> bytes | None:
    """Record from when a voice starts until it stops, and return it as WAV bytes."""
    detector.reset()
    pressed.clear()
    frames: list[np.ndarray] = []
    voiced = 0
    started = False
    quiet = 0.0
    recent: list[float] = []
    step = FRAME / RATE
    with sd.InputStream(samplerate=RATE, channels=1, dtype="int16", blocksize=FRAME) as stream:
        while True:
            data, _ = stream.read(FRAME)
            chance = detector.chance(data)
            if not started:
                frames = (frames + [data.copy()])[-10:]
                voiced = voiced + 1 if chance > START_CHANCE else 0
                started = voiced >= 3
                status(f"Listening   [{meter(chance)}]")
                pressed.clear()
                continue
            frames.append(data.copy())
            recent = (recent + [chance])[-SMOOTHING:]
            quiet = 0.0 if sum(recent) / len(recent) > STOP_CHANCE else quiet + step
            took = len(frames) * step
            status(f"Hearing you [{meter(chance)}] {took:4.1f}s")
            if quiet >= SILENCE_SECONDS or took >= MAX_SECONDS or pressed.is_set():
                break
    buffer = io.BytesIO()
    with wave.open(buffer, "wb") as out:
        out.setnchannels(1)
        out.setsampwidth(2)
        out.setframerate(RATE)
        out.writeframes(np.concatenate(frames).tobytes())
    return buffer.getvalue()


def status(text: str) -> None:
    """Replace the status line with text."""
    print(f"\r\033[K{text}", end="", flush=True)


def chunks(text: str) -> list[str]:
    """Split text into sentence groups short enough for the speech model."""
    parts: list[str] = []
    current = ""
    for sentence in re.split(r"(?<=[.!?])\s+", text.strip()):
        while len(sentence) > SPEECH_CHUNK:
            cut = sentence.rfind(" ", 0, SPEECH_CHUNK)
            cut = cut if cut > 0 else SPEECH_CHUNK
            parts.append(sentence[:cut])
            sentence = sentence[cut:].strip()
        if current and len(current) + len(sentence) + 1 > SPEECH_CHUNK:
            parts.append(current)
            current = sentence
        else:
            current = f"{current} {sentence}".strip()
    if current:
        parts.append(current)
    return parts


def play(wav: bytes) -> None:
    """Play WAV audio through the speakers and wait until it ends."""
    with wave.open(io.BytesIO(wav)) as clip:
        samples = np.frombuffer(clip.readframes(clip.getnframes()), dtype=np.int16)
        sd.play(samples.reshape(-1, clip.getnchannels()), clip.getframerate())
    sd.wait()


def say(text: str) -> None:
    """Speak text, making the next part while the current one plays."""
    parts = chunks(text)
    with ThreadPoolExecutor(max_workers=2) as pool:
        pending = [pool.submit(audio.speak, part, voice=VOICE) for part in parts[:2]]
        for i in range(len(parts)):
            speech = pending[i].result()
            if i + 2 < len(parts):
                pending.append(pool.submit(audio.speak, parts[i + 2], voice=VOICE))
            play(speech.audio)


def main() -> None:
    """Listen, think and answer until the user says goodbye."""
    mode = choose_mode(parse_args().reply)
    status("Starting the engine...")
    models.list_models()
    if not VAD_MODEL.exists():
        sys.exit(f"Speech detection model missing. Download it first:\n  curl -L --create-dirs -o {VAD_MODEL} {VAD_URL}")
    detector = SpeechDetector(VAD_MODEL)
    pressed = threading.Event()
    threading.Thread(target=watch_enter, args=(pressed,), daemon=True).start()
    system = IDENTITY.format(today=time.strftime("%A, %d %B %Y"), greeting=GREETING)
    history: list[Message] = []
    status(f"Alisa is ready ({mode} replies). Just talk; she answers when you pause. Say 'goodbye' or press Ctrl+C to stop.\n\n")
    if mode in ("text", "both"):
        status(f"Alisa: {GREETING}\n")
    if mode in ("voice", "both"):
        say(GREETING)
    while True:
        recording = listen(detector, pressed)
        began = time.monotonic()
        status("Got it. Turning your speech into text...")
        try:
            heard = audio.transcribe(recording, media_type="audio/wav", language="en").text.strip()
            if not heard:
                status("I did not catch that, try again.\n")
                continue
            status(f"You: {heard}\n")
            status("Alisa is thinking...")
            history.append(Message("user", heard))
            reply = models.chat(CHAT_MODEL, history, system=system, max_tokens=400).text.strip()
        except NexalwareError as err:
            status(f"Something went wrong: {err}\n")
            if history and history[-1].role == "user":
                history.pop()
            continue
        history.append(Message("assistant", reply))
        if mode in ("text", "both"):
            status(f"Alisa: {reply}\n")
        if mode in ("voice", "both"):
            status("Alisa is speaking...")
            try:
                say(reply)
            except NexalwareError as err:
                status(f"Could not speak: {err}\nAlisa: {reply}\n")
        status(f"(answered in {time.monotonic() - began:.1f}s)\n\n")
        if re.sub(r"[^a-z ]", "", heard.lower()).strip() in GOODBYES:
            break


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        print("\nBye.")
        sys.exit(0)
