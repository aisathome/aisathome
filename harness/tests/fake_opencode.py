# SPDX-License-Identifier: Apache-2.0
"""A stand-in for `opencode run --format json` in tests: it plays a scripted session and writes the
events opencode writes (one JSON object per line on stdout), so the session loop can be tested without
a container, a model or a network.

    python3 fake_opencode.py SCENARIO STATE [--cwd DIR] [--session ID] MESSAGE

SCENARIO is a JSON file {"invocations": [{"actions": [...], "exit": 0}, ...]}. Each run of this script
plays the next invocation (the count is kept in the directory STATE), appends what it was given to
STATE/calls.jsonl and keeps its process id in STATE/pid (a test's stand-in for stopping the container
kills that process). Actions:

    {"step": {"tools": [{"tool": "bash", "command": "...", "output": "...", "exit": 0}],
              "text": "...", "edit": {"path": "A.lean", "text": "..."}, "ms": 1000,
              "tokens": {"input": 100, "output": 10}}}
        one model step: step_start, its tool calls (an `edit` is written to the working directory,
        or to --cwd, first), its text, step_finish. `ms` is the step's length in event time.
    {"error": {...}, "after_ms": 0}    an error event with this payload; the event clock then moves on
    {"start": {}}          a step_start with no step_finish (opencode exits inside that step)
    {"wait": 30}           sleep (a test stops the process here)

opencode 2.4's shapes (checked against 2.4.2's `run --format json`, 2026-11-28):

    {"step": {..., "retry": [{"error": {...}, "ms": 30000}]}}
        a step whose attempt fails and is retried within it: after its step_start, one `retry` event per
        entry (the event clock moves on by `ms`, the wait until the next attempt), then the step as above;
        its text part carries `time` as 2.4's does
    {"retry": {"error": {...}, "ms": 0}}   a `retry` event for the open step (after {"start": {}})
    {"background_wait": [{"id": "sh_1", "kind": "shell", "title": "..."}]}
        after the turn, `run` waits for these background jobs

Event times start at the real clock and advance by each step's `ms`, so the time between a step's
start and finish is exact while the clock-based caps still see a recent step.
"""
from __future__ import annotations

import json
import os
import sys
import time
from pathlib import Path


def main(argv: list[str]) -> int:
    scenario, state = Path(argv[0]), Path(argv[1])
    rest = argv[2:]
    session, cwd = None, Path.cwd()
    if rest[:1] == ["--cwd"]:
        cwd, rest = Path(rest[1]), rest[2:]
    if rest[:1] == ["--session"]:
        session, rest = rest[1], rest[2:]
    message = rest[0] if rest else ""
    state.mkdir(parents=True, exist_ok=True)
    count_file = state / "count"
    n = int(count_file.read_text()) if count_file.exists() else 0
    count_file.write_text(str(n + 1))
    (state / "pid").write_text(str(os.getpid()))
    with open(state / "calls.jsonl", "a") as fh:
        fh.write(json.dumps({"n": n, "session": session, "message": message}) + "\n")
    invocations = json.loads(scenario.read_text())["invocations"]
    inv = invocations[n] if n < len(invocations) else {"actions": [], "exit": 0}
    sid = session or "ses_fake" + str(n)
    clock = [int(time.time() * 1000)]
    msg_no = [0]
    attempt = [1]

    def retry(mid: str, r: dict):
        attempt[0] += 1
        emit("retry", messageID=mid, attempt=attempt[0], nextRetryAt=clock[0] + int(r.get("ms", 0)),
             error=r.get("error") or {"type": "provider.internal", "message": "server busy", "status": 503})
        clock[0] += int(r.get("ms", 0))

    def emit(kind: str, part: dict | None = None, **extra):
        ev = {"type": kind, "timestamp": clock[0], "sessionID": sid, **extra}
        if part is not None:
            ev["part"] = part
        sys.stdout.write(json.dumps(ev, separators=(",", ":")) + "\n")
        sys.stdout.flush()

    for act in inv.get("actions", []):
        if "wait" in act:
            time.sleep(act["wait"])
        elif "error" in act:
            emit("error", error=act["error"])
            clock[0] += int(act.get("after_ms", 0))
        elif "start" in act:                   # a step that starts and never finishes (opencode exits in it)
            msg_no[0] += 1
            emit("step_start", {"type": "step-start", "messageID": f"msg_{n}_{msg_no[0]}"})
        elif "retry" in act:
            retry(f"msg_{n}_{msg_no[0]}", act["retry"])
        elif "background_wait" in act:
            emit("background_wait", jobs=act["background_wait"])
        elif "step" in act:
            st = act["step"]
            msg_no[0] += 1
            mid = f"msg_{n}_{msg_no[0]}"
            emit("step_start", {"type": "step-start", "messageID": mid})
            for r in st.get("retry", []):
                retry(mid, r)
            if st.get("edit"):
                p = cwd / st["edit"]["path"]
                p.parent.mkdir(parents=True, exist_ok=True)
                p.write_text(st["edit"]["text"])
            for i, tc in enumerate(st.get("tools", [])):
                t0 = clock[0]
                emit("tool_use", {"type": "tool", "tool": tc.get("tool", "bash"), "callID": f"call_{n}_{msg_no[0]}_{i}",
                                  "messageID": mid,
                                  "state": {"status": "completed", "input": {"command": tc.get("command", "")},
                                            "output": tc.get("output", ""), "metadata": {"exit": tc.get("exit", 0)},
                                            "time": {"start": t0, "end": t0 + 100}}})
            if st.get("text"):
                emit("text", {"type": "text", "text": st["text"], "messageID": mid,
                              **({"time": {"start": clock[0], "end": clock[0] + 100}} if "retry" in st else {})})
            clock[0] += int(st.get("ms", 1000))
            tk = {"input": 100, "output": 10, "reasoning": 0, "cache": {"read": 0, "write": 0}}
            tk.update(st.get("tokens") or {})
            emit("step_finish", {"type": "step-finish", "messageID": mid,
                                 "reason": "tool-calls" if st.get("tools") else "stop", "tokens": tk})
    return int(inv.get("exit", 0))


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
