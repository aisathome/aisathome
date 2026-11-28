# SPDX-License-Identifier: Apache-2.0
"""opencode 2.4 on the session loop's path, with events and database rows in 2.4.2's shapes (checked against
opencode 2.4.2's `run --format json`, its session export and its database, 2026-11-28): a retried attempt (a
`retry` event, no new step_start), the exit code after recovered steps, the wait for background jobs after the
turn, the step-limit notice in `session_part`, compaction records, and the 2.4 settings. Each case also pins that
opencode 2.0's shapes behave as before."""
from __future__ import annotations

import json
import sqlite3
import sys
import tempfile
import unittest
from pathlib import Path

from aisathome_harness import loop, stepmetrics

from .test_loop_characterisation import play, step, talk

SID = "ses_abc"
PRE = loop.PREEMPTED + ": chat and agent requests go first and the nodes are busy with them; try again shortly"
BUSY = {"type": "provider.internal", "message": "server busy", "status": 503}


def line(kind: str, ts: int, **kw) -> str:
    return json.dumps({"type": kind, "timestamp": ts, "sessionID": SID, **kw}, separators=(",", ":")) + "\n"


def retry(ts: int, wait_ms: int = 1000, error: dict | None = None, mid: str = "msg_1") -> str:
    return line("retry", ts, messageID=mid, attempt=2, nextRetryAt=ts + wait_ms, error=error or BUSY)


def tool_at(ts: int, start: int) -> str:
    return line("tool_use", ts, part={"type": "tool", "tool": "shell", "messageID": "msg_1",
                                      "state": {"status": "completed", "input": {"command": "ls"}, "output": "",
                                                "time": {"start": start, "end": ts}}})


def text_at(ts: int, start: int, text: str = "ok") -> str:
    return line("text", ts, part={"type": "text", "text": text, "messageID": "msg_1", "time": {"start": start, "end": ts}})


def start(ts: int) -> str:
    return line("step_start", ts, part={"type": "step-start", "messageID": "msg_1"})


def finish(ts: int) -> str:
    return line("step_finish", ts, part={"type": "step-finish", "messageID": "msg_1", "reason": "tool-calls",
                                         "tokens": {"input": 10, "output": 2, "reasoning": 0, "cache": {"read": 5, "write": 0}}})


class Tmp(unittest.TestCase):
    def setUp(self):
        self.d = tempfile.TemporaryDirectory()
        self.root = Path(self.d.name)
        self.ev = self.root / "events.jsonl"

    def tearDown(self):
        self.d.cleanup()


class ModelTime(Tmp):
    def test_a_retried_step_counts_from_the_retried_attempts_first_output(self):
        """2.4.2: step_start, retry (503), then the retried attempt's tool call and step_finish, all one step."""
        self.ev.write_text(start(0) + retry(500, 30_000) + tool_at(40_000, 38_000) + finish(41_000))
        self.assertAlmostEqual(loop.model_time_s(self.ev), 41 - 38)

    def test_open_after_a_retry_it_counts_only_once_output_came(self):
        self.ev.write_text(start(0) + retry(500, 30_000))
        self.assertAlmostEqual(loop.model_time_s(self.ev, now=100), 0)
        self.assertAlmostEqual(loop.open_step_s(self.ev, now=100), 0)
        with open(self.ev, "a") as f:
            f.write(text_at(60_000, 55_000))
        self.assertAlmostEqual(loop.model_time_s(self.ev, now=70), 70 - 55)

    def test_a_retried_step_with_no_output_counts_nothing(self):
        self.ev.write_text(start(0) + line("step_finish", 2000) + start(3000) + retry(3500) + finish(9000))
        self.assertAlmostEqual(loop.model_time_s(self.ev), 2)

    def test_an_output_never_reopens_before_the_retry(self):
        self.ev.write_text(start(0) + retry(10_000) + text_at(20_000, 5_000) + finish(21_000))
        self.assertAlmostEqual(loop.model_time_s(self.ev), 11)

    def test_two_point_zero_unchanged(self):
        """2.0.28: the failed attempt's error event, then a new step_start for the retried attempt."""
        self.ev.write_text(start(0) + line("error", 500, error=BUSY) + start(30_000) + tool_at(31_000, 30_500)
                           + finish(32_000))
        self.assertAlmostEqual(loop.model_time_s(self.ev), 2)


class Preemption(Tmp):
    def test_a_retried_preemption_is_counted_and_its_wait_ends_at_the_output(self):
        data = (start(0) + text_at(2_000, 1_500, "Working ") + retry(2_000, 1_000, {"message": PRE, "status": 200})
                + text_at(20_000, 12_000) + finish(20_100)).encode()
        self.assertEqual(loop.preempt_stats(data), {"preempted": 1, "preempt_wait_s": 10.0})
        self.assertEqual(loop.preempt_stats(data[:data.index(b'{"type":"text","timestamp":20000')], end_s=7),
                         {"preempted": 1, "preempt_wait_s": 5.0})

    def test_two_point_zero_unchanged(self):
        data = (start(0) + line("error", 2_000, error={"message": PRE}) + start(12_000) + finish(13_000)).encode()
        self.assertEqual(loop.preempt_stats(data), {"preempted": 1, "preempt_wait_s": 10.0})

    def test_ended_in_a_preempted_retry(self):
        tail = start(0) + retry(1_000, error={"message": PRE})
        self.assertTrue(loop.ended_in_preempted_step(tail))
        self.assertFalse(loop.ended_in_preempted_step(tail + finish(9_000)))


class Exits(unittest.TestCase):
    def seg(self, **kw):
        return {"suspend_interrupted": False, "timed_out": False, "exit": 1, **kw}

    def test_recovered_retries_exit_0_and_are_not_resumed(self):
        tail = start(0) + retry(500) + tool_at(5_000, 4_000) + finish(5_100)
        self.assertTrue(loop.recovered_after_error(tail))
        self.assertFalse(loop.gateway_interrupted(self.seg(exit=0), tail))
        self.assertFalse(loop.gateway_interrupted(self.seg(exit=1), tail))   # opencode went on

    def test_retries_spent_end_with_an_error_and_are_resumed(self):
        """2.4.2 against an endpoint that stays busy: ten retries, then an error event and exit 1."""
        tail = start(0) + "".join(retry(1000 * i) for i in range(1, 11)) + line("error", 84_000, error=BUSY)
        self.assertFalse(loop.recovered_after_error(tail))
        self.assertTrue(loop.gateway_interrupted(self.seg(), tail))

    def test_a_later_error_that_is_not_the_endpoints_is_not_resumed(self):
        err = line("error", 9_000, error={"type": "compaction.failed",
                                          "message": "Compaction summary did not match the required template"})
        tail = start(0) + retry(500) + tool_at(5_000, 4_000) + finish(5_100) + err
        self.assertFalse(loop.gateway_interrupted(self.seg(), tail))
        # opencode 2.0's events as before: any endpoint error in the segment
        old = start(0) + line("error", 500, error=BUSY) + start(4_000) + finish(5_100) + err
        self.assertTrue(loop.gateway_interrupted(self.seg(), old))

    def test_a_stall_after_a_retry_is_an_endpoint_interruption(self):
        tail = start(0) + retry(500)
        self.assertTrue(loop.gateway_interrupted(self.seg(exit=137, stalled_after_error=True), tail))
        self.assertAlmostEqual(loop.last_retry_at(retry(500, 4_500).strip()), 5.0)
        self.assertEqual(loop.last_retry_at(start(0).strip()), 0.0)

    def test_a_retried_attempt_streams_without_events_so_its_stall_limit_is_longer(self):
        t = loop.Timing()
        self.assertEqual(loop.stall_limit(retry(0).strip(), t), t.stall_after_retry_s)
        self.assertEqual(loop.stall_limit(line("error", 0, error=BUSY).strip(), t), t.stall_after_error_s)
        self.assertGreater(t.stall_after_retry_s, t.stall_after_preempt_s)

    def test_a_turn_that_failed_while_a_job_ran_is_resumed_after_the_wait_is_stopped(self):
        """2.4 writes a failed turn's error only once its background jobs end; stopped before that, the retries
        that failed it are the endpoint error. A turn that recovered after its retry is not resumed."""
        bg = line("background_wait", 90_000, jobs=[])
        failed = start(0) + "".join(retry(1000 * i) for i in range(1, 11)) + bg
        self.assertTrue(loop.gateway_interrupted(self.seg(exit=137, background_wait_stopped=True), failed))
        ok = start(0) + retry(500) + tool_at(5_000, 4_000) + finish(5_100) + bg
        self.assertFalse(loop.gateway_interrupted(self.seg(exit=137, background_wait_stopped=True), ok))
        self.assertFalse(loop.gateway_interrupted(self.seg(exit=137, background_wait_stopped=True), start(0) + finish(1) + bg))


class Segment(Tmp):
    def run_script(self, lines: str, **timing):
        script = f"import sys,time; sys.stdout.write({lines!r}); sys.stdout.flush(); time.sleep(30)"
        return loop.run_segment([sys.executable, "-c", script], self.root, 60,
                                timing=loop.Timing(poll_s=0.05, **timing))

    def test_the_wait_for_background_jobs_is_stopped(self):
        now = int(loop.time.time() * 1000)
        jobs = [{"id": "sh_1", "kind": "shell", "title": "sleep 600"}]
        s = self.run_script(start(now) + finish(now + 1000) + line("background_wait", now + 1100, jobs=jobs))
        self.assertTrue(s.get("background_wait_stopped"))
        self.assertFalse(s.get("gateway_interrupted") or s["timed_out"])
        self.assertLess(s["active_s"], 10)

    def test_the_wait_counts_from_its_first_event_through_a_wake(self):
        """A job's result wakes a turn that may start another job, and opencode writes the event again only when
        the number of jobs changes: the limit goes on from the first event."""
        now = int(loop.time.time() * 1000)
        w = loop.BackgroundWait(self.ev)
        self.assertEqual(w.poll(), -1)
        self.ev.write_text(finish(now - 60_000) + line("background_wait", now - 60_000, jobs=[]))
        self.assertGreaterEqual(w.poll(), 59)
        with open(self.ev, "a") as f:
            f.write(start(now - 5000) + finish(now - 4000))
        self.assertGreaterEqual(w.poll(), 59)
        self.assertEqual(w.steps, 2)

    def test_a_woken_turn_past_the_steps_left_is_stopped(self):
        now = int(loop.time.time() * 1000)
        lines = (start(now) + finish(now + 1) + line("background_wait", now + 2, jobs=[])
                 + (start(now + 3) + finish(now + 4)) * 3)
        script = f"import sys,time; sys.stdout.write({lines!r}); sys.stdout.flush(); time.sleep(30)"
        s = loop.run_segment([sys.executable, "-c", script], self.root, 60, steps_left=2,
                             timing=loop.Timing(poll_s=0.05, background_wait_s=600))
        self.assertTrue(s.get("background_wait_stopped"))
        self.assertLess(s["active_s"], 10)

    def test_silence_after_a_retry_is_a_stall(self):
        now = int(loop.time.time() * 1000)
        s = self.run_script(start(now) + retry(now, 0), stall_after_error_s=0.3, stall_after_retry_s=0.3)
        self.assertTrue(s.get("stalled_after_error"))
        self.assertTrue(s.get("gateway_interrupted"))

    def test_silence_before_the_retry_is_sent_is_not(self):
        now = int(loop.time.time() * 1000)
        script = (f"import sys,time; sys.stdout.write({start(now) + retry(now, 2_000)!r}); sys.stdout.flush(); "
                  f"time.sleep(1.2); sys.stdout.write({tool_at(now + 1500, now + 1400) + finish(now + 1600)!r})")
        s = loop.run_segment([sys.executable, "-c", script], self.root, 60,
                             timing=loop.Timing(poll_s=0.05, stall_after_error_s=0.3, stall_after_retry_s=0.3))
        self.assertFalse(s.get("stalled_after_error"))
        self.assertEqual(s["exit"], 0)


class StepNotice(Tmp):
    """2.4.2's tables (their DDL as 2.4.2 creates them): the assistant message row holds no content; its text
    part, the notice, is a session_part row."""
    NOTICE = "CRITICAL - " + loop.MAX_STEPS_MARK + "\n\nThe maximum number of steps allowed for this task has been reached."
    DDL = ["""CREATE TABLE `session_message` (`id` text PRIMARY KEY, `session_id` text NOT NULL, `type` text NOT NULL,
              `seq` integer NOT NULL, `time_created` integer NOT NULL, `time_updated` integer NOT NULL,
              `data` text NOT NULL)""",
           """CREATE TABLE `session_part` (`message_id` text NOT NULL, `session_id` text NOT NULL,
              `ordinal` integer NOT NULL, `type` text NOT NULL, `call_id` text, `time_created` integer NOT NULL,
              `time_updated` integer NOT NULL, `data` text NOT NULL,
              CONSTRAINT `session_part_pk` PRIMARY KEY(`message_id`, `ordinal`))"""]

    def db(self) -> Path:
        home = self.root / "home"
        p = home / loop.DB
        p.parent.mkdir(parents=True)
        con = sqlite3.connect(p)
        for ddl in self.DDL:
            con.execute(ddl)
        msgs = [("msg_u", "user", {"text": "go", "files": []}),
                ("msg_a1", "assistant", {"content": [], "finish": "tool-calls"}),
                ("msg_a2", "assistant", {"content": [], "finish": "stop"}),
                ("msg_u2", "user", {"text": self.NOTICE, "files": []})]
        for i, (mid, typ, data) in enumerate(msgs):
            con.execute("INSERT INTO session_message VALUES (?, 's', ?, ?, 0, 0, ?)", (mid, typ, i, json.dumps(data)))
        parts = [("msg_a1", 0, "tool", {"type": "tool", "id": "call_0", "name": "shell"}),
                 ("msg_a2", 0, "text", {"type": "text", "text": self.NOTICE + "\n\nSummary: I ran echo."}),
                 ("msg_u2", 0, "text", {"type": "text", "text": self.NOTICE})]     # not an assistant's: left alone
        for mid, o, typ, data in parts:
            con.execute("INSERT INTO session_part VALUES (?, 's', ?, ?, NULL, 0, 0, ?)", (mid, o, typ, json.dumps(data)))
        con.commit()
        con.close()
        return home

    def test_the_notice_in_a_part_row_is_replaced(self):
        home = self.db()
        self.assertEqual(loop.clear_step_notice(home, work=self.root / "w"), {"replaced": 1, "gone": 0, "left": 0})
        self.assertEqual(loop.clear_step_notice(home, work=self.root / "w"), {"replaced": 0, "gone": 1, "left": 0})
        con = sqlite3.connect(home / loop.DB)
        rows = dict(((m, o), json.loads(d)["text"]) for m, o, d in
                    con.execute("SELECT message_id, ordinal, data FROM session_part WHERE type = 'text'"))
        self.assertEqual(rows[("msg_a2", 0)], loop.Prompts().step_notice_gone)
        self.assertEqual(rows[("msg_u2", 0)], self.NOTICE)

    def test_the_note_then_says_the_notice_is_gone(self):
        home = self.db()
        self.ev.write_text(text_at(1, 0, self.NOTICE))
        report = {}
        m = loop.with_step_reset("go on", self.ev, 30, home, report)
        self.assertEqual(report, {"replaced": 1, "gone": 0, "left": 0})
        self.assertNotIn("CRITICAL", m)


class Stats(Tmp):
    def test_retries_and_background_waits(self):
        self.ev.write_text(start(0) + retry(500) + tool_at(5_000, 4_000) + finish(5_100)
                           + line("background_wait", 6_000, jobs=[]))
        st = loop.event_stats(self.ev)
        self.assertEqual((st["steps"], st["retries"], st["background_waits"], st["errors"]), (1, 1, 1, []))
        self.ev.write_text(start(0) + finish(1000))
        self.assertNotIn("retries", loop.event_stats(self.ev))

    def test_step_rows_of_a_retried_step(self):
        self.ev.write_text(start(0) + retry(500, 30_000) + tool_at(40_000, 38_000) + finish(41_000))
        (r,) = stepmetrics.step_rows(stepmetrics.read_events(self.ev), [{"offset": 0, "t0": -1, "resumed": False,
                                                                          "round": 1}])
        self.assertEqual((r["retries"], r["errors"]), (1, 1))
        self.assertAlmostEqual(r["first_chunk"], 38)
        self.assertAlmostEqual(r["model_s"], 3)
        self.assertAlmostEqual(r["wait_s"], 39)

    def test_a_retry_after_output_starts_a_new_message_and_counts_once(self):
        """2.4.2 after a preemption mid-stream: the partial text, a retry, then a new message's step_start."""
        self.ev.write_text(start(0) + text_at(2_000, 1_500, "Working ") + retry(2_000, 1_000, {"message": PRE})
                           + line("step_start", 8_000, part={"type": "step-start", "messageID": "msg_2"})
                           + line("step_finish", 9_000, part={"type": "step-finish", "messageID": "msg_2", "tokens": {}}))
        (r,) = stepmetrics.step_rows(stepmetrics.read_events(self.ev))
        self.assertEqual((r["retries"], r["errors"], r["preempted"]), (1, 1, True))
        self.assertAlmostEqual(r["model_s"], 1)
        self.assertAlmostEqual(loop.model_time_s(self.ev), 1)

    def test_compactions_in_the_export(self):
        """2.0.28 and 2.4.2 both export a compaction as a message of type `compaction`, with its summary
        request's tokens."""
        tk = {"input": 201, "output": 20, "reasoning": 0, "cache": {"read": 800, "write": 0}}
        exp = self.root / "session.json"
        exp.write_text(json.dumps({"info": {}, "messages": [
            {"type": "user", "text": "go"}, {"type": "assistant", "tokens": tk, "content": []},
            {"type": "compaction", "status": "completed", "reason": "auto", "tokens": tk},
            {"type": "compaction", "status": "failed", "reason": "auto", "tokens": tk},
            {"type": "compaction", "status": "running", "reason": "auto"},
            {"type": "idle", "outcome": "failed"}]}))
        u = loop.session_usage(exp)
        self.assertEqual((u["assistant_messages"], u["compactions"], u["compactions_failed"], u["compactions_unfinished"]),
                         (3, 1, 1, 1))
        exp.write_text(json.dumps({"messages": [{"type": "assistant", "tokens": tk}]}))
        self.assertNotIn("compactions", loop.session_usage(exp))


class Config(unittest.TestCase):
    def test_the_24_settings(self):
        self.assertEqual(loop.opencode24_config(131072), {
            "compaction": {"auto": True, "background": False, "buffer": 16000, "keep": {"tokens": 15000}},
            "automations": False})
        self.assertEqual(loop.compaction_buffer_2028(196608), 19660)
        self.assertEqual(loop.compaction_buffer_2028(20000), 2000)
        self.assertEqual(loop.opencode24_config(131072, buffer="15%")["compaction"]["buffer"], "15%")
        self.assertEqual(loop.OPENCODE24_ENV["OPENCODE_DISABLE_CLAUDE_CODE"], "1")

    def test_extra_is_merged_and_never_replaces_the_loops_own_keys(self):
        base = loop.opencode_config("http://x/v1", None, "m", 9)
        cfg = loop.opencode_config("http://x/v1", None, "m", 9, extra=loop.opencode24_config(131072))
        self.assertEqual({k: v for k, v in cfg.items() if k not in ("compaction", "automations")}, base)
        self.assertEqual(loop.opencode_config("http://x/v1", None, "m", 9, extra={}), base)
        merged = loop.merge_config({"compaction": {"auto": True, "keep": {"tokens": 1}}}, {"compaction": {"keep": {"tokens": 2}}})
        self.assertEqual(merged, {"compaction": {"auto": True, "keep": {"tokens": 2}}})
        for k in ("agent", "agents", "default_agent", "mode", "provider", "providers", "model", "permission",
                  "permissions", "tools"):
            with self.assertRaises(ValueError):
                loop.opencode_config("http://x/v1", None, "m", 9, extra={k: {}})


PROMPTS = {"RESUME_PROMPT": "RESUME after a machine stop", "FIRST_EDIT_NUDGE": "FIRST", "LOOP_NUDGE": "LOOP {signature}"}


class Sessions(unittest.TestCase):
    """Whole sessions through the fake opencode, in 2.4's shapes."""

    def test_a_recovered_retry_is_one_clean_segment(self):
        inv = [{"actions": [{"step": {"tools": [{"command": "ls"}], "ms": 2000,
                                      "retry": [{"ms": 30_000}, {"ms": 60_000}]}}, talk("RESULT: done")], "exit": 0}]
        out = play("r", PROMPTS, ({}, 10, 30, ["fresh"], inv))
        run = out["runs"][-1]
        self.assertEqual((run["exit"], run["resumed"], run["retries"], len(run["segments"])), (0, 0, 2, 1))
        self.assertEqual(run["model_s"], 2)          # 2.0 s + 0.5 s; the 90 s of retry waits are not the model's
        self.assertEqual([s["retries"] for s in out["steps"]], [2, 0])

    def test_spent_retries_are_resumed_as_an_endpoint_error(self):
        inv = [{"actions": [step("ls"), {"start": {}}, {"retry": {"ms": 1000}}, {"retry": {"ms": 1000}},
                            {"error": BUSY}], "exit": 1},
               {"actions": [step("ls"), talk("RESULT: done")], "exit": 0}]
        out = play("x", PROMPTS, ({}, 10, 30, ["fresh"], inv))
        run = out["runs"][-1]
        self.assertEqual([s.get("gateway_interrupted") for s in run["segments"]], [True, None])
        self.assertEqual((run["resumed"], len(out["calls"]), run["exit"]), (1, 2, 0))

    def test_the_wait_for_background_jobs_ends_the_session(self):
        inv = [{"actions": [step("sleep 600 &"), talk("RESULT: done"),
                            {"background_wait": [{"id": "sh_1", "kind": "shell", "title": "sleep 600"}]},
                            {"wait": 30}], "exit": 0}]
        out = play("b", PROMPTS, ({}, 10, 30, ["fresh"], inv))
        run = out["runs"][-1]
        self.assertTrue(run["background_wait_stopped"])
        self.assertEqual((run["resumed"], len(out["calls"]), run["background_waits"]), (0, 1, 1))

    def test_a_turn_that_failed_while_a_job_ran_is_resumed(self):
        inv = [{"actions": [step("sleep 600 &"), {"start": {}}, {"retry": {"ms": 1000}}, {"retry": {"ms": 1000}},
                            {"background_wait": [{"id": "sh_1", "kind": "shell", "title": "sleep 600"}]}, {"wait": 30}],
                "exit": 0},
               {"actions": [step("ls"), talk("RESULT: done")], "exit": 0}]
        out = play("f", PROMPTS, ({}, 10, 30, ["fresh"], inv))
        run = out["runs"][-1]
        self.assertEqual([(sg.get("background_wait_stopped"), sg.get("gateway_interrupted")) for sg in run["segments"]],
                         [(True, True), (None, None)])
        self.assertEqual((run["resumed"], len(out["calls"])), (1, 2))
        self.assertNotIn("background_wait_stopped", run)        # this run's last segment ended well

    def test_config_extra_and_the_version_reach_the_run(self):
        inv = [{"actions": [step("ls"), talk("RESULT: done")], "exit": 0}]
        fields = {"config_extra": lambda ctx: loop.opencode24_config(ctx), "version": lambda: "2.4.2"}
        out = play("c", PROMPTS, (fields, 10, 30, ["fresh"], inv))
        self.assertEqual(out["opencode_config"]["compaction"]["buffer"], loop.compaction_buffer_2028(loop.DEFAULT_CONTEXT))
        self.assertIs(out["opencode_config"]["automations"], False)
        self.assertEqual(out["runs"][-1]["opencode_version"], "2.4.2")


if __name__ == "__main__":
    unittest.main()
