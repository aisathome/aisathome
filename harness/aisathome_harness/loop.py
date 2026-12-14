# SPDX-License-Identifier: Apache-2.0
"""One session of an agent: opencode in the hardened sandbox, talking to a model behind any
OpenAI-compatible endpoint, under a step cap and a cap on the model's own time.

`run_session` starts a session (or continues one: `resume` after a stop, `followup` for a review round),
runs it in segments and leaves the evidence in the task's evidence directory:

    prompt.md, followup<N>.md   what the model was told
    events.jsonl                opencode's events (`opencode run --format json`), appended per segment
    opencode.stderr.log         opencode's stderr
    run.json                    the run: caps, segments, steps, tokens, why it ended (`partial: true`
                                while it runs; a resume reads it)
    run.round<N>.json           run.json of round N, kept when round N+1 (a follow-up) starts
    steps.jsonl                 one line per model step (stepmetrics)
    model.diff                  the model's edits so far, every `checkpoint_s` and at the end (absent,
                                with `model_diff_failed` in run.json, when the final one failed)
    session.json                the session export with per-message token usage, if the project exports it

A segment is one run of opencode in its container. A segment ends when opencode exits, or when the loop
stops the container: the caps; a suspend of the machine; silence after an endpoint error; or a nudge.
The loop then decides whether the session goes on with a new message in the same session:

- After a machine stop, a suspend or an endpoint error (503, a dropped stream, a preemption that opencode
  did not retry itself), the session is resumed, at most `max_resumes` times, with `Prompts.resume`.
- The first-edit nudge: a model that has not changed its target files after `first_edit_step` steps
  is stopped between two steps and told to write a first version now (`Prompts.first_edit`). Once per
  task, first round only, unless the session's watcher fires again (`Session.first_edit_again` and
  `FirstEditWatch.again`: a project's later round-1 nudge, sent as whatever `Prompts.first_edit` then is).
- The stuck-loop nudge: the same command with the same empty or failing result `loop_guard.REPEATS`
  times since the last edit gets one message (`Prompts.loop`). Once per round.
- A follow-up round that stops on a stale step-limit notice while it still has steps gets one message
  saying so (`Prompts.step_continue`).

The time cap counts the model's own time: each step from its first streamed chunk (opencode's
step_start) to its end (step_finish), which holds the model's generation and its tool calls. The wait
before the first chunk (the endpoint's queue, the server's prefill, retries) belongs to the network, not
the model. Awake time stays bounded too: at most `awake_ceiling` times the time cap.

opencode stores its step-limit notice ("CRITICAL - MAXIMUM STEPS REACHED ... overrides ALL other
instructions") as the model's own last message, and a model can obey that stale notice in the next round,
answering with text only. So before a follow-up or resume into such a session, the notice is replaced in
opencode's session database (`clear_step_notice`) and the message starts with a note that a new step
budget begins.

opencode versions. The loop runs opencode 2.0.x and 2.4.x (checked against 2.0.28 and 2.4.2). What 2.4 changed
on this path, and how the loop takes it:

- An attempt that failed and is retried within its step is a `retry` event (`nextRetryAt`, the error), not an
  `error` event, and the retried attempt has no step_start of its own. The loop reads a `retry` as it reads an
  endpoint error (resume, stall, preemption) and counts the retried attempt's model time from its first output
  in the events (a text or tool part's start). A segment whose steps recovered exits 0 (2.0 exited 1).
- A shell command that reaches its timeout moves to the background, and `run` waits for the background jobs
  of the turn with no limit (`background_wait`), then wakes the session with their results. The loop stops
  such a segment once it has waited `Timing.background_wait_s` (`background_wait_stopped` in run.json).
- Each assistant part is its own `session_part` row: `clear_step_notice` replaces the notice there too.
- Defaults that 2.0 did not have: compaction 15% below the context (2.0: 10%), a background summary,
  automations, ~/.claude/CLAUDE.md read. `Session.config_extra` and `opencode24_config` set them; the env
  for the sandbox is `OPENCODE24_ENV`. The loop writes no 2.4 key unless the project asks.
- Compaction is silent in `run --format json` in both versions; a failed one ends the run with an error
  event (`compaction.failed`). The session export holds each compaction (`session_usage`: `compactions`).

Everything that is the project's business (the tree, the sandbox, the prompts, what to copy out of the
sandbox home at the end, extra run.json fields) comes in through `Session`. The tree and the HOME are the
model's: the host touches them only through safefs (no symlink followed) and hostgit (a git directory of
its own; checkpoints and the first-edit check compare with the base snapshot taken after prepare). Writes
to the evidence directory are atomic, and one session at a time holds it. Standard library
only; the sandbox is `sandbox.sandbox`, but any command that runs opencode and writes its events to
stdout works (the tests use a stand-in).
"""
from __future__ import annotations

import fcntl
import gzip
import json
import os
import re
import sqlite3
import subprocess
import threading
import time
import urllib.request
from contextlib import contextmanager
from dataclasses import dataclass, field
from pathlib import Path
from typing import Callable

from . import evidence, loop_guard, safefs, stepmetrics
from .hostgit import TreeGit

DEFAULT_CONTEXT = 131072     # opencode's limit.context when the endpoint does not say
CONFIG = ".config/opencode/opencode.json"     # opencode's config, relative to the sandbox HOME
LOCKWAIT = ".lockwait.log"                     # the build-slot wrapper's log, relative to the sandbox HOME
MAX_STEPS_MARK = "MAXIMUM STEPS REACHED"
STOP_SAYS_LIMIT = re.compile(r"(?i)\bmax(?:imum)?\.? steps|\bstep limit")
STEP_TS = re.compile(rb'^\{"type":"(step_start|step_finish)","timestamp":(\d+)', re.M)
STEP_ERR_TS = re.compile(rb'^\{"type":"(step_start|step_finish|error)","timestamp":(\d+)', re.M)
# the events model time and preemption waits read: steps, errors, opencode 2.4's retries, and the output lines
# whose part times show when a retried attempt produced something
TIMED = re.compile(rb'^\{"type":"(step_start|step_finish|error|retry|text|reasoning|tool_use)","timestamp":(\d+)', re.M)
OUTPUT = (b"text", b"reasoning", b"tool_use")
ERRORISH = ('"type":"error"', '"type":"retry"')      # an endpoint error: 2.0's error event, 2.4's retry
# An aisathome gateway preempts a background step for a person's request and ends its stream with this
# error; opencode retries the step, which then waits in the queue and reads its whole prompt again. Silence
# after such an error is not a hang until well past the endpoint's own limits.
PREEMPTED = stepmetrics.PREEMPTED
# Endpoint trouble (busy, a server stopped mid-request, a reset connection, a preemption) is treated as an
# interruption: the session is resumed after a backoff. opencode 2.4 reports an attempt it retries as a `retry`.
# A status code counts only as a number of its own: the event's millisecond timestamp, right after its type,
# holds 502, 503 or 504 in a few percent of events, and any error at such a time was taken for the endpoint's.
GATEWAY_ERROR = re.compile(r'"type":"(?:error|retry)".{0,400}(\b50[234]\b|busy|overloaded|provider\.transport|'
                           r'ECONNRESET|Connection lost|socket connection was closed|without finish_reason)')
NET_RE = re.compile(r"\b(curl|wget|git\s+(clone|fetch|pull|ls-remote|remote)|pip\s+install|"
                    r"lake\s+(update|exe\s+cache)|gh\s|nc\s|ssh\s|https?://)")


@dataclass
class Timing:
    poll_s: float = 15               # run_segment's check interval
    first_edit_poll_s: float = 2     # the interval once a nudge is near: the gap between steps can be seconds
    checkpoint_s: float = 120        # run.json and model.diff while the session runs
    suspend_jump_s: float = 60       # the wall clock advancing this much more than the monotonic clock = suspend
    max_resumes: int = 3
    awake_ceiling: int = 3           # awake time is capped at this many times the time cap
    stall_after_error_s: float = 180
    stall_after_preempt_s: float = 720
    # opencode 2.4 writes no event while a retried attempt streams (its text and tool events come when a part ends),
    # so after a `retry` a long generation is silence too: the stall limit then is this, from when it is sent again
    stall_after_retry_s: float = 1800
    first_edit_grace: int = 2        # steps to wait for a stop between steps, then stop in the middle of one
    loop_grace: int = 2
    gateway_backoff_s: float = 120   # times the resume count, before resuming after an endpoint error
    wake_wait_s: float = 30          # before resuming after a suspend: the network comes back
    # A preemption is a pause, not a failure (off when 0): a segment that opencode ended inside a step the
    # endpoint preempted (PREEMPTED; ended_in_preempted_step) is resumed after `preempt_backoff_s`, doubling
    # up to `preempt_backoff_max_s`, without counting against `max_resumes`, until the round has waited
    # `preempt_wait_cap_s` in all (preempt_waited: the gaps after preemptions inside segments, and these
    # backoffs, as each segment records them, so a resume after a stop goes on counting); a segment still
    # waiting when the cap is spent is stopped. Then the session ends with `preempt_wait_exhausted` in
    # run.json, and the round engine gives the task back (rounds.Rounds.pause) instead of checking it; the
    # resume after that starts a fresh wait. The waits are part of awake time (the monotonic clock: a suspend
    # is in neither) and do not count against the awake ceiling, neither in run_session nor in run_segment's
    # live timer (the model's own time never counted them).
    preempt_wait_cap_s: float = 0
    preempt_backoff_s: float = 15
    preempt_backoff_max_s: float = 60
    # opencode 2.4: after the turn, `run` waits for the turn's background jobs (a shell command moved to the
    # background at its timeout) with no limit, and wakes the session with their results. A segment that has
    # waited this long since its last `background_wait` event, with no step started since, is stopped and the
    # session ends (`background_wait_stopped`). 0: at the first check after the event, as 2.0's run ended
    # with the turn (its shell tool killed the command at the timeout instead). opencode 2.0 has no such event.
    background_wait_s: float = 0


@dataclass
class Prompts:
    """The loop's own messages to the model. `resume` must contain `machine_stop`: after an endpoint
    error the loop says `gateway_error` instead."""
    resume: str = ("You were interrupted by a machine stop. Check `git status` and `git diff` for what you "
                   "already changed, then continue the task from where you left off and finish it.")
    first_edit: str = ("Write a first version of the target now, even if it doesn't compile, and let the "
                       "compiler guide you. No probe files.")
    loop: str = ("You have run `{signature}` {count} times with the same empty or failing result, and running "
                 "it again will not change that. Stop repeating it: look for something else, or go on without it.")
    step_continue: str = ("You stopped, but no limit stopped you: {left} of your steps are left and your tools "
                          "work. No summary is wanted. Go on with your next tool call and finish the task as your "
                          "instructions say.")
    step_reset_note: str = ("Operator note: this message starts a new budget of {steps} steps, and your tools are "
                            "enabled again. The earlier \"CRITICAL - MAXIMUM STEPS REACHED\" notice in this session "
                            "applied only to that one earlier request and no longer applies: use your tools as usual.\n\n")
    step_reset_cleared: str = ("Operator note: this message starts a new budget of {steps} steps, and your tools are "
                               "enabled again: use them as usual.\n\n")
    step_notice_gone: str = "(The step limit of that request was reached. The next message starts a new budget.)"
    machine_stop: str = "by a machine stop"
    gateway_error: str = "by a model-gateway error"

    def resume_after(self, gateway: bool) -> str:
        return self.resume.replace(self.machine_stop, self.gateway_error) if gateway else self.resume


@dataclass
class Provider:
    """How opencode names the endpoint: provider id (also the `-m <id>/<model>` prefix), display name,
    and where a custom `command` mounts the API key file in its container (`key_path`). The bundled
    sandbox never puts the key in the model's container: its forwarder adds it (Session.model_url)."""
    id: str = "endpoint"
    name: str = "OpenAI-compatible endpoint"
    key_path: str = "/run/harness/key"


DEFAULT_TIMING, DEFAULT_PROMPTS, DEFAULT_PROVIDER = Timing(), Prompts(), Provider()


# ----------------------------------------------------------------------------- opencode's config

def gateway_context(base_url: str, key_file: str | None, model: str, timeout: float = 5) -> tuple[int, str]:
    """(context, source) for opencode's limit.context: the endpoint's /models `context_length` for
    `model` (an aisathome gateway reports the smallest context among the servers of that model).
    DEFAULT_CONTEXT when the call fails or the model has none. Asked again before every segment, so a
    resume gets a changed value. The key is sent in a header only, never logged, and not on a redirect."""
    try:
        req = urllib.request.Request(base_url.rstrip("/") + "/models")
        if key_file:
            # unredirected: a redirect (to another host, or to plain HTTP) never carries the key
            req.add_unredirected_header("Authorization", "Bearer " + Path(key_file).read_text().strip())
        with urllib.request.urlopen(req, timeout=timeout) as r:
            data = json.loads(r.read())
        for m in data.get("data", []):
            if m.get("id") == model and int(m.get("context_length") or 0) > 0:
                return int(m["context_length"]), "gateway /v1/models"
        return DEFAULT_CONTEXT, f"default ({model} has no context_length in /v1/models)"
    except Exception as e:  # noqa: BLE001  (any failure means: the default)
        return DEFAULT_CONTEXT, f"default (/v1/models: {type(e).__name__})"


_HEADER_NAME = re.compile(r"[!#$%&'*+.^_`|~0-9A-Za-z-]+")
_HEADER_VALUE = re.compile(r"[\x20-\x7e]*")


def request_headers(headers: dict | None) -> dict:
    """Extra headers for every model request (a queue task's `X-Aisathome-Task`), checked: a token as the
    name, visible ASCII and spaces as the value; never Authorization (the key is the forwarder's or opencode's)."""
    out = {}
    for k, v in (headers or {}).items():
        k, v = str(k), str(v)
        if not _HEADER_NAME.fullmatch(k) or not _HEADER_VALUE.fullmatch(v) or k.lower() in ("authorization", "host"):
            raise ValueError(f"model request header {k!r}: not allowed")
        out[k] = v
    return out


def opencode_config(base_url: str, key_file: str | None, model: str, steps: int,
                    model_options: dict | None = None, context: int = DEFAULT_CONTEXT,
                    provider: Provider = DEFAULT_PROVIDER, headers: dict | None = None,
                    extra: dict | None = None) -> dict:
    """opencode v2 config. `model_options` uses the v1 `options` form that v2 migrates: `reasoningEffort`
    becomes the request's `reasoning_effort`, and every other key (temperature, top_p, top_k, min_p,
    presence_penalty, ...) is sent verbatim in the request body (2.0.28 and 2.4.2 both, checked 2026-11-28).
    Web tools are off. With `key_file`, the
    config names the key's path in the container (`provider.key_path`), never the key; without it (the
    bundled sandbox, whose forwarder adds the key), a placeholder that the forwarder drops. `headers` go with
    every request (the provider's `headers` option; the forwarder passes them on); none: the config as before.
    `extra` (merge_config) adds the project's own settings, e.g. opencode24_config; none: the config as before."""
    cfg = _base_config(base_url, key_file, model, steps, model_options, context, provider, headers)
    return merge_config(cfg, extra) if extra else cfg


# the loop's own keys: the endpoint, the model, the agent whose step cap it sets, and the tools it allows (v1 names,
# and the v2 names opencode 2.4 migrates them to)
OWN_KEYS = ("provider", "providers", "model", "agent", "agents", "default_agent", "mode", "permission", "permissions",
            "tools")


def merge_config(cfg: dict, extra: dict) -> dict:
    """`cfg` with `extra` merged in, dicts recursively (a copy). Refuses the loop's own keys (OWN_KEYS)."""
    own = sorted(set(extra) & set(OWN_KEYS))
    if own:
        raise ValueError(f"opencode config: {', '.join(own)} are the loop's own settings")

    def merged(a: dict, b: dict) -> dict:
        out = dict(a)
        for k, v in b.items():
            out[k] = merged(out[k], v) if isinstance(v, dict) and isinstance(out.get(k), dict) else v
        return out
    return merged(cfg, extra)


def compaction_buffer_2028(context: int) -> int:
    """The tokens opencode 2.0.28 keeps free below a context window before it compacts (its default): a tenth of
    the window, and at least 16,000 for a window of 32,000 or more. 2.4 keeps 15% (and the same minimum)."""
    return max(context // 10, 16_000 if context >= 32_000 else 0)


def opencode24_config(context: int, keep_tokens: int = 15_000, buffer: int | str | None = None) -> dict:
    """The settings that make opencode 2.4 compact and run as 2.0.28 did, for `Session.config_extra` (as
    `lambda ctx: opencode24_config(ctx)`): compaction when the conversation reaches the window less 2.0.28's
    buffer (compaction_buffer_2028; `buffer` overrides it: tokens, or a share such as "15%"), keeping
    `keep_tokens` of recent conversation beside the summary (15,000, both versions' default), the summary
    written when compaction is due (no background summary, on by default since 2.3.1), and no automations (on
    by default since 2.4.0). opencode 2.0.28 accepts these keys too: its own compaction keys at its defaults,
    and it ignores the others. The sandbox's environment adds OPENCODE24_ENV."""
    return {"compaction": {"auto": True, "background": False,
                           "buffer": compaction_buffer_2028(context) if buffer is None else buffer,
                           "keep": {"tokens": keep_tokens}},
            "automations": False}


# The environment for opencode 2.4 in the sandbox (Recipe.env): no ~/.claude/CLAUDE.md or Claude Code skills read
# (2.3.1 reads them again), and no opencode free models offered (a session given one at startup, opencode
# #66110, would call a host the sandbox cannot reach). opencode 2.0.28 knows neither and ignores them.
OPENCODE24_ENV = {"OPENCODE_DISABLE_CLAUDE_CODE": "1", "OPENCODE_DISABLE_FREE_MODELS": "1"}


def _base_config(base_url: str, key_file: str | None, model: str, steps: int, model_options: dict | None,
                 context: int, provider: Provider, headers: dict | None) -> dict:
    m: dict = {"name": model, "limit": {"context": context, "output": 32768}}
    if model_options:
        m["options"] = dict(model_options)
    options = {"baseURL": base_url, "apiKey": "{file:" + provider.key_path + "}" if key_file else "dummy"}
    hdrs = request_headers(headers)
    if hdrs:
        options["headers"] = hdrs
    return {
        "$schema": "https://opencode.ai/config.json",
        "provider": {
            provider.id: {
                "npm": "@ai-sdk/openai-compatible",
                "name": provider.name,
                "options": options,
                "models": {model: m},
            }
        },
        "model": f"{provider.id}/{model}",
        "autoupdate": False,
        "share": "disabled",
        "permission": {"webfetch": "deny", "websearch": "deny", "external_directory": "allow"},
        "tools": {"webfetch": False, "websearch": False},
        "agent": {"build": {"steps": steps}},
    }


def opencode_args(model: str, session: str | None, provider: Provider = DEFAULT_PROVIDER) -> list[str]:
    """opencode's arguments for one segment (the message goes last)."""
    oc = ["run", "--standalone", "--auto", "--format", "json", "-m", f"{provider.id}/{model}"]
    if session:
        oc += ["--session", session]
    return oc


# ----------------------------------------------------------------------------- the stale step-limit notice

DB = ".local/share/opencode/opencode.db"      # opencode's session database, relative to the sandbox HOME


def clear_step_notice(home: Path | None, prompts: Prompts = DEFAULT_PROMPTS, work: Path | None = None) -> dict | None:
    """Replace opencode's stored step-limit notice in the session's database (in the sandbox HOME, while no
    container runs). Reports what it did: {"replaced": rows changed now, "gone": rows an earlier follow-up
    changed, "left": rows still holding the notice}, or None when it cannot read the database.
    Rows: `session_message`, type `assistant`, `data` as in the session export (opencode 2.0: the message's text
    parts in `content`); and from opencode 2.4.0 on, where each part of an assistant message is a row of its own
    and the message row holds none, the `session_part` rows of type `text` of assistant messages (`data`
    {"type": "text", "text": ...}). Both are read when there.

    The HOME is the model's: the database and its -wal/-shm files are read without following symlinks
    (safefs) into `work` (a host-only directory), changed there, checkpointed into one file and written
    back by rename; the -wal/-shm files in the HOME are removed. SQLite never opens a path in the HOME."""
    if not home:
        return None
    import tempfile
    try:
        data = safefs.read_bytes(home, DB)
    except (OSError, ValueError):
        return None
    work = Path(work) if work else Path(tempfile.gettempdir())
    work.mkdir(parents=True, exist_ok=True)
    notice = f"CRITICAL - {MAX_STEPS_MARK}"
    messages = "SELECT id, data FROM session_message WHERE type = 'assistant' AND data LIKE ?"
    parts = ("SELECT p.message_id, p.ordinal, p.data FROM session_part p JOIN session_message m ON m.id = p.message_id "
             "WHERE m.type = 'assistant' AND p.type = 'text' AND p.data LIKE ?")
    with tempfile.TemporaryDirectory(dir=work) as d:
        db = Path(d) / "opencode.db"
        db.write_bytes(data)
        for ext in ("-wal", "-shm"):
            try:
                (Path(d) / f"opencode.db{ext}").write_bytes(safefs.read_bytes(home, DB + ext))
            except FileNotFoundError:
                pass
            except (OSError, ValueError):
                return None
        try:
            con = sqlite3.connect(db, timeout=10)
            try:
                has_parts = bool(con.execute("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'session_part'")
                                 .fetchone())

                def count(text: str) -> int:
                    n = len(con.execute(messages, (f"%{text}%",)).fetchall())
                    return n + (len(con.execute(parts, (f"%{text}%",)).fetchall()) if has_parts else 0)
                replaced = 0
                with con:
                    for mid, row in con.execute(messages, (f"%{MAX_STEPS_MARK}%",)).fetchall():
                        dd = json.loads(row)
                        hit = [c for c in dd.get("content", []) if c.get("type") == "text"
                               and c.get("text", "").startswith(notice)]
                        for c in hit:
                            c["text"] = prompts.step_notice_gone
                        if hit:
                            replaced += 1
                            con.execute("UPDATE session_message SET data = ? WHERE id = ?", (json.dumps(dd, ensure_ascii=False), mid))
                    for mid, ordinal, row in (con.execute(parts, (f"%{MAX_STEPS_MARK}%",)).fetchall() if has_parts else []):
                        dd = json.loads(row)
                        if isinstance(dd, dict) and dd.get("type") == "text" and str(dd.get("text", "")).startswith(notice):
                            dd["text"] = prompts.step_notice_gone
                            replaced += 1
                            con.execute("UPDATE session_part SET data = ? WHERE message_id = ? AND ordinal = ?",
                                        (json.dumps(dd, ensure_ascii=False), mid, ordinal))
                report = {"replaced": replaced, "gone": count(prompts.step_notice_gone) - replaced, "left": count(notice)}
                if replaced:
                    con.execute("PRAGMA wal_checkpoint(TRUNCATE)")
            finally:
                con.close()
        except (sqlite3.Error, ValueError, AttributeError):
            return None
        if replaced:
            safefs.write_bytes(home, DB, db.read_bytes())
            for ext in ("-wal", "-shm"):
                safefs.unlink(home, DB + ext)
        return report


def notice_cleared(report: dict | None) -> bool:
    """The session held the notice and holds it no more. Finding none in a session that hit the limit is not
    that: the notice is somewhere this does not look, and the note must still say that it no longer applies."""
    return bool(report) and not report["left"] and report["replaced"] + report["gone"] > 0


def with_step_reset(message: str, events: Path, steps: int, home: Path | None = None, report: dict | None = None,
                    prompts: Prompts = DEFAULT_PROMPTS, clear: Callable[[Path | None], dict | None] | None = None) -> str:
    """Prefix a note when the session so far hit opencode's step limit, and take the notice out of the
    session in `home` (`clear`, default clear_step_notice); `report` (if given) gets its report, for run.json."""
    if events.exists() and MAX_STEPS_MARK in events.read_text(errors="replace"):
        done = clear(home) if clear else clear_step_notice(home, prompts)
        if report is not None:
            report.update(done or {"unread": True})
        note = prompts.step_reset_cleared if notice_cleared(done) else prompts.step_reset_note
        return note.format(steps=steps) + message
    return message


def stopped_on_step_limit(events: Path, start: int = 0) -> bool:
    """The round's last turn is a text-only answer that says the steps ran out, with no RESULT line."""
    try:
        with open(events, "rb") as fh:
            fh.seek(start or 0)
            lines = fh.read().decode(errors="replace").splitlines()
    except OSError:
        return False
    last = max((i for i, ln in enumerate(lines) if '"type":"step_start"' in ln), default=None)
    if last is None:
        return False
    text = []
    for ln in lines[last:]:
        try:
            ev = json.loads(ln)
        except ValueError:
            continue
        if ev.get("type") == "tool_use":
            return False
        if ev.get("type") == "text":
            text.append((ev.get("part") or {}).get("text") or "")
    said = "".join(text)
    return bool(STOP_SAYS_LIMIT.search(said[:800])) and not re.search(r"^RESULT: ", said, re.M)


# ----------------------------------------------------------------------------- the nudges' watchers

def tree_changed(git: TreeGit, targets: list[str], accept: Callable[[str], bool] = lambda path: True) -> bool:
    """A target file differs from the base (new files included); with no targets, any changed path that
    `accept`s. If git fails (no base, an error), True: never nudge on a doubt."""
    try:
        paths = git.changed(targets or [])
    except (subprocess.CalledProcessError, OSError):
        return True
    return bool(targets and paths) or any(accept(x) for x in paths)


def interruptions(segments: list[dict]) -> int:
    """Segments that continued after an interruption: every later one, except after a nudge's stop or a
    preemption's pause (those do not count against max_resumes). A mark frees the segment after it, so the
    last segment's mark (a give-back, or a nudge whose round then found its budget spent) frees nothing yet."""
    ours = ("first_edit_nudge", "loop_nudge", "step_continue", "preempt_wait_exhausted")
    return max(0, len(segments) - 1 - sum(1 for s_ in segments[:-1]
                                          if "preempt_pause_s" in s_ or any(s_.get(k) for k in ours)))


class FirstEditWatch:
    """Follows a round's events (run_segment polls it): `poll` is True when the segment should stop for the
    nudge, at the first moment after `step` finished steps with no target changed when no step is open (the
    last event is a step_finish: every tool call of the session has ended), or `grace` steps later.
    `changed()` says whether the model has changed its targets."""

    def __init__(self, events: Path, step: int, changed: Callable[[], bool], targets: list[str] = (),
                 grace: int = DEFAULT_TIMING.first_edit_grace):
        self.events, self.step, self.changed, self.targets, self.grace = events, step, changed, list(targets), grace
        self.offset = self.steps = 0
        self.last = None
        self.edited = False

    def read(self):
        try:
            with open(self.events, "rb") as fh:
                fh.seek(self.offset)
                data = fh.read()
        except OSError:
            return
        end = data.rfind(b"\n") + 1
        self.offset += end
        for m in STEP_TS.finditer(data[:end]):
            self.last = m.group(1)
            self.steps += m.group(1) == b"step_finish"

    @property
    def near(self) -> bool:
        return not self.edited and self.steps >= self.step

    def again(self) -> bool:
        """Asked after it fired: whether it keeps watching and may stop the round once more (a subclass's
        later nudge; it must not fire for the same reason twice). The first-edit nudge itself: never."""
        return False

    def poll(self) -> bool:
        if self.edited:
            return False
        self.read()
        if self.steps < self.step:
            return False
        if self.changed():
            self.edited = True
            return False
        return self.last == b"step_finish" or self.steps >= self.step + self.grace


class LoopWatch:
    """Follows a round's events from `offset` (run_segment polls it): `poll` is True once a command has come
    back the same `repeats` times, when no step is open, or `grace` steps later."""

    def __init__(self, events: Path, offset: int = 0, repeats: int = loop_guard.REPEATS,
                 grace: int = DEFAULT_TIMING.loop_grace):
        self.events, self.offset, self.repeats, self.grace = events, offset, repeats, grace
        self.tracker = loop_guard.Tracker(repeats)
        self.steps = self.hit_at = 0
        self.last = self.signature = None

    def read(self):
        try:
            with open(self.events, "rb") as fh:
                fh.seek(self.offset)
                data = fh.read()
        except OSError:
            return
        end = data.rfind(b"\n") + 1
        self.offset += end
        for line in data[:end].splitlines():
            m = STEP_TS.match(line)
            if m:
                self.last = m.group(1)
                self.steps += m.group(1) == b"step_finish"
            elif self.signature is None and b'"tool_use"' in line:
                try:
                    sig = self.tracker.see(json.loads(line))
                except ValueError:
                    continue
                if sig:
                    self.signature, self.hit_at = sig, self.steps

    @property
    def near(self) -> bool:
        return self.signature is not None

    def poll(self) -> bool:
        self.read()
        return self.near and (self.last == b"step_finish" or self.steps >= self.hit_at + self.grace)

    def record(self) -> dict:
        return {"fired": True, "signature": self.signature, "count": self.repeats, "at_step": self.steps}


# ----------------------------------------------------------------------------- time, errors, checkpoints

def model_time_s(events: Path, start: int = 0, now: float | None = None) -> float:
    """Seconds the model worked in events.jsonl from byte offset `start`: per step, the last
    step_start before its step_finish to that step_finish (a request retried after a queue timeout
    has an earlier step_start of its own). With `now`, a step still open counts up to now, unless an
    endpoint error came after its start: an attempt that failed is the endpoint's, not the model's, and
    the wait for opencode's retry is not model time either. A step left open by a stop (no step_finish
    before the next step_start) counts nothing here; the stopped segment's `open_step_s` holds it
    (model_used_s). opencode 2.4 retries an attempt within its step (a `retry` event, no new step_start): the
    step then counts from the retried attempt's first output in the events (the start of its first text or
    tool part), so its wait and the attempt's generation before that output are not counted; a retried step
    with no output before its step_finish counts nothing."""
    try:
        with open(events, "rb") as fh:
            fh.seek(start)
            data = fh.read()
    except OSError:
        return 0.0
    total, open_ts = _closed_and_open(data)
    if now is not None and open_ts is not None:
        total += max(0.0, now - open_ts)
    return total


def _line_at(data: bytes, pos: int) -> bytes:
    end = data.find(b"\n", pos)
    return data[pos:end if end >= 0 else len(data)]


def _output_start(line: bytes, ts: float) -> float:
    """When the part of an output line (text, reasoning, tool_use) began: its `time.start` (a tool's
    `state.time.start`), never later than the line itself; the line's time when it has none."""
    try:
        p = json.loads(line).get("part") or {}
        t = (p.get("time") or (p.get("state") or {}).get("time") or {}).get("start")
        return min(ts, int(t) / 1000) if t else ts
    except (ValueError, TypeError, AttributeError):
        return ts


def _closed_and_open(data: bytes, pos: int = 0, endpos: int | None = None) -> tuple[float, float | None]:
    """The finished steps' seconds in data[pos:endpos], and the start of a step still open at its end
    (None when the last step finished, or an error event came after its start)."""
    total, open_ts, failed, retry_at = 0.0, None, False, None
    for m in TIMED.finditer(data, pos, len(data) if endpos is None else endpos):
        kind, ts = m.group(1), int(m.group(2)) / 1000
        if kind == b"step_start":
            open_ts, failed, retry_at = ts, False, None
        elif kind == b"error":
            failed = True                  # a step that still finishes counts as before
        elif kind == b"retry":
            if open_ts is not None:        # opencode 2.4: the attempt failed and is retried in the same step
                failed, retry_at = True, ts
        elif kind in OUTPUT:
            if retry_at is not None and open_ts is not None:     # the retried attempt's first output
                open_ts, failed, retry_at = max(retry_at, _output_start(_line_at(data, m.start()), ts)), False, None
        elif open_ts is not None:
            if retry_at is None:
                total += max(0.0, ts - open_ts)
            open_ts, retry_at = None, None
    return total, None if failed else open_ts


def open_step_s(events: Path, start: int = 0, now: float | None = None) -> float:
    """Seconds, up to `now`, of the step still open at the end of events.jsonl from byte offset `start`
    (0 when the last step finished). run_segment records it for the step its segment's stop interrupted,
    which model_time_s alone never counts afterwards (the next step_start supersedes it)."""
    if now is None:
        return 0.0
    return max(0.0, model_time_s(events, start, now) - model_time_s(events, start))


def model_used_s(events: Path, start: int, segments: list[dict]) -> float:
    """The model time spent from byte offset `start`: its finished steps, and the steps that the segments
    from there were stopped in the middle of (their `open_step_s`). A segment's open step counts only if
    its events still end in an open step (a run that died after a checkpoint may have finished it, and
    then model_time_s counts it)."""
    total = model_time_s(events, start)
    segs = [sg for sg in segments if sg.get("events_offset", -1) >= start]
    if not any(sg.get("open_step_s") for sg in segs):
        return total
    try:
        data = events.read_bytes()
    except OSError:
        return total
    starts = sorted({sg["events_offset"] for sg in segs})
    for sg in segs:
        if not sg.get("open_step_s"):
            continue
        o = sg["events_offset"]
        end = next((x for x in starts if x > o), len(data))
        if _closed_and_open(data, o, end)[1] is not None:
            total += sg["open_step_s"]
    return total


def stall_limit(last_event: str, timing: Timing = DEFAULT_TIMING) -> float:
    """Seconds of silence after an error event before run_segment treats the run as hung (after opencode 2.4's
    `retry`, whose retried attempt streams without events: Timing.stall_after_retry_s)."""
    if '"type":"retry"' in last_event:
        return max(timing.stall_after_retry_s, timing.stall_after_preempt_s if PREEMPTED in last_event else 0)
    return timing.stall_after_preempt_s if PREEMPTED in last_event else timing.stall_after_error_s


def _errorish(line: str) -> bool:
    return any(k in line for k in ERRORISH)


def recovered_after_error(events_tail: str) -> bool:
    """True if opencode went on after the last error of the segment: it retried the request itself (a
    preemption, a dropped stream). opencode 2.0 sets exit code 1 on any failed step, also one it continued, and
    starts a retried attempt with a new step_start; opencode 2.4 reports the attempt as a `retry` event, goes on
    in the same step (its output or step_finish follow), and exits 0 when the turn ends well."""
    lines = events_tail.splitlines()
    errs = [i for i, l in enumerate(lines) if _errorish(l)]
    if not errs:
        return False
    after = lines[errs[-1] + 1:]
    went_on = ('"type":"step_start"',) + (('"type":"step_finish"', '"type":"text"', '"type":"tool_use"',
                                          '"type":"reasoning"') if '"type":"retry"' in lines[errs[-1]] else ())
    return any(k in l for l in after for k in went_on)


def gateway_interrupted(seg: dict, tail: str, preempt_pause: bool = False) -> bool:
    """Whether a segment that ended (exit code, stall) on an endpoint error should be resumed.
    Not when opencode itself went on after the error (it retried, e.g. after a preemption). With
    `preempt_pause`: also when opencode retried after a preemption and then exited inside a step (it ran out
    of retries while the endpoint kept preempting it): `ended_in_preempted_step`."""
    if seg["suspend_interrupted"] or seg["timed_out"]:
        return False
    if seg.get("background_wait_stopped"):
        # opencode 2.4 writes a failed turn's error only after the turn's background jobs end: a stop before that
        # leaves the retries that failed it (a retry with nothing after it) as the endpoint error
        return not recovered_after_error(tail) and gateway_error(tail)
    if preempt_pause and seg["exit"] != 0 and ended_in_preempted_step(tail):
        return True
    return bool((seg["exit"] != 0 or seg.get("stalled_after_error"))
                and (seg.get("stalled_after_error") or not recovered_after_error(tail))
                and gateway_error(tail))


def gateway_error(tail: str) -> bool:
    """An endpoint error in the segment's events. With opencode 2.4 (a `retry` in them), only the error the
    segment ended on counts: a retried attempt that recovered is not why it ended (a later compaction failure
    or a stopped run is not the endpoint's). opencode 2.0's events: any endpoint error, as before."""
    if '"type":"retry"' not in tail:
        return bool(GATEWAY_ERROR.search(tail))
    errs = [ln for ln in tail.splitlines() if _errorish(ln)]
    return bool(errs and GATEWAY_ERROR.search(errs[-1]))


def ended_in_preempted_step(tail: str) -> bool:
    """The segment's last error (or opencode 2.4 retry) was a preemption and no step finished after it."""
    lines = [ln for ln in tail.splitlines() if ln.strip()]
    errs = [i for i, ln in enumerate(lines) if _errorish(ln)]
    if not errs or PREEMPTED not in lines[errs[-1]]:
        return False
    return not any('"type":"step_finish"' in ln for ln in lines[errs[-1] + 1:])


def last_retry_at(line: str) -> float:
    """A `retry` event's `nextRetryAt` in epoch seconds (when opencode 2.4 sends the attempt again); 0 for any
    other line."""
    if '"type":"retry"' not in line:
        return 0.0
    try:
        return float(json.loads(line).get("nextRetryAt") or 0) / 1000
    except (ValueError, TypeError, AttributeError):
        return 0.0


EVENT_TS = re.compile(rb'^\{"type":"(step_start|step_finish|error)","timestamp":(\d+)', re.M)


def preempt_stats(data: bytes, end_s: float | None = None, until_s: float | None = None) -> dict:
    """A segment's preemptions (its events, `data`): {"preempted": n, "preempt_wait_s": s}, the wait being
    the time from each preemption to the next step's start (its first streamed chunk) or the next other
    error event, or to `end_s` (epoch seconds) when none followed: what the session waited for the endpoint
    after it was preempted. With `until_s`: as it stood at that time (later events left out, an open wait counted up to it).
    opencode 2.4 reports a preemption it retries as a `retry` event and starts no new step for the retried
    attempt: that wait also ends at the step's next output or step_finish."""
    n, wait, since, in_step = 0, 0.0, None, False
    if until_s is not None:
        end_s = until_s
    for ln in data.splitlines():
        m = TIMED.match(ln)
        if not m:
            continue
        kind, ts = m.group(1), int(m.group(2)) / 1000.0
        if until_s is not None and ts > until_s:
            break
        if kind in (b"error", b"retry") and PREEMPTED.encode() in ln:
            n += 1
            in_step = in_step or kind == b"retry"
            if since is None:
                since = ts
        elif since is not None and (kind in (b"step_start", b"error", b"retry")
                                    or (in_step and (kind in OUTPUT or kind == b"step_finish"))):
            # the next step's start ends the wait, and so does another error (a 502 on the retry): the
            # time after that is the endpoint's ordinary trouble, not a preemption's. A retried attempt's
            # output ends it where model time takes over (_closed_and_open)
            end = _output_start(ln, ts) if kind in OUTPUT else ts
            wait += max(0.0, end - since)
            since, in_step = None, False
    if since is not None and end_s is not None:
        wait += max(0.0, end_s - since)
    return {"preempted": n, "preempt_wait_s": round(wait, 1)}


def segment_preempt_wait_s(path: Path, start: int, now: float) -> tuple[float, bool]:
    """preempt_stats' wait for the events in `path` from byte `start` (a segment's), up to `now` (epoch s),
    and whether that wait is still going on (no step started since the last preemption)."""
    try:
        with open(path, "rb") as fh:
            fh.seek(start)
            data = fh.read()
    except OSError:
        return 0.0, False
    wait = preempt_stats(data, now)["preempt_wait_s"]
    return wait, wait > preempt_stats(data)["preempt_wait_s"]


def preempt_waited(segments: list[dict]) -> tuple[float, int]:
    """What counts against Timing.preempt_wait_cap_s, from the segments' records: the seconds waited after
    preemptions (each segment's `preempt_wait_s` and the backoff after it, `preempt_pause_s`) and the
    number of those backoffs, since the last segment that spent the cap (a task given back after that
    starts a fresh wait)."""
    i = max((k + 1 for k, sg in enumerate(segments) if sg.get("preempt_wait_exhausted")), default=0)
    segs = segments[i:]
    return (sum(sg.get("preempt_wait_s", 0) + sg.get("preempt_pause_s", 0) for sg in segs),
            sum(1 for sg in segs if "preempt_pause_s" in sg))


def checkpoint_diff(raw: Path, git: TreeGit) -> int:
    """The model's edits so far (against the base, new files included) to raw/model.diff, written
    atomically. Host-side git never uses the tree's own .git (hostgit). Returns the diff's size in
    bytes, or -1 if it could not be made (no base, a git error)."""
    try:
        d = git.diff()
    except (subprocess.CalledProcessError, OSError):
        return -1
    _atomic_write(raw / "model.diff", d)
    return len(d)


def _atomic_write(path: Path, text: str | bytes):
    tmp = path.with_name(f".{path.name}.{os.getpid()}.tmp")
    if isinstance(text, bytes):
        tmp.write_bytes(text)
    else:
        tmp.write_text(text)
    tmp.replace(path)


def step_segments(segments: list[dict], round_no: int, raw: Path | None = None) -> list[dict]:
    """Segments that recorded where they began (`events_offset`, `started_at`), for stepmetrics: this
    round's, and with `raw` the earlier rounds' (run.round<N>.json is round N). A segment after the first
    of its round continued an interrupted session (`resumed`)."""
    rounds = []
    if raw is not None:
        for r in range(1, round_no):
            try:
                rounds.append((r, json.loads((raw / f"run.round{r}.json").read_text()).get("segments") or []))
            except (OSError, ValueError):
                pass
    rounds.append((round_no, segments))
    return [{"offset": s["events_offset"], "t0": s["started_at"], "resumed": i > 0, "round": r}
            for r, segs in rounds for i, s in enumerate(segs)
            if s.get("events_offset") is not None and s.get("started_at")]


def read_lockwait(home: Path, rel: str = LOCKWAIT) -> list[tuple[int, int]]:
    """(asked, got) epoch seconds from the build-slot log in the sandbox HOME (read without symlinks)."""
    try:
        text = safefs.read_text(home, rel, limit=2**20)
    except (OSError, ValueError):
        return []
    out = []
    for line in text.splitlines():
        a = line.split()
        if len(a) >= 2 and a[0].isdigit() and a[1].isdigit():
            out.append((int(a[0]), int(a[1])))
    return out


def write_steps(raw: Path, task_id: str, segs: list[dict], lockwait: list[tuple[int, int]] | None = None,
                log: Callable[[str], None] = print):
    """Append the steps finished so far to raw/steps.jsonl (no step twice, also after a resume).
    Never stops the run."""
    try:
        stepmetrics.append_new(raw, task_id, segs, lockwait=lockwait)
    except Exception as e:  # noqa: BLE001
        log(f"steps.jsonl not updated: {type(e).__name__}: {e}")


def write_partial_run(raw: Path, meta: dict):
    """run.json while the session runs (`partial: true`); run_session overwrites it when the run ends.
    It carries what a resume reads: the session id and the segments so far, the running one marked as
    interrupted with its awake time up to now."""
    _atomic_write(raw / "run.json", json.dumps({**meta, "partial": True,
                                                 "updated_at": time.strftime("%Y-%m-%dT%H:%M:%S%z")}, indent=1))


# ----------------------------------------------------------------------------- one segment

class BackgroundWait:
    """Follows a segment's events from `offset` (run_segment polls it): opencode 2.4's `background_wait` event
    (after the turn, `run` waits for the turn's background jobs). `poll()` reads the new events and returns the
    seconds since the segment's first one (-1 while there is none). A job's result can wake the session for a new
    turn, which may start another job, and opencode writes the event again only when the number of jobs changes:
    so the count goes on from the first event, through any wake. `steps` counts the segment's step_finish events."""

    def __init__(self, events: Path, offset: int = 0):
        self.events, self.offset, self.since, self.steps = events, offset, None, 0

    def poll(self) -> float:
        try:
            with open(self.events, "rb") as fh:
                fh.seek(self.offset)
                data = fh.read()
        except OSError:
            return self.waited()
        end = data.rfind(b"\n") + 1
        self.offset += end
        for ln in data[:end].splitlines():
            if ln.startswith(b'{"type":"background_wait","timestamp":') and self.since is None:
                m = re.match(rb'\{"type":"background_wait","timestamp":(\d+)', ln)
                self.since = int(m.group(1)) / 1000 if m else time.time()
            elif ln.startswith(b'{"type":"step_finish"'):
                self.steps += 1
        return self.waited()

    def waited(self) -> float:
        return -1.0 if self.since is None else max(0.0, time.time() - self.since)



@dataclass
class _SegmentCaps:
    """What stops a running segment before its own end (run_segment's arguments of the same names)."""
    active_left_s: float
    model_left_s: float | None = None
    preempt_wait_left_s: float | None = None
    steps_left: int | None = None


@dataclass
class _SegmentPoll:
    """One running segment as run_segment polls it: its events, its clocks and its record so far."""
    events: Path
    start_size: int                       # the events file's size when the segment began: its own events follow
    timing: Timing
    log: Callable[[str], None]
    m0: float                             # the segment's start, on the monotonic and on the wall clock
    w0: float
    mp: float                             # the poll before this one, on both clocks
    wp: float
    bg: BackgroundWait
    seg: dict                             # the segment's record, as far as it is known
    suspended: float = 0.0                # the jumps of the wall clock, and the poll before the first
    suspended_from: float | None = None

    @property
    def pause(self) -> bool:
        return self.timing.preempt_wait_cap_s > 0


def run_segment(cmd: list[str], raw: Path, active_left_s: float, on_tick=None,
                model_left_s: float | None = None, nudge: FirstEditWatch | None = None,
                loop: LoopWatch | None = None, *, timing: Timing = DEFAULT_TIMING,
                before: Callable[[], object] | None = None, stop: Callable[[], object] | None = None,
                preempt_wait_left_s: float | None = None, log: Callable[[str], None] = print,
                steps_left: int | None = None) -> dict:
    """Run one opencode invocation (`cmd`), its stdout appended to raw/events.jsonl. `active_left_s` caps
    awake (monotonic) time; `model_left_s` (if given) caps the model's own time in this segment
    (model_time_s), the time cap proper. `nudge` (if given) can stop the segment for the first-edit nudge
    (`first_edit_nudge` in the result), `loop` (if given) for the stuck-loop nudge (`loop_nudge`).
    On a suspend (the wall clock jumps past the monotonic clock) the run is stopped after wake-up so the
    session can be continued; the model's edits in the tree are the checkpoint. `before()` runs first
    (remove a leftover container); `stop()` stops the container (default: terminate the process).
    With Timing.preempt_wait_cap_s: the wait after a preemption is not awake time for `active_left_s`, the
    result has `preempted` and `preempt_wait_s` (on the awake clock: a suspend is not a wait) and
    `preempt_ended` (it ended inside a preempted step), and a segment still waiting after a preemption
    when its wait reaches `preempt_wait_left_s` (if given) is stopped (`preempt_wait_exhausted`).
    opencode 2.4: a segment that has waited Timing.background_wait_s since its first `background_wait` is
    stopped (`background_wait_stopped`), and so is one that, after such a wait, has finished more than
    `steps_left` steps (a background job's result woke a turn, whose step count opencode starts afresh)."""
    if before:
        before()
    m0, w0 = time.monotonic(), time.time()
    start_size = (raw / "events.jsonl").stat().st_size if (raw / "events.jsonl").exists() else 0
    w = _SegmentPoll(raw / "events.jsonl", start_size, timing, log, m0, w0, m0, w0,
                     BackgroundWait(raw / "events.jsonl", start_size),
                     {"timed_out": False, "suspend_interrupted": False})
    caps = _SegmentCaps(active_left_s, model_left_s, preempt_wait_left_s, steps_left)
    with open(raw / "events.jsonl", "a") as out, open(raw / "opencode.stderr.log", "a") as err:
        p = subprocess.Popen(cmd, stdout=out, stderr=err)
        while True:
            try:
                p.wait(timeout=min(timing.poll_s, timing.first_edit_poll_s)
                       if (nudge and nudge.near) or (loop and loop.near) else timing.poll_s)
                break
            except subprocess.TimeoutExpired:
                pass
            if nudge and nudge.poll():
                w.seg["first_edit_nudge"] = True
                break
            if loop and loop.poll():
                w.seg["loop_nudge"] = True
                break
            if _segment_stops(w, caps, on_tick):
                break
        if p.poll() is None:
            _stop_process(p, stop)
    return _segment_record(w, p.returncode)


def _segment_stops(w: _SegmentPoll, caps: _SegmentCaps, on_tick) -> bool:
    """One poll of a segment that is still running, after the nudges: True when it is to be stopped (the
    reason is in its record). `on_tick` runs when neither a suspend nor a cap stops it."""
    mn, wn = time.monotonic(), time.time()
    if _suspend_seen(w, mn, wn) or _cap_reached(w, caps, mn, wn):
        return True
    if on_tick:
        on_tick(mn - w.m0)
    return _stalled_after_error(w) or _background_wait_over(w, caps.steps_left)


def _suspend_seen(w: _SegmentPoll, mn: float, wn: float) -> bool:
    """The wall clock jumped past the monotonic clock since the last poll: the machine was suspended."""
    jump = (wn - w.wp) - (mn - w.mp)
    if jump > w.timing.suspend_jump_s:
        w.suspended, w.suspended_from = w.suspended + jump, w.wp
        w.mp, w.wp = mn, wn
        w.seg["suspend_interrupted"] = True
        w.log(f"machine was suspended for {jump / 60:.1f} min; checkpointing and continuing the session")
        return True
    w.mp, w.wp = mn, wn
    return False


def _cap_reached(w: _SegmentPoll, caps: _SegmentCaps, mn: float, wn: float) -> bool:
    """The wait cap after a preemption, the awake time or the model's own time is spent."""
    # a wait after a preemption is a pause, not awake time (as for the ceiling in run_session); no
    # suspend so far in this segment, so its wall-clock events measure awake time
    waited, waiting = segment_preempt_wait_s(w.events, w.start_size, wn) if w.pause else (0.0, False)
    if waiting and caps.preempt_wait_left_s is not None and waited >= caps.preempt_wait_left_s:
        w.seg["preempt_wait_exhausted"] = True
        w.log(f"waited {waited / 60:.0f} min after preemptions in this segment: the wait cap is spent")
        return True
    if mn - w.m0 - waited >= caps.active_left_s:
        w.seg["timed_out"] = True
        w.seg["cap"] = "awake ceiling" if caps.model_left_s is not None else "time"
        return True
    if caps.model_left_s is not None and model_time_s(w.events, w.start_size, time.time()) >= caps.model_left_s:
        w.seg["timed_out"] = True
        w.seg["cap"] = "time"
        return True
    return False


def _stalled_after_error(w: _SegmentPoll) -> bool:
    """opencode can hang after a stream error ("stream ended without finish_reason"): an error event
    followed by silence is treated as an endpoint interruption. Only events written during THIS segment
    count (a resumed session starts with the previous segment's error as the file's last line)."""
    ev, timing = w.events, w.timing
    size = ev.stat().st_size
    if size > w.start_size and time.time() - ev.stat().st_mtime > timing.stall_after_error_s:
        with open(ev, "rb") as fh:
            fh.seek(max(w.start_size, size - 3000))
            last = fh.read().decode(errors="replace").strip().splitlines()[-1:]
        # opencode 2.4's `retry` is an error too; its silence counts from when it sends the attempt again
        quiet = time.time() - max(ev.stat().st_mtime, last_retry_at(last[0]) if last else 0.0)
        if last and _errorish(last[0]) and quiet > stall_limit(last[0], timing):
            w.seg["stalled_after_error"] = True
            return True
    return False


def _background_wait_over(w: _SegmentPoll, steps_left: int | None) -> bool:
    """opencode 2.4 waited long enough for the turn's background jobs, or a turn that a job's result woke
    went past the steps left."""
    if w.bg.poll() >= w.timing.background_wait_s:
        w.seg["background_wait_stopped"] = True
        w.log(f"opencode waited {w.bg.waited():.0f}s for background jobs after the turn: stopping the segment")
        return True
    if w.bg.since is not None and steps_left is not None and w.bg.steps > steps_left:
        w.seg["background_wait_stopped"] = True
        w.log(f"a turn woken by a background job went past the {steps_left} steps left: stopping the segment")
        return True
    return False


def _stop_process(p: subprocess.Popen, stop: Callable[[], object] | None):
    if stop:
        stop()
    else:
        p.terminate()
    try:
        p.wait(timeout=60)
    except subprocess.TimeoutExpired:
        p.kill()
        p.wait()


def _segment_record(w: _SegmentPoll, exit_code: int | None) -> dict:
    """The ended segment's record: its exit, its clocks, and what its own events say about how it ended."""
    seg, timing, start_size = w.seg, w.timing, w.start_size
    end, m_end = time.time(), time.monotonic()
    jump = (end - w.wp) - (m_end - w.mp)        # a suspend that opencode's exit at wake-up left unseen
    if jump > timing.suspend_jump_s:
        w.suspended, w.suspended_from = w.suspended + jump, w.wp if w.suspended_from is None else w.suspended_from
    suspended = w.suspended
    seg.update({"exit": exit_code, "active_s": round(m_end - w.m0),
                "wall_s": round(end - w.w0), "suspended_s": round(suspended),
                "model_s": round(model_time_s(w.events, start_size, end)),
                # the step the stop interrupted, without the time the machine slept: the time cap counts it
                "open_step_s": round(max(0.0, open_step_s(w.events, start_size, end) - suspended), 1)})
    # A suspend can also surface only after the fact, as opencode aborting the session.
    with open(w.events, "rb") as fh:
        fh.seek(start_size)
        tail = fh.read().decode(errors="replace")[-5000:]   # this segment's events only
    if not seg["suspend_interrupted"] and "Session interrupted: inactivity" in tail:
        seg["suspend_interrupted"] = True
    if gateway_interrupted(seg, tail, preempt_pause=w.pause):
        seg["gateway_interrupted"] = True
    if w.pause:
        with open(w.events, "rb") as fh:
            fh.seek(start_size)
            data = fh.read()
        st = preempt_stats(data, end)
        if suspended:
            # the event times are the wall clock, and the suspend fell after the poll before it: the wait
            # since then may hold it, which is not awake time (taken as all of it, at most that wait)
            since = st["preempt_wait_s"] - preempt_stats(data, until_s=w.suspended_from)["preempt_wait_s"]
            st["preempt_wait_s"] = round(max(0.0, st["preempt_wait_s"] - min(suspended, since)), 1)
        seg.update(st, preempt_ended=ended_in_preempted_step(tail))
    return seg


# ----------------------------------------------------------------------------- statistics

def session_usage(path: Path) -> dict:
    """Sum per-message token usage from an opencode session export (as the endpoint reported it). Every
    message with token usage counts, a compaction's summary request too (its tokens are model work; so
    `assistant_messages` includes them); `compactions`, `compactions_failed` and `compactions_unfinished` count the
    compaction records (opencode 2.0 and 2.4 export each as a message of type `compaction`, status `completed`,
    `failed`, or `running` when the sandbox stopped during it), each only when there is one."""
    try:
        d = json.loads(path.read_text())
    except (json.JSONDecodeError, OSError):
        return {}
    tot = {"assistant_messages": 0, "prompt": 0, "completion": 0, "reasoning": 0,
           "cached_read": 0, "max_prompt": 0}
    for msg in d.get("messages", []):
        info = msg.get("info", msg)
        if info.get("type") == "compaction":
            k = {"completed": "compactions", "failed": "compactions_failed"}.get(info.get("status"), "compactions_unfinished")
            tot[k] = tot.get(k, 0) + 1
        tk = info.get("tokens")
        if not tk:
            continue
        tot["assistant_messages"] += 1
        tot["prompt"] += tk.get("input", 0)
        tot["completion"] += tk.get("output", 0)
        tot["reasoning"] += tk.get("reasoning", 0)
        cr = tk.get("cache", {}).get("read", 0)
        tot["cached_read"] += cr
        tot["max_prompt"] = max(tot["max_prompt"], tk.get("input", 0) + cr)
    return tot


def event_stats(path: Path) -> dict:
    """Steps, tool calls, tokens, errors and the shell commands that look like network use; opencode 2.4's
    retried attempts (`retries`) and waits for background jobs (`background_waits`)."""
    steps = tools = retries = bg_waits = 0
    tin = tout = treason = tcache = 0
    errors = []
    shell_cmds = []
    for line in path.read_text(errors="replace").splitlines():
        try:
            ev = json.loads(line)
        except json.JSONDecodeError:
            continue
        typ = ev.get("type")
        part = ev.get("part", {})
        if typ == "step_finish":
            steps += 1
            tk = part.get("tokens", {})
            tin += tk.get("input", 0)
            tout += tk.get("output", 0)
            treason += tk.get("reasoning", 0)
            tcache += tk.get("cache", {}).get("read", 0)
        elif typ == "tool_use":
            tools += 1
            inp = part.get("state", {}).get("input", {})
            if isinstance(inp, dict) and "command" in inp:
                shell_cmds.append(str(inp["command"]))
        elif typ == "error":
            errors.append(json.dumps(ev)[:500])
        elif typ == "retry":
            retries += 1
        elif typ == "background_wait":
            bg_waits += 1
    net = [c[:300] for c in shell_cmds if NET_RE.search(c)]
    return {"steps": steps, "tool_calls": tools, "tokens_in": tin, "tokens_out": tout,
            "tokens_reasoning": treason, "tokens_cache_read": tcache, "errors": errors[:20],
            "shell_commands": len(shell_cmds), "network_like_commands": net,
            **({"retries": retries} if retries else {}), **({"background_waits": bg_waits} if bg_waits else {})}


# ----------------------------------------------------------------------------- the session

@dataclass
class Session:
    """One task's session, as the project sets it up.

    Required: the paths and the two callables.
        command(message, session_id) -> argv   one segment: opencode in the sandbox, events on stdout
        prompt(steps, minutes) -> str          the first message
    `sandbox` (sandbox.container.Sandbox, or anything with the same methods) gives `command`, `before`,
    `stop`, `export` and `close` in one object; explicit callables win over it.

    Paths. `tree` and `home` are the model's (mounted into its container): the host reads and writes them
    only through safefs and hostgit. `raw` (evidence) and `state` (the tree's base snapshot, temporary
    copies) are host-only. Two sessions never share any of the four.
    """
    task_id: str
    tree: Path
    raw: Path
    home: Path
    state: Path
    prompt: Callable[[int, int], str]
    command: Callable[[str, str | None], list[str]] | None = None
    sandbox: object | None = None
    prompts: Prompts = field(default_factory=Prompts)
    timing: Timing = field(default_factory=Timing)
    provider: Provider = field(default_factory=Provider)
    model_options: dict | None = None
    first_edit_step: int | None = None            # None: no first-edit nudge
    first_edit_targets: list[str] = field(default_factory=list)
    first_edit_accept: Callable[[str], bool] = lambda path: True   # with no targets: which changes count
    # the first-edit watcher may fire more than once in round 1 (FirstEditWatch.again), also after a stop:
    # then a resumed round 1 gets a watcher although the nudge fired, and the watcher keeps its own state
    first_edit_again: bool = False
    loop_guard: bool = True
    before: Callable[[], object] | None = None   # remove a leftover container before a segment
    stop: Callable[[], object] | None = None     # stop the running one
    export: Callable[[str], str | None] | None = None     # session id -> the session export (JSON text)
    close: Callable[[], object] | None = None    # after the session (remove its network, volumes)
    collect: tuple[str, ...] = ()                 # files in `home` copied to `raw` at the end (safefs)
    meta: Callable[[], dict] | None = None        # the project's fields for run.json
    context: Callable[[str, str | None, str], tuple[int, str]] = gateway_context
    # base URL -> the URL in opencode's config, when something outside the model's container adds the key
    # (the bundled sandbox's forwarder): then the config holds no key path at all
    model_url: Callable[[str], str] | None = None
    usage: Callable[[Path], dict] = session_usage
    # extra headers on every model request (request_headers), e.g. the queue task it works for
    # (queue.task_headers: the gateway's account pages show it); run_task sets them from its Endpoint
    headers: dict | None = None
    segment: Callable[..., dict] | None = None    # override run_segment (tests)
    log: Callable[[str], None] | None = None
    # the project's own opencode settings, merged into the config of every segment (merge_config): a dict, or a
    # function of the segment's context window (e.g. `lambda ctx: opencode24_config(ctx)`); none: as before
    config_extra: dict | Callable[[int], dict] | None = None
    # () -> the opencode version in the sandbox ("2.4.2"), recorded in run.json (`opencode_version`); default:
    # the sandbox's opencode_version, if it has one; None or a failure: not recorded
    version: Callable[[], str | None] | None = None

    def __post_init__(self):
        sb = self.sandbox
        if sb is not None:
            self.command = self.command or sb.command
            self.before = self.before or sb.before
            self.stop = self.stop or sb.stop
            self.export = self.export or sb.export
            self.close = self.close or sb.close
            self.model_url = self.model_url or getattr(sb, "model_url", None)
            self.version = self.version or getattr(sb, "opencode_version", None)
        if self.command is None:
            raise ValueError("Session needs a command or a sandbox")

    @property
    def git(self) -> TreeGit:
        return TreeGit(self.tree, self.state / "git")

    def say(self, msg: str):
        (self.log or (lambda m: print(f"[{self.task_id}] {m}", flush=True)))(msg)

    def first_edit_watcher(self, events: Path, step: int) -> FirstEditWatch:
        git = self.git
        return FirstEditWatch(events, step, lambda: tree_changed(git, self.first_edit_targets, self.first_edit_accept),
                              self.first_edit_targets, self.timing.first_edit_grace)


def snapshot_base(tree: Path, state: Path) -> str:
    """Record the prepared tree as the base that checkpoints and the first-edit check compare with.
    Call it at the end of a project's prepare, before the model has run."""
    return TreeGit(tree, Path(state) / "git").init_base()


_HELD: dict[str, list] = {}           # evidence directory -> [owning thread, depth]
_HELD_LOCK = threading.Lock()


@contextmanager
def task_lock(raw: Path):
    """One owner per evidence directory at a time, across processes and threads. Re-entrant for the
    thread that holds it, so run_task can hold it from prepare to the end and run_session inside it."""
    key, me = str(Path(raw).resolve()), threading.get_ident()
    with _HELD_LOCK:
        held = _HELD.get(key)
        if held and held[0] != me:
            raise RuntimeError(f"another session is running in {raw}")
        if held:
            held[1] += 1
    if held:
        try:
            yield
        finally:
            with _HELD_LOCK:
                held[1] -= 1
        return
    raw.mkdir(parents=True, exist_ok=True)
    # the lock is on the evidence directory itself, not on a file in it: nothing that moves or archives
    # files in the directory (a retry's archive_try) can move the lock away from under its holder
    fd = os.open(raw, os.O_RDONLY | os.O_DIRECTORY | getattr(os, "O_CLOEXEC", 0))
    try:
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise RuntimeError(f"another session is running in {raw}") from None
        with _HELD_LOCK:
            _HELD[key] = [me, 1]
        try:
            yield
        finally:
            with _HELD_LOCK:
                _HELD.pop(key, None)
    finally:
        os.close(fd)


# what a resume or a follow-up reads from run.json; a record without one is from an older harness
RESUME_FIELDS = ("session", "segments", "step_cap", "wall_cap_min", "events_start")
FOLLOWUP_FIELDS = ("followup_round", "base_steps", "round_tools")


def _is_followup(prev: dict) -> bool:
    """A follow-up round's record: any of its fields, or a pending first message, says so (then all of
    its fields are needed, so a record missing `followup_round` is not taken for round 1)."""
    return any(k in prev for k in FOLLOWUP_FIELDS + ("pending_message",))


def _require(s: "Session", prev: dict, fields: tuple[str, ...]):
    missing = [k for k in fields if k not in prev]
    if missing:
        raise SystemExit(f"[{s.task_id}] run.json from an older harness (no {', '.join(missing)}): "
                         "start the task fresh")


def _ungzip_events(raw: Path):
    if (raw / "events.jsonl.gz").exists() and not (raw / "events.jsonl").exists():
        (raw / "events.jsonl").write_bytes(gzip.open(raw / "events.jsonl.gz").read())
        (raw / "events.jsonl.gz").unlink()


def _size(p: Path) -> int:
    return p.stat().st_size if p.exists() else 0


def run_session(s: Session, base_url: str, key_file: str | None, model: str, wall_min: int, steps: int,
                resume: bool = False, followup: str | None = None, retry: bool = False) -> dict:
    """Run (or continue) the session; returns run.json's content, which is also written to s.raw.
    `retry` (with resume): the round runs again after the endpoint's failures consumed it, with its caps
    counted afresh from here (once; the round engine decides when)."""
    with task_lock(s.raw):
        try:
            return _run_session(s, base_url, key_file, model, wall_min, steps, resume, followup, retry)
        finally:
            try:
                if s.close:
                    s.close()
            finally:
                n = evidence.redact_key(s.raw, key_file)
                if n:
                    s.say(f"SECURITY: the endpoint's key was in {n} evidence file(s); masked")


def _run_session(s: Session, base_url, key_file, model, wall_min, steps, resume, followup, retry=False) -> dict:
    if not s.home.is_dir():
        raise SystemExit(f"[{s.task_id}] not prepared")
    s.state.mkdir(parents=True, exist_ok=True)
    if s.before:
        # a container left by an earlier run (the harness stopped, its container did not) goes first: it
        # could still change the tree and HOME this run reads, edits and checkpoints, also when no segment
        # runs (a spent budget)
        s.before()
    r = _Run(s, base_url, key_file, model, wall_min, steps, resume, s.git)
    if followup:
        _begin_followup(r, followup)
    elif resume:
        _begin_resume(r, retry)
    else:
        _begin_fresh(r)
    _begin_segments(r)
    while True:
        plan = _plan_segment(r)
        if plan is None:                     # a cap is spent
            break
        seg = _run_planned(r, plan)
        if not _goes_on(r, seg):
            break
    return _finish(r)


@dataclass
class _Run:
    """One run_session call: what it was asked for, and the round's state as its steps change it."""
    s: Session
    base_url: str
    key_file: str | None
    model: str
    wall_min: int        # the round's caps: a resume takes them from the round's record
    steps: int
    resume: bool         # the session exists: a resume, or a follow-up once its round is on record
    git: TreeGit
    message: str = ""    # what the next segment tells the model
    segments: list[dict] = field(default_factory=list)
    sid: str | None = None
    base_steps: int = 0  # at this round's start (steps)
    base_tools: int = 0  # at this run's start (tool calls)
    round_tools: int = 0               # tool calls at this round's start (recorded, so a resume knows it)
    fu_round: int | None = None        # the follow-up round this run is (1, 2, ...), also when resuming one
    nudged: dict | None = None         # the first-edit nudge's record, kept from the first round to the last
    looped: dict | None = None         # this round's stuck-loop nudge (once per round; a follow-up has its own)
    told_on: bool = False              # this round's step-limit stop was answered once (step_continue)
    notice: dict = field(default_factory=dict)    # what clear_step_notice did at this round's start
    ev_start: int = 0                  # byte offset in events.jsonl where this round's events begin
    budget: dict | None = None         # a retry's own start: {"segment", "events_offset", "steps"} (the caps count from it)
    stopped: bool = False              # resuming after a stop of the worker (a partial run.json with a segment in it)
    # set when the segments begin (_begin_segments)
    resumes: int = 0                   # the resumes used so far
    ran_from: int = 0                  # the segments before this call: their marks are history, not this run's end
    spent: str | None = None           # the cap this call found spent before any further segment ("time", "awake ceiling")
    round_no: int = 1
    nudge: FirstEditWatch | None = None
    loop: LoopWatch | None = None
    prior_segs: list[dict] = field(default_factory=list)      # the earlier rounds' segments
    oc_version: str | None = None
    segment: Callable[..., dict] | None = None

    @property
    def raw(self) -> Path:
        return self.s.raw

    @property
    def home(self) -> Path:
        return self.s.home

    @property
    def events(self) -> Path:
        return self.s.raw / "events.jsonl"

    @property
    def T(self) -> Timing:
        return self.s.timing

    @property
    def steps_from(self) -> int:
        """The step count the round's step cap counts from: a retry's own start, else the round's."""
        return self.budget["steps"] if self.budget else self.base_steps

    def round_segments(self) -> list[dict]:
        """The segments this round's caps count (a copy, as they are now)."""
        return self.segments[self.budget["segment"] if self.budget else 0:]

    def step_reset(self, message: str) -> str:
        s = self.s
        return with_step_reset(message, self.events, self.steps, self.home, self.notice, s.prompts,
                               clear=lambda h: clear_step_notice(h, s.prompts, s.state))

    def checkpoint(self) -> bool:
        if checkpoint_diff(self.raw, self.git) < 0:
            self.s.say("checkpoint: no diff (no base snapshot, or git failed)")
            return False
        return True


@dataclass
class _SegmentPlan:
    """What the next segment may use (_plan_segment)."""
    left_steps: int
    left: float                # awake seconds
    model_left: float          # seconds of the model's own time
    round_segs: list[dict]     # the round's segments before it
    context: int
    context_source: str


@dataclass
class _Open:
    """The segment that is running, for its checkpoints (_tick)."""
    done: list[dict]           # the segments before it (a copy taken when it started)
    meta: dict                 # where its events begin and when it started
    step_segs: list[dict]      # what write_steps reads: every round's segments, this one included
    sid: str | None
    at: float = 0.0            # the last checkpoint (monotonic)


def _begin_followup(r: _Run, followup: str):
    """A review round: continue the finished session with the review message, under a fresh time/step
    budget. The round number comes from run.json itself (the last round's), so a stop between the
    files below and the round's first checkpoint repeats the same round, never skips one."""
    s, raw, events = r.s, r.raw, r.events
    prev = json.loads((raw / "run.json").read_text())
    if prev.get("partial") or not prev.get("finished_at"):
        raise SystemExit(f"[{s.task_id}] the last round has not finished; resume it first")
    _require(s, prev, RESUME_FIELDS + ("tool_calls", "steps") + (FOLLOWUP_FIELDS if _is_followup(prev) else ()))
    r.sid = prev["session"]
    r.nudged = prev.get("first_edit_nudge")
    r.fu_round = (prev.get("followup_round") or 0) + 1
    _atomic_write(raw / f"run.round{r.fu_round}.json", json.dumps(prev, indent=1))
    _ungzip_events(raw)
    st0 = event_stats(events)
    r.base_steps, r.base_tools = st0["steps"], st0["tool_calls"]
    r.round_tools = r.base_tools
    r.ev_start = _size(events)
    r.message = r.step_reset(followup)
    _atomic_write(raw / f"followup{r.fu_round}.md", r.message)
    # the new round is on record before anything runs: a stop from here on resumes this round, with
    # its own caps, and its first message is still to be sent (`pending_message`)
    write_partial_run(raw, {"task": s.task_id, "model": r.model, "base_url": r.base_url, "session": r.sid,
                            "wall_cap_min": r.wall_min, "step_cap": r.steps, "events_start": r.ev_start,
                            **({"first_edit_nudge": r.nudged} if r.nudged else {}),
                            "followup_round": r.fu_round, "base_steps": r.base_steps, "round_tools": r.round_tools,
                            "segments": [], "pending_message": r.message})
    r.resume = True


def _begin_resume(r: _Run, retry: bool):
    """Continue an interrupted run: its events, session and checkpointed tree are kept. A record without
    a field the resume needs is refused, never defaulted (fields that say something happened, a
    nudge, a retry, a pending message, are absent when it did not)."""
    s, raw, events = r.s, r.raw, r.events
    prev = json.loads((raw / "run.json").read_text())
    _require(s, prev, RESUME_FIELDS + (FOLLOWUP_FIELDS if _is_followup(prev) else ()))
    r.sid = prev["session"]
    r.nudged = prev.get("first_edit_nudge")
    r.looped = prev.get("loop_nudge")
    r.told_on = bool(prev.get("step_continue"))
    _ungzip_events(raw)
    # everything about the round comes from its record, not from this call: its caps, where it began
    r.segments = prev["segments"]
    r.stopped = bool(prev.get("partial") and r.segments)
    r.steps, r.wall_min = prev["step_cap"], prev["wall_cap_min"]
    if prev.get("step_notice"):
        r.notice.update(prev["step_notice"])
    if prev.get("followup_round"):
        # an interrupted follow-up round: its own budget, counted from its start
        r.fu_round = prev["followup_round"]
        r.base_steps = prev["base_steps"]
        r.ev_start = prev["events_start"]
        r.round_tools = prev["round_tools"]
    r.base_tools = event_stats(events)["tool_calls"]
    if prev.get("pending_message") and not r.segments:
        r.message = prev["pending_message"]        # the round never started: its own first message
    else:
        r.message = r.step_reset(
            s.prompts.resume_after(bool(r.segments and r.segments[-1].get("gateway_interrupted"))))
    r.budget = prev.get("retry_from")
    if retry:
        r.budget = {"segment": len(r.segments), "events_offset": _size(events),
                    "steps": event_stats(events)["steps"]}


def _begin_fresh(r: _Run):
    """A fresh start needs a freshly prepared tree: the base the project recorded (snapshot_base), or,
    when it recorded none, the tree as it is now."""
    s, raw, git = r.s, r.raw, r.git
    if git.has_base():
        try:
            dirty = bool(git.changed())
        except (subprocess.CalledProcessError, OSError):
            dirty = True
        if dirty:
            raise SystemExit(f"[{s.task_id}] the tree differs from its prepared base; prepare it again")
    else:
        git.init_base()
    r.message = s.prompt(r.steps, r.wall_min)
    _atomic_write(raw / "prompt.md", r.message)
    for f in ("events.jsonl", "opencode.stderr.log", stepmetrics.FILE):
        (raw / f).write_text("")
    (raw / "model.diff").unlink(missing_ok=True)


def _begin_segments(r: _Run):
    """Say what runs, and set up what every segment of this call uses: the count of resumes, the nudges'
    watchers, the earlier rounds' segments, the opencode version, the function that runs a segment."""
    s, T, events = r.s, r.T, r.events
    s.say(f"run: {r.model} via {r.base_url}, cap {r.wall_min} min of model time (at most "
          f"{T.awake_ceiling * r.wall_min} min awake) / {r.steps} steps"
          + (f" (resuming session {r.sid})" if r.resume else ""))
    # the resumes used so far: after a stop of the worker, also the one this call makes (the next segment,
    # which run.json's `resumed` counts too)
    r.resumes = interruptions(r.segments + [{}] if r.stopped else r.segments) if r.resume else 0
    r.ran_from = len(r.segments)
    r.round_no = (r.fu_round or 0) + 1
    fired = bool((r.nudged or {}).get("fired"))
    nudge_at = s.first_edit_step if r.fu_round is None and (not fired or s.first_edit_again) else None
    if nudge_at and nudge_at < r.steps:        # else the step cap comes first
        r.nudge = s.first_edit_watcher(events, nudge_at)
        if not fired:
            r.nudged = {"step": nudge_at, "fired": False}
    if s.loop_guard and not r.looped:
        r.loop = LoopWatch(events, _size(events), grace=T.loop_grace)
    r.prior_segs = step_segments([], r.round_no, r.raw)
    if s.version:
        try:
            r.oc_version = s.version()
        except Exception as e:  # noqa: BLE001  (provenance only: never stops the run)
            s.say(f"opencode version unknown: {type(e).__name__}: {e}")
    r.segment = s.segment or (lambda cmd, raw_, left, **kw: run_segment(
        cmd, raw_, left, timing=T, before=s.before, stop=s.stop, log=s.say, **kw))


def _plan_segment(r: _Run) -> _SegmentPlan | None:
    """What the next segment may use, with opencode's config written for it; None when the round's step
    cap, its time or its awake ceiling (then `r.spent` names it) is spent."""
    s, T = r.s, r.T
    used_steps = event_stats(r.events)["steps"] - r.steps_from
    left_steps = r.steps - used_steps
    if left_steps <= 0:                  # the step cap is spent: no further step, whatever the stops
        return None
    ctx, ctx_src = s.context(r.base_url, r.key_file, r.model)
    inner_url, inner_key = (s.model_url(r.base_url), None) if s.model_url else (r.base_url, r.key_file)
    extra = s.config_extra(ctx) if callable(s.config_extra) else s.config_extra
    safefs.write_text(r.home, CONFIG, json.dumps(
        opencode_config(inner_url, inner_key, r.model, left_steps, s.model_options, ctx, s.provider, s.headers,
                        extra=extra or None),
        indent=1))
    round_segs = r.round_segments()     # what this round's caps count
    active_used = sum(s_.get("active_s", 0) - s_.get("preempt_wait_s", 0)    # a preemption's wait: a pause
                      for s_ in round_segs)
    model_left = r.wall_min * 60 - model_used_s(r.events, r.budget["events_offset"] if r.budget else r.ev_start,
                                                r.segments)
    left = T.awake_ceiling * r.wall_min * 60 - active_used
    if left <= 0 or model_left <= 0:
        r.spent = "time" if model_left <= 0 else "awake ceiling"
        return None
    return _SegmentPlan(left_steps, left, model_left, round_segs, ctx, ctx_src)


def _run_planned(r: _Run, plan: _SegmentPlan) -> dict:
    """Run one segment with the message that is due, checkpointing as it runs; its record joins
    `r.segments`, and the session's id is read from its events when there is none yet."""
    s, T, raw, events = r.s, r.T, r.raw, r.events
    # where this segment's events begin and when it started: run.json keeps both, so the per-step
    # metrics of a resumed session know each segment's start (stepmetrics)
    seg_meta = {"events_offset": _size(events), "started_at": round(time.time(), 3),
                "context": plan.context, "context_source": plan.context_source}
    cur = _Open(list(r.segments), seg_meta, r.prior_segs + step_segments(r.segments + [seg_meta], r.round_no),
                r.sid)

    def tick(seg_active_s: float):
        _tick(r, cur, seg_active_s)

    seg = r.segment(s.command(r.message, r.sid), raw, plan.left, on_tick=tick, model_left_s=plan.model_left,
                    steps_left=plan.left_steps,
                    **({"nudge": r.nudge} if r.nudge else {}), **({"loop": r.loop} if r.loop else {}),
                    **({"preempt_wait_left_s": T.preempt_wait_cap_s - preempt_waited(plan.round_segs)[0]}
                       if T.preempt_wait_cap_s > 0 else {}))
    seg.update(seg_meta)
    r.segments.append(seg)
    write_steps(raw, s.task_id, cur.step_segs, read_lockwait(r.home), s.say)
    if r.sid is None:
        m = re.search(r"\"sessionID\":\"(ses_[A-Za-z0-9]+)\"", events.read_text())
        r.sid = m.group(1) if m else None
    return seg


def _tick(r: _Run, cur: _Open, seg_active_s: float):
    """A poll of the running segment: each step as it ends goes to steps.jsonl; run.json (partial) as soon
    as the session has an id, then every checkpoint_s, with the diff."""
    s, T, raw, events = r.s, r.T, r.raw, r.events
    write_steps(raw, s.task_id, cur.step_segs, read_lockwait(r.home), s.say)    # each step as it ends
    try:
        if cur.sid is None:
            m = re.search(r"\"sessionID\":\"(ses_[A-Za-z0-9]+)\"", events.read_text())
            if not m:
                return
            cur.sid = m.group(1)
        elif time.monotonic() - cur.at < T.checkpoint_s:
            return
        cur.at = time.monotonic()
        write_partial_run(raw, {
            "task": s.task_id, "model": r.model, "base_url": r.base_url, "session": cur.sid,
            "wall_cap_min": r.wall_min, "step_cap": r.steps, "events_start": r.ev_start,
            **({"first_edit_nudge": r.nudged} if r.nudged else {}),
            **({"loop_nudge": r.looped} if r.looped else {}), **({"step_continue": True} if r.told_on else {}),
            **({"followup_round": r.fu_round, "base_steps": r.base_steps, "round_tools": r.round_tools}
               if r.fu_round else {}),
            **({"step_notice": r.notice} if r.notice else {}),
            **({"retry_from": r.budget} if r.budget else {}),
            "segments": cur.done + [{"exit": None, "timed_out": False, "suspend_interrupted": True,
                                     "active_s": round(seg_active_s), "wall_s": round(seg_active_s),
                                     "suspended_s": 0, "in_progress": True,
                                     # if the run dies here, a resume still counts the open step
                                     "open_step_s": round(open_step_s(events, cur.meta["events_offset"],
                                                                      time.time()), 1),
                                     # and the preemption waits so far (preempt_waited, active_used)
                                     **(preempt_stats(events.read_bytes()[cur.meta["events_offset"]:],
                                                      time.time()) if T.preempt_wait_cap_s > 0 else {}),
                                     **cur.meta}]})
        r.checkpoint()
    except OSError as e:    # a checkpoint never stops the run
        s.say(f"checkpoint failed: {e}")


def _goes_on(r: _Run, seg: dict) -> bool:
    """After a segment: True when the session goes on (`r.message` is what it is told next, after any
    wait), False when it ends here."""
    s, T, sid = r.s, r.T, r.sid
    if seg.get("first_edit_nudge") and sid:
        _first_edit_nudged(r)
        return True
    if seg.get("loop_nudge") and sid:
        r.looped = r.loop.record()
        s.say(f"`{r.loop.signature}` repeated at step {r.loop.steps}: loop nudge")
        r.message = s.prompts.loop.format(signature=r.loop.signature, count=r.loop.repeats)
        r.loop = None
        return True
    left_now = r.steps - (event_stats(r.events)["steps"] - r.steps_from)  # as _plan_segment's left_steps
    if (r.fu_round and sid and not r.told_on and left_now > 1 and not seg["timed_out"] and seg.get("exit") == 0
            and stopped_on_step_limit(r.events, r.ev_start)):
        r.told_on, seg["step_continue"] = True, True
        s.say(f"the follow-up stopped on the step limit with {left_now} steps left: told to go on")
        r.message = s.prompts.step_continue.format(left=left_now)
        return True
    if seg.get("background_wait_stopped") and not seg.get("gateway_interrupted"):
        return False                     # the turn had ended: opencode only waited for its background jobs
    if T.preempt_wait_cap_s > 0 and seg.get("preempt_wait_exhausted"):
        s.say("ending the session for the task to be given back")
        return False
    if (T.preempt_wait_cap_s > 0 and seg.get("gateway_interrupted") and seg.get("preempt_ended")
            and not seg["timed_out"] and sid):
        return _preempt_pause(r, seg)
    if ((seg["suspend_interrupted"] or seg.get("gateway_interrupted")) and not seg["timed_out"]
            and sid and r.resumes < T.max_resumes):
        _resume_interrupted(r, seg)
        return True
    return False


def _first_edit_nudged(r: _Run):
    """The watcher stopped the segment: the nudge goes on record and is the next message."""
    s, nudge = r.s, r.nudge
    if not (r.nudged or {}).get("fired"):
        r.nudged = {"step": nudge.step, "fired": True, "at_step": nudge.steps,
                    "between_steps": nudge.last == b"step_finish",
                    "model_s": round(model_used_s(r.events, r.ev_start, r.segments)), "targets": nudge.targets}
        s.say(f"no target file changed by step {nudge.steps}: first-edit nudge")
    else:                            # the watcher's later nudge (FirstEditWatch.again)
        r.nudged = {**r.nudged, "again": [*r.nudged.get("again", []), nudge.steps]}
        s.say(f"round-1 nudge again at step {nudge.steps}")
    r.message = s.prompts.first_edit
    r.nudge = nudge if s.first_edit_again and nudge.again() else None


def _preempt_pause(r: _Run, seg: dict) -> bool:
    """A preemption is a pause: wait and go on, bounded by the wait cap, not by max_resumes. False when
    the wait cap is spent."""
    s, T = r.s, r.T
    waited, pauses = preempt_waited(r.round_segments())
    backoff = min(T.preempt_backoff_max_s, T.preempt_backoff_s * 2 ** pauses)
    if waited + backoff > T.preempt_wait_cap_s:
        seg["preempt_wait_exhausted"] = True
        s.say(f"preempted again after {waited / 60:.0f} min of waiting: the wait cap is spent; ending "
              "the session for the task to be given back")
        return False
    s.say(f"preempted ({seg['preempted']} in the segment): resuming the session in {backoff:.0f}s")
    seg["preempt_pause_s"] = backoff        # the next segment's first checkpoint records it
    time.sleep(backoff)
    r.message = s.prompts.resume_after(True)
    return True


def _resume_interrupted(r: _Run, seg: dict):
    """A suspend or an endpoint error, with resumes left: one more is used, after its wait."""
    s, T = r.s, r.T
    r.resumes += 1
    if seg.get("gateway_interrupted"):
        r.message = s.prompts.resume_after(True)
        wait = T.gateway_backoff_s * r.resumes
        s.say(f"gateway error; resuming the session in {wait:.0f}s")
        time.sleep(wait)
    else:
        r.message = s.prompts.resume
        time.sleep(T.wake_wait_s)   # let the network come back after wake-up


def _finish(r: _Run) -> dict:
    """The final checkpoint, the session export, the collected files and run.json; returns its content."""
    s, raw = r.s, r.raw
    # the tree as the session left it: model.diff matches what a check reads. If that fails, an earlier
    # checkpoint's model.diff would pass for the final tree: it is removed, and run.json says so.
    final_diff = r.checkpoint()
    if not final_diff:
        (raw / "model.diff").unlink(missing_ok=True)
        s.say("final checkpoint failed: model.diff removed (it showed an earlier tree)")
    # export the session (all messages, per-message token usage as reported by the endpoint)
    usage: dict = {}
    if r.sid and s.export:
        text = s.export(r.sid)
        if text is not None:
            _atomic_write(raw / "session.json", text)
            usage = s.usage(raw / "session.json")
    for name in s.collect:
        safefs.copy_out(r.home, name, raw / Path(name).name)
    lock_wait = sum(max(0, b_ - a_) for a_, b_ in read_lockwait(r.home))
    active = sum(s_.get("active_s", 0) for s_ in r.segments)
    run_meta = _run_record(r, final_diff, lock_wait, active)
    run_meta.update(event_stats(r.events))
    # tool calls made in this run (since this call started); and for a follow-up round, in the whole round
    # (from its recorded start, across stops and resumes): none at all is a tooling problem to fix before
    # judging the model
    run_meta["new_tool_calls"] = run_meta["tool_calls"] - r.base_tools
    if r.fu_round:
        _followup_counts(r, run_meta)
    run_meta["session_usage"] = usage
    _atomic_write(raw / "run.json", json.dumps(run_meta, indent=1))
    s.say(f"run done: {active / 60:.1f} min awake ({run_meta['suspended_s'] / 60:.0f} min "
          f"suspended, {run_meta['resumed']} resumes), steps {run_meta['steps']}, tokens in/out "
          f"{run_meta['tokens_in']}/{run_meta['tokens_out']}, timeout={run_meta['timed_out']}")
    return run_meta


def _run_record(r: _Run, final_diff: bool, lock_wait: int, active: float) -> dict:
    """run.json's fields from the session's own state, in the order they are written (_finish adds the
    events' counts, a follow-up round's counts and the session's usage)."""
    s, T, segments, budget = r.s, r.T, r.segments, r.budget
    return {"task": s.task_id, "model": r.model, "base_url": r.base_url, "model_options": s.model_options,
            **(s.meta() if s.meta else {}),
            "active_s": round(active), "wall_s": round(sum(s_.get("wall_s", 0) for s_ in segments)),
            "suspended_s": round(sum(s_.get("suspended_s", 0) for s_ in segments)),
            "resumed": interruptions(segments), "segments": segments,
            "timed_out": any(s_.get("timed_out") for s_ in segments) or r.spent is not None,
            # which cap ended it: "time" (the model's own time reached wall_cap_min) or
            # "awake ceiling" (awake_ceiling x wall_cap_min awake); the step cap shows in `steps`
            "cap": next((s_.get("cap", "time") for s_ in segments if s_.get("timed_out")), r.spent),
            "model_s": round(model_used_s(r.events, r.ev_start, segments)),
            "events_start": r.ev_start, "awake_ceiling_min": T.awake_ceiling * r.wall_min,
            "exit": segments[-1].get("exit") if segments else None, "session": r.sid,
            "wall_cap_min": r.wall_min, "step_cap": r.steps, "lock_wait_s": lock_wait,
            "first_edit_nudge": r.nudged, "loop_nudge": r.looped, "step_continue": r.told_on,
            **({"model_diff_failed": True} if not final_diff else {}),
            **({"step_notice": r.notice} if r.notice else {}),
            **({"opencode_version": r.oc_version} if r.oc_version else {}),
            # the session ended on that stop (a segment of this call; one resumed after it does not count)
            **({"background_wait_stopped": True} if len(segments) > r.ran_from
               and segments[-1].get("background_wait_stopped") else {}),
            **({"retry_from": budget} if budget else {}),
            **({"preempted": sum(s_.get("preempted", 0) for s_ in segments),
                "preempt_wait_s": round(sum(s_.get("preempt_wait_s", 0) + s_.get("preempt_pause_s", 0)
                                            for s_ in segments), 1),
                # only a segment of this call spends the wait: a resume that ran none (its round's step,
                # time or awake budget spent) ends as that budget says, and is checked
                "preempt_wait_exhausted": bool(len(segments) > r.ran_from
                                               and segments[-1].get("preempt_wait_exhausted"))}
               if T.preempt_wait_cap_s > 0 else {}),
            "finished_at": time.strftime("%Y-%m-%dT%H:%M:%S%z")}


def _followup_counts(r: _Run, run_meta: dict):
    """A follow-up round's own counts in run.json."""
    run_meta["followup_round"] = r.fu_round
    run_meta["base_steps"] = r.base_steps
    # a retried round is scored on its own attempt: the failed attempt's steps are not the retry's
    # (`round_steps_all` keeps the whole round's)
    run_meta["round_steps"] = run_meta["steps"] - r.steps_from
    if r.budget:
        run_meta["round_steps_all"] = run_meta["steps"] - r.base_steps
    run_meta["round_tools"] = r.round_tools
    run_meta["round_tool_calls"] = run_meta["tool_calls"] - r.round_tools
    run_meta["followup_no_tool_calls"] = run_meta["round_tool_calls"] == 0
    if run_meta["followup_no_tool_calls"]:
        r.s.say("TOOLING: the follow-up made no tool call; do not count it against the model")
