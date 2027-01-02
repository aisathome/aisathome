# SPDX-License-Identifier: Apache-2.0
"""slotgate: the slot count (leased and held model tasks per model slot), no slots online (waits by default;
bootstrap=1: one model task for the demand), the idle release (start-up, calls in flight, the idle window, the
ceiling), the memory gate, the pick in the gateway's claim order (held for another
worker, skipped, not runnable here, tasks without the model while the slots are full), Picking's claim by id, the
worker that waits for a slot saying so, and spare_capacity. In process, against a fake task list and fake stats; the clock: 2026-11-14 20:00:00 UTC."""
from __future__ import annotations

import datetime as dt
import http.client
import tempfile
import unittest
from pathlib import Path

from aisathome_harness import slotgate as G

NOW = dt.datetime(2026, 11, 14, 20, 0, tzinfo=dt.UTC).timestamp()
KINDS = ["model-v1", "model-v2"]


def ago(s: float) -> str:
    return dt.datetime.fromtimestamp(NOW - s, dt.UTC).isoformat().replace("+00:00", "Z")


class Clock:
    def __init__(self, t: float = NOW):
        self.t = t

    def time(self):
        return self.t


class FakeList:
    gateway = "http://gw"

    def __init__(self, tasks, code=200, filters=True):
        self.tasks, self.code, self.filters = tasks, code, filters
        self.asked: list[str] = []

    def list(self, state=""):
        """As the gateway: the tasks of the states asked for (`filters` False: one that ignores the filter)."""
        self.asked.append(state)
        states = state.split(",") if state and self.filters else None
        return self.code, {"tasks": [t for t in self.tasks if states is None or t.get("state") in states]}


def uses_model(t: dict) -> bool:
    """The test project's: a `check` task (its own check, no model) and a `submit` kind take no slot."""
    return t.get("kind") != "submit" and t.get("role") != "check"


def runnable(t: dict) -> str | None:
    rel = (t.get("labels") or {}).get("release")
    return f"release {rel} is not this one" if rel and rel != "r1" else None


def task(tid, state="queued", role="work", order=1, seq=1, kind="model-v1", release="r1", **kw):
    return {"id": tid, "state": state, "role": role, "order": order, "seq": seq, "kind": kind,
            "labels": {"release": release}, **kw}


def leased(tid, live=None, since="2026-11-14T19:30:00Z", role="work"):
    t = {"id": tid, "state": "leased", "role": role, "kind": "model-v1", "lease": {"since": since}}
    if live is not None:
        t["live"] = live
    return t


def gate(tasks, slots=1, per_slot=1, code=200, **kw):
    kw.setdefault("uses_model", uses_model)
    kw.setdefault("log", lambda msg: None)
    return G.SlotGate(FakeList(tasks, code), per_slot, stats=lambda: {"nodes": {"slots": slots}}, clock=Clock(), **kw)


class Slots(unittest.TestCase):
    def why(self, tasks, slots, per_slot=1, code=200):
        return gate(tasks, slots, per_slot, code)()

    def test_one_task_per_slot(self):
        busy = {"id": "a", "state": "leased"}
        self.assertIsNone(self.why([], 1))
        self.assertEqual(self.why([busy], 1), "1 task(s) running for 1 model slot(s) online (1 per slot)")
        self.assertIsNone(self.why([busy], 2))
        self.assertIsNone(self.why([busy], 1, per_slot=2))
        self.assertEqual(self.why([], 0), "no model slots online (1 per slot)")
        self.assertIsNone(self.why([{"id": "d", "state": "done"}, {"id": "q", "state": "queued"}], 1))

    def test_a_task_held_for_its_worker_counts_until_its_hold_ends(self):
        held = lambda until: {"id": "b", "state": "queued", "prefer_worker": "r-1", "prefer_until": until}
        self.assertIsNotNone(self.why([held("2026-11-14T20:05:00.123456789Z")], 1))
        self.assertIsNotNone(self.why([held("2026-11-14T21:05:00+01:00")], 1))
        self.assertIsNone(self.why([held("2026-11-14T19:59:59Z")], 1))
        self.assertIsNone(self.why([held("2026-11-14T20:30:00+01:00")], 1))

    def test_tasks_without_the_model_take_no_slot_and_are_picked_while_the_slots_are_full(self):
        busy = [task("a", "leased", seq=1), task("b", "leased", seq=2)]
        chk = task("c-check", role="check", order=1, seq=9)
        g = gate(busy + [task("d", seq=3), chk], slots=2)
        self.assertEqual((g(), g.pick), (None, "c-check"))
        g = gate(busy + [task("d", seq=3)], slots=2)
        self.assertEqual((g(), g.pick), ("2 task(s) running for 2 model slot(s) online (1 per slot)", None))
        # a leased check or submit task does not fill a model slot
        g = gate([task("a", "leased"), task("x-check", "leased", role="check"),
                  task("x-submit", "leased", kind="submit"), task("d", seq=3)], slots=2)
        self.assertEqual((g(), g.pick), (None, "d"))
        # without uses_model every task takes a slot
        g = gate([task("a", "leased"), task("x-check", "leased", role="check"), task("d", seq=3)], slots=2,
                 uses_model=None)
        self.assertEqual(g(), "2 task(s) running for 2 model slot(s) online (1 per slot)")

    def test_an_unreadable_queue_raises_for_the_worker_to_log_and_per_slot_is_checked(self):
        with self.assertRaises(OSError):
            gate([], code=503)()
        with self.assertRaises(ValueError):
            G.SlotGate(FakeList([]), 0)

    def test_a_stats_outage_lifts_the_slot_limit_not_the_memory_gate(self):
        def down():
            raise OSError("no route")
        said = []
        g = G.SlotGate(FakeList([task("a", "leased"), task("b", seq=2)]), 1, stats=down, clock=Clock(), worker="r-1",
                       kinds=KINDS, memory=lambda: "memory: full", log=said.append)
        self.assertEqual((g(), g.pick), ("memory: full", None))
        g.memory = None
        self.assertEqual((g(), g.pick), (None, "b"))
        self.assertEqual(said, ["gate: /v1/stats unreadable (OSError); no slot limit this time"] * 2)

    def test_a_truncated_stats_reply_is_an_outage(self):
        def cut():
            raise http.client.IncompleteRead(b'{"nodes": {"slo')
        said = []
        g = G.SlotGate(FakeList([task("a", "leased"), task("b", seq=2)]), 1, stats=cut, clock=Clock(),
                       memory=lambda: "memory: full", log=said.append)
        self.assertEqual((g(), g.pick), ("memory: full", None))
        g.memory = None
        self.assertEqual((g(), g.pick), (None, "b"))
        self.assertEqual(said, ["gate: /v1/stats unreadable (IncompleteRead); no slot limit this time"] * 2)
        self.assertIsNone(G.spare_capacity(FakeList([]), cut))

    def test_no_slot_limit_still_picks_and_an_empty_queue_says_nothing(self):
        g = gate([], per_slot=None)
        self.assertEqual((g(), g.pick), (None, None))
        g = gate([task("a", release="r9", seq=1), task("b", seq=2)], per_slot=None, slots=0, runnable=runnable)
        self.assertEqual((g(), g.pick), (None, "b"))

    def test_the_default_stats_read_the_gateways_public_stats(self):
        seen = []
        orig = G.get_json
        G.get_json = lambda url, **kw: seen.append(url) or {"nodes": {"slots": 1}}
        self.addCleanup(setattr, G, "get_json", orig)
        self.assertIsNone(G.SlotGate(FakeList([]), 1, clock=Clock())())
        self.assertEqual(seen, ["http://gw/v1/stats"])


def boot(tasks, **kw):
    """A gate with bootstrap=1 and no model slots online."""
    kw.setdefault("bootstrap", 1)
    return gate(tasks, slots=0, **kw)


class NoSlots(unittest.TestCase):
    """No model slots online. By default the gate waits; with bootstrap=1 one model task may be claimed, so the gateway
    sees a worker and asks for a pilot."""
    NONE = "no model slots online (1 per slot)"

    def test_by_default_the_gate_waits(self):
        g = gate([task("a", seq=1), task("b", seq=2)], slots=0)
        self.assertEqual((g(), g.pick), (self.NONE, None))
        g = gate([task("b", seq=2)], slots=0, idle_s=20)
        self.assertEqual((g(), g.pick), (self.NONE, None))

    def test_bootstrap_1_claims_one_model_task_then_the_gate_waits(self):
        said = []
        g = boot([task("a", seq=1), task("b", seq=2)], log=said.append)
        self.assertEqual((g(), g.pick), (None, "a"))
        self.assertEqual(said, ["gate: no model slots online; claiming a model task (a) so the gateway sees the demand "  # noqa: ISC004  (one line of the log over two)
                                "for one"])
        g = boot([task("a", "leased", seq=1), task("b", seq=2)])
        self.assertEqual((g(), g.pick), (self.NONE, None))
        # with idle release alike, an idle lease included
        g = boot([task("b", seq=2)], idle_s=20)
        self.assertEqual((g(), g.pick), (None, "b"))
        g = boot([leased("a", {"in_flight": 0, "updated_at": ago(600)}), task("b", seq=2)], idle_s=20)
        self.assertEqual(g(), self.NONE + "; 1 more leased, idle")

    def test_a_task_held_for_its_worker_counts(self):
        held = task("h", seq=1, prefer_worker="r-2", prefer_until=ago(-300))
        g = boot([held, task("b", seq=2)], worker="r-1")
        self.assertEqual((g(), g.pick), (self.NONE, None))
        g = boot([held, task("b", seq=2)], worker="r-2")      # r-2 resumes its own
        self.assertEqual((g(), g.pick), (self.NONE, None))

    def test_bootstrap_sets_how_many_and_0_is_none(self):
        g = gate([task("a")], slots=0, bootstrap=0)
        self.assertEqual((g(), g.pick), (self.NONE, None))
        g = gate([task("x", "leased"), task("a", seq=2)], slots=0, bootstrap=2)
        self.assertEqual((g(), g.pick), (None, "a"))
        for bad in (-1, 1.5, None):
            with self.assertRaises(ValueError):
                G.SlotGate(FakeList([]), 1, bootstrap=bad)

    def test_the_memory_gate_and_the_pick_still_apply(self):
        no = lambda: "memory: full"
        g = boot([task("a")], memory=no)
        self.assertEqual((g(), g.pick), ("memory: full", None))
        g = boot([task("a", seq=1), task("a-check", role="check", seq=2)], memory=no)
        self.assertEqual((g(), g.pick), (None, "a-check"))
        g = boot([task("a", release="r2")], runnable=runnable)
        self.assertEqual((g(), g.pick), (self.NONE, None))
        g = boot([])                                          # nothing queued: the reason as before
        self.assertEqual((g(), g.pick), (self.NONE, None))

    def test_slots_online_are_not_bootstrapped(self):
        g = gate([task("x", "leased"), task("a", seq=2)], slots=1, bootstrap=5)
        self.assertEqual((g(), g.pick), ("1 task(s) running for 1 model slot(s) online (1 per slot)", None))
        idle = lambda tid: leased(tid, {"in_flight": 0, "updated_at": ago(600)})
        g = gate([idle("x"), idle("y"), task("a", seq=2)], slots=1, idle_s=20, bootstrap=5)
        self.assertEqual(g(), "2 model task(s) leased (2 idle) for 1 model slot(s) online (at most 2 per slot)")

    def test_unreadable_stats_are_not_no_slots(self):
        def down():
            raise OSError("no route")
        g = G.SlotGate(FakeList([task("x", "leased"), task("a", seq=2)]), 1, stats=down, clock=Clock(), log=[].append)
        self.assertEqual((g(), g.pick), (None, "a"))                   # no slot limit, as before


class WaitingList(FakeList):
    """A task list with the client's `waiting`: records each call and answers from `answers` (default 204), or raises
    one that is an exception."""

    def __init__(self, tasks, answers=()):
        super().__init__(tasks)
        self.said: list[str] = []
        self.answers = list(answers)

    def waiting(self, worker):
        self.said.append(worker)
        a = self.answers.pop(0) if self.answers else (204, {})
        if isinstance(a, BaseException):
            raise a
        return a


class Waiting(unittest.TestCase):
    """A worker held back by the slots tells the gateway it waits (a claim with waiting), so the pilot demand counts
    it; not when it may claim, nor when it waits for anything else."""
    FULL = "1 task(s) running for 1 model slot(s) online (1 per slot)"

    def gate(self, tasks, answers=(), slots=1, log=None, **kw):
        kw.setdefault("uses_model", uses_model)
        c, clock = WaitingList(tasks, answers), Clock()
        g = G.SlotGate(c, kw.pop("per_slot", 1), stats=lambda: {"nodes": {"slots": slots}}, clock=clock,
                       worker=kw.pop("worker", "r-1"), log=log if log is not None else (lambda m: None), **kw)
        return g, c, clock

    def test_waiting_for_a_slot_says_so_at_most_every_waiting_s(self):
        g, c, clock = self.gate([task("x", "leased"), task("a", seq=2)])
        self.assertEqual((g(), g.pick, c.said), (self.FULL, None, ["r-1"]))
        clock.t += 59
        self.assertEqual((g(), c.said), (self.FULL, ["r-1"]))
        clock.t += 1
        self.assertEqual((g(), c.said), (self.FULL, ["r-1", "r-1"]))
        g, c, clock = self.gate([task("x", "leased"), task("a", seq=2)], waiting_s=0)
        g(), g()
        self.assertEqual(c.said, ["r-1", "r-1"])

    def test_the_idle_release_ceiling_and_no_slots_online_are_waits_for_a_slot(self):
        idle = lambda tid: leased(tid, {"in_flight": 0, "updated_at": ago(600)})
        g, c, _ = self.gate([idle("x"), idle("y"), task("a", seq=2)], idle_s=20)
        self.assertEqual((g(), c.said), ("2 model task(s) leased (2 idle) for 1 model slot(s) online (at most 2 per slot)",
                                         ["r-1"]))
        g, c, _ = self.gate([task("a")], slots=0)
        self.assertEqual((g(), c.said), ("no model slots online (1 per slot)", ["r-1"]))

    def test_not_when_it_may_claim(self):
        g, c, _ = self.gate([task("a")])                                # a slot free
        self.assertEqual((g(), g.pick, c.said), (None, "a", []))
        g, c, _ = self.gate([task("a")], slots=0, bootstrap=1)        # bootstrap: the claim is the demand
        self.assertEqual((g(), g.pick, c.said), (None, "a", []))
        g, c, _ = self.gate([task("x", "leased"), task("a", seq=1), task("a-check", role="check", seq=2)])
        self.assertEqual((g(), g.pick, c.said), (None, "a-check", []))  # a task without the model: claimed

    def test_not_when_it_waits_for_anything_else(self):
        g, c, _ = self.gate([task("x", "leased")])                      # nothing queued
        self.assertEqual((g(), c.said), (self.FULL, []))
        g, c, _ = self.gate([task("x", "leased"), task("a", release="r2")], runnable=runnable)
        self.assertEqual((g(), c.said), (self.FULL, []))                # nothing this release can run
        g, c, _ = self.gate([task("x", "leased"), task("a", seq=2, prefer_worker="r-2", prefer_until=ago(-300))])
        self.assertEqual((g(), c.said), ("2 task(s) running for 1 model slot(s) online (1 per slot)", []))  # held for another
        g, c, _ = self.gate([task("x", "leased"), task("a", seq=2)], memory=lambda: "memory: full")
        self.assertEqual((g(), c.said), (self.FULL, []))                # no room for a session here either
        g, c, _ = self.gate([task("a")], memory=lambda: "memory: full")
        self.assertEqual((g(), c.said), ("memory: full", []))

    def test_an_odd_refusal_or_an_unexpected_error_changes_nothing(self):
        # A 400 whose message is not text, and an error of any kind: logged, and the gate still waits.
        for answer in [(400, {"error": {"message": 400}}), (400, {"error": "x"}), (500, None), RuntimeError("boom"),
                       TypeError("bad")]:
            g, c, _ = self.gate([task("x", "leased"), task("a", seq=2)], answers=[answer])
            self.assertEqual((g(), g.pick, c.said), (self.FULL, None, ["r-1"]), answer)

    def test_never_without_a_worker_name_a_client_method_or_with_waiting_s_none(self):
        g, c, _ = self.gate([task("x", "leased"), task("a", seq=2)], worker="")
        self.assertEqual((g(), c.said), (self.FULL, []))
        g, c, _ = self.gate([task("x", "leased"), task("a", seq=2)], waiting_s=None)
        self.assertEqual((g(), c.said), (self.FULL, []))
        g = gate([task("x", "leased"), task("a", seq=2)], worker="r-1")  # FakeList: no `waiting`
        self.assertEqual(g(), self.FULL)
        with self.assertRaises(ValueError):
            G.SlotGate(FakeList([]), 1, waiting_s=-1)

    def test_another_refusal_or_an_unreachable_gateway_changes_nothing(self):
        said = []
        g, c, clock = self.gate([task("x", "leased"), task("a", seq=2)], log=said.append,
                                answers=[OSError("no route"), (503, {"error": {"message": "queue unavailable"}}), (204, {})])
        self.assertEqual(g(), self.FULL)
        clock.t += 60
        self.assertEqual(g(), self.FULL)
        clock.t += 60
        self.assertEqual(g(), self.FULL)
        self.assertEqual(said, ["gate: could not say this worker waits for a slot (gateway unreachable: OSError)",
                                "gate: saying this worker waits for a slot: HTTP 503 queue unavailable"])
        self.assertEqual(c.said, ["r-1"] * 3)


class Pick(unittest.TestCase):
    def test_a_task_this_release_cannot_run_is_passed_over(self):
        newer = task("x", order=0, seq=1, release="r2", requeued=True)
        g = gate([newer, task("y", order=10001, seq=2)], slots=2, runnable=runnable, kinds=KINDS)
        self.assertEqual((g(), g.pick), (None, "y"))
        g = gate([newer], slots=2, runnable=runnable, kinds=KINDS)
        why = "1 queued task(s), none this release can run (e.g. x: release r2 is not this one)"
        self.assertEqual((g(), g.pick), (why, None))

    def test_skipped_tasks_are_left_alone_for_a_while(self):
        g = gate([task("a", seq=1), task("b", seq=2)], slots=2, worker="r-1", kinds=KINDS)
        g.skip["a"] = NOW + 10
        self.assertEqual((g(), g.pick), (None, "b"))
        g.clock.t = NOW + 11
        self.assertEqual((g(), g.pick), (None, "a"))
        self.assertEqual(g.skip, {})
        g = gate([task("a", seq=1)], slots=2)
        g.skip["a"] = NOW + 10
        self.assertEqual((g(), g.pick), ("1 queued task(s), none this release can run (e.g. a: skipped here)", None))

    def test_the_gateways_claim_order_and_holds(self):
        later = ago(-300)
        q = [task("a", order=10001, seq=5), task("b", order=1, seq=9),
             task("c", order=10001, seq=1, requeued=True, prefer_worker="r-2", prefer_until=later)]
        g = gate(q, slots=2, worker="r-1", kinds=KINDS)  # c is held for r-2: for r-1, b (order 1) is first
        self.assertEqual((g(), g.pick), (None, "b"))
        g = gate(q, slots=2, worker="r-2", kinds=KINDS)  # r-2 gets its own requeued task first
        self.assertEqual((g(), g.pick), (None, "c"))
        g = gate([q[0], task("z", order=10001, seq=7, kind="other-project")], slots=2, kinds=KINDS)
        self.assertEqual((g(), g.pick), (None, "a"))

    def test_the_campaign_priority_ranks_before_the_order(self):
        # t27 above bench-v20 by priority, though the bench's order is lower; requeued still first; a gateway
        # from before priorities (no field) keeps the old order
        q = [task("bench", order=23903, seq=1, priority=-100), task("t27", order=27001, seq=2),
             task("t27-hi", order=27002, seq=3, priority=50)]
        g = gate(q, slots=2, kinds=KINDS)
        self.assertEqual((g(), g.pick), (None, "t27-hi"))
        g = gate(q[:2], slots=2, kinds=KINDS)
        self.assertEqual((g(), g.pick), (None, "t27"))
        g = gate(q[:2] + [task("back", order=99999, seq=4, priority=-200, requeued=True)], slots=2, kinds=KINDS)
        self.assertEqual((g(), g.pick), (None, "back"))
        old = [{k: v for k, v in t.items() if k != "priority"} for t in q]
        g = gate(old, slots=2, kinds=KINDS)
        self.assertEqual((g(), g.pick), (None, "bench"))

    def test_the_memory_gate_holds_model_tasks_only(self):
        no = lambda: "memory: full"
        g = gate([task("a")], slots=2, memory=no)
        self.assertEqual((g(), g.pick), ("memory: full", None))
        g = gate([task("a", seq=1), task("a-check", role="check", order=10000, seq=2)], slots=2, memory=no)
        self.assertEqual((g(), g.pick), (None, "a-check"))
        g = gate([task("a")], slots=2, memory=lambda: None)
        self.assertEqual((g(), g.pick), (None, "a"))

    def test_picking_claims_the_pick_by_id_once(self):
        calls = []

        class C(FakeList):
            def claim(self, worker, lease_seconds=600, kinds=None, task=None, **kw):
                calls.append((task, kinds, kw))
                return 204, None
        g = G.SlotGate(C([]), 1, stats=lambda: {"nodes": {"slots": 1}}, clock=Clock())
        c = G.Picking(C([]), g)
        g.pick = "x-check"
        c.claim("r-1", 600, kinds=["model-v1"], hold_seconds=0)
        c.claim("r-1", 600, kinds=["model-v1"])
        self.assertEqual(calls, [("x-check", ["model-v1"], {"hold_seconds": 0}), (None, ["model-v1"], {})])
        self.assertEqual(c.gateway, "http://gw")


QUEUED = {"id": "h1", "state": "queued", "role": "work", "kind": "model-v1", "seq": 2}


class IdleRelease(unittest.TestCase):
    QUEUED = QUEUED

    def idle_gate(self, tasks, slots=1, per_slot=1, idle_s=20, max_per_slot=2):
        g = gate(tasks, slots, per_slot, idle_s=idle_s, max_per_slot=max_per_slot)
        return g(), g.pick

    def test_a_leased_task_holds_its_slot_only_while_it_uses_the_model(self):
        live = lambda s, n=0: {"requests": 3, "in_flight": n, "updated_at": ago(s)}
        holds = lambda t, idle_s=20, known=True: G.holds_slot(t, NOW, idle_s, known, 300)
        self.assertTrue(holds(leased("start-up", since="2026-11-14T19:58:00Z")))        # no request ended yet
        self.assertFalse(holds(leased("start-up", since="2026-11-14T19:50:00Z")))       # 10 min, no request: idle
        self.assertTrue(holds(leased("start-up", since="2026-11-14T19:50:00Z"), known=False))   # calls not counted
        self.assertFalse(holds(leased("no request")))                                   # leased 30 min: past start-up
        self.assertTrue(holds({"id": "no since", "state": "leased"}))                    # no lease time: starting
        self.assertTrue(holds(leased("generating", live(600, n=1))))                     # a long generation in flight
        self.assertTrue(holds(leased("first in flight", {"requests": 0, "in_flight": 1})))
        self.assertTrue(holds(leased("between steps", live(19))))
        self.assertFalse(holds(leased("its own checks", live(21))))
        self.assertFalse(holds(leased("its own checks", live(600))))
        self.assertTrue(holds(leased("no in_flight", {k: v for k, v in live(600).items() if k != "in_flight"})))
        self.assertTrue(holds(leased("odd", dict(live(600), in_flight="x"))))
        self.assertTrue(holds(leased("no end yet", {"requests": 0, "in_flight": 0}, since="2026-11-14T19:58:00Z")))
        # A continued try: its last request was in the lease before; this lease is starting up, for startup_s at most.
        self.assertTrue(holds(leased("resumed", live(600), since="2026-11-14T19:58:00Z")))
        self.assertFalse(holds(leased("resumed", live(1500), since="2026-11-14T19:52:00Z")))
        self.assertTrue(holds(leased("resumed", dict(live(1500), in_flight=1), since="2026-11-14T19:52:00Z")))
        self.assertTrue(G.holds_slot(leased("resumed", live(1500), since="2026-11-14T19:52:00Z"), NOW, 20, True, 600))
        self.assertTrue(holds(leased("idle", live(600)), idle_s=None))                   # off: always
        self.assertTrue(holds(leased("future", live(-5))))                               # the gateway's clock ahead

    def test_inflight_known(self):
        self.assertTrue(G.inflight_known([leased("a"), leased("b", {"requests": 1, "in_flight": 0})]))
        self.assertFalse(G.inflight_known([leased("a"), leased("b", {"requests": 1})]))
        self.assertFalse(G.inflight_known([{"id": "d", "state": "done", "live": {"in_flight": 0}}]))

    def test_claims_beside_a_resumed_task_past_its_startup(self):
        resumed = leased("o1", {"requests": 49, "in_flight": 0, "updated_at": ago(1200)}, since="2026-11-14T19:51:00Z")
        self.assertEqual(self.idle_gate([resumed, self.QUEUED]), (None, "h1"))
        g = gate([resumed, self.QUEUED], idle_s=20, startup_s=900)
        self.assertEqual(g(), "1 task(s) running for 1 model slot(s) online (1 per slot)")

    def test_claims_beside_a_task_with_no_model_request_for_a_while(self):
        quiet = leased("o1", {"requests": 40, "in_flight": 0, "updated_at": ago(600)})
        self.assertEqual(self.idle_gate([quiet, self.QUEUED]), (None, "h1"))
        # Off: the leased task holds the slot whatever it does.
        self.assertEqual(self.idle_gate([quiet, self.QUEUED], idle_s=None)[0],
                         "1 task(s) running for 1 model slot(s) online (1 per slot)")
        # A gateway without live.in_flight: every leased task counts.
        old = leased("o1", {"requests": 40, "updated_at": ago(600)})
        self.assertEqual(self.idle_gate([old, self.QUEUED])[0], "1 task(s) running for 1 model slot(s) online (1 per slot)")
        # Busy beside an idle one: the slot is taken, and the message says the idle one is there.
        busy = leased("h0", {"requests": 2, "in_flight": 1, "updated_at": ago(600)})
        self.assertEqual(self.idle_gate([quiet, busy, self.QUEUED])[0],
                         "1 task(s) running for 1 model slot(s) online (1 per slot); 1 more leased, idle")

    def test_a_ceiling_of_leased_tasks_per_slot(self):
        idle = lambda tid: leased(tid, {"requests": 40, "in_flight": 0, "updated_at": ago(600)})
        self.assertEqual(self.idle_gate([idle("a"), idle("b"), self.QUEUED])[0],
                         "2 model task(s) leased (2 idle) for 1 model slot(s) online (at most 2 per slot)")
        self.assertEqual(self.idle_gate([idle("a"), idle("b"), self.QUEUED], max_per_slot=3), (None, "h1"))
        self.assertEqual(self.idle_gate([idle("a"), idle("b"), self.QUEUED], slots=2), (None, "h1"))
        # A task held for its worker counts toward the ceiling (it resumes without asking).
        held = {"id": "c", "state": "queued", "role": "work", "kind": "model-v1", "prefer_worker": "r-1",
                "prefer_until": "2026-11-14T20:05:00Z"}
        self.assertEqual(self.idle_gate([idle("a"), held, self.QUEUED], per_slot=2)[0],
                         "2 model task(s) leased (1 idle) for 1 model slot(s) online (at most 2 per slot)")
        # The ceiling never sits below the workers per slot.
        self.assertEqual(self.idle_gate([idle("a"), idle("b"), self.QUEUED], per_slot=3), (None, "h1"))
        # Tasks without the model still neither count nor wait.
        chk = {"id": "chk", "state": "queued", "role": "check", "kind": "model-v1", "seq": 3}
        self.assertEqual(self.idle_gate([idle("a"), idle("b"), self.QUEUED, chk]), (None, "chk"))

    def test_settings_are_checked(self):
        for kw in ({"idle_s": -1}, {"idle_s": float("nan")}, {"idle_s": 20, "max_per_slot": 0}, {"startup_s": -1}):
            with self.assertRaises(ValueError):
                G.SlotGate(FakeList([]), 1, **kw)
        g = G.SlotGate(FakeList([]), 1, max_per_slot=0)         # the ceiling is not used without idle release
        self.assertEqual((g.idle_s, g.max_per_slot, g.startup_s), (None, 0, 300.0))


class Memory(unittest.TestCase):
    def info(self, **gb):
        return lambda: {k: float(v) for k, v in gb.items()}

    def test_private_memory_not_memavailable(self):
        # 7.6 GB host, 1.0 GB private: 7.6 - 1.0 - 6.0 = 0.6 left
        m = {"MemTotal": 7.6, "MemAvailable": 6.4, "AnonPages": 0.8, "Shmem": 0.05, "SUnreclaim": 0.1, "PageTables": 0.03,
             "KernelStack": 0.02}
        self.assertIsNone(G.MemoryGate(0.5, 6.0, self.info(**m))())
        why = G.MemoryGate(0.7, 6.0, self.info(**m))()
        self.assertEqual(why, "memory: 1.0 GB private of 7.6 leaves 0.6 GB beside the page cache's 6.0, a session needs 0.7")
        self.assertIsNone(G.MemoryGate(0, 6.0, self.info(**m))())           # off
        self.assertIsNone(G.MemoryGate(0.7, 6.0, self.info())())            # unreadable: no gate

    def test_meminfo_parses_kb_to_gb(self):
        with tempfile.TemporaryDirectory() as d:
            f = Path(d) / "meminfo"
            f.write_text("MemTotal:        8000000 kB\nAnonPages:       1048576 kB\nHugePages_Total:       0\n")
            m = G.meminfo(str(f))
            self.assertAlmostEqual(m["AnonPages"], 1.0)
            self.assertAlmostEqual(G.private_gb(m), 1.0)
            self.assertEqual(G.meminfo(str(Path(d) / "none")), {})


class SpareCapacity(unittest.TestCase):
    def test_the_capacity_from_the_stats_and_the_queue(self):
        tasks = [{"id": "me", "state": "leased", "role": "work", "kind": "model-v1"},
                 {"id": "a", "state": "leased", "role": "work", "kind": "model-v1"},
                 {"id": "b", "state": "queued", "role": "work", "kind": "model-v1"},
                 {"id": "c", "state": "queued", "role": "check", "kind": "model-v1"},      # no model
                 {"id": "d", "state": "queued", "role": "submit", "kind": "submit"}]
        cap = lambda st, **kw: G.spare_capacity(FakeList(tasks), st, uses_model=uses_model, exclude="me", **kw)
        self.assertEqual(cap(lambda: {"nodes": {"slots": 3, "busy": 1}}), {"free": 2, "queued": 1, "slots": 3})
        self.assertEqual(cap(lambda: {"nodes": {"slots": 3, "busy": 3}}), {"free": 0, "queued": 1, "slots": 3})

        def down():
            raise OSError("no")
        self.assertIsNone(cap(down))
        self.assertIsNone(G.spare_capacity(FakeList(tasks, 503), lambda: {"nodes": {"slots": 3}}))

    def test_the_capacity_with_idle_release(self):
        """A leased task with no request in flight and its last one 10 minutes ago frees its slot; the ceiling
        (max_per_slot x slots, less every leased model task) bounds free; a gateway without live.in_flight counts every
        leased task, as without idle release."""
        quiet = {"requests": 40, "in_flight": 0, "updated_at": "2026-11-26T14:50:00Z"}
        tasks = [{"id": "me", "state": "leased", "role": "work", "kind": "model-v1"},
                 {"id": "a", "state": "leased", "role": "work", "kind": "model-v1", "live": quiet,
                  "lease": {"since": "2026-11-26T14:00:00Z"}},
                 {"id": "b", "state": "leased", "role": "work", "kind": "model-v1",
                  "live": dict(quiet, in_flight=1), "lease": {"since": "2026-11-26T14:00:00Z"}},
                 {"id": "c", "state": "queued", "role": "work", "kind": "model-v1"}]
        st = lambda: {"nodes": {"slots": 2, "busy": 1}}
        clock = Clock(G.epoch("2026-11-26T15:00:00Z"))
        cap = lambda ts=tasks, **kw: G.spare_capacity(FakeList(ts), st, exclude="me", clock=clock, **kw)
        self.assertEqual(cap(), {"free": 0, "queued": 1, "slots": 2})                     # a and b both count
        self.assertEqual(cap(idle_s=20), {"free": 1, "queued": 1, "slots": 2})            # a is idle
        old = [dict(t, live={k: v for k, v in t["live"].items() if k != "in_flight"}) if "live" in t else t for t in tasks]
        self.assertEqual(cap(old, idle_s=20), {"free": 0, "queued": 1, "slots": 2})       # no in_flight: as without
        # 2 slots x 2 per slot less the 1 busy leaves 3, but the ceiling (2 x max(1, 2) = 4) less the 2 leased: 2
        self.assertEqual(cap(idle_s=20, per_slot=2, max_per_slot=1), {"free": 2, "queued": 1, "slots": 2})


class ListFilter(unittest.TestCase):
    """The gate and spare_capacity ask for the queued and leased tasks only, and finished tasks in the list (a
    gateway that ignores the filter) change neither the gate's answer nor the capacity."""

    FINISHED = [task(f"old-{s}-{i}", state=s, order=0, seq=i, prefer_worker="w1", prefer_until="2026-11-14T21:00:00Z")
                for s in ("done", "failed", "cancelled") for i in range(3)]

    def cases(self):
        full = [leased("a", {"in_flight": 1, "updated_at": ago(5)}), task("q1", order=2), task("c1", role="check", order=3)]
        idle = [leased("a", {"in_flight": 0, "updated_at": ago(900)}), task("q1", order=2)]
        held = [task("h", prefer_worker="w2", prefer_until="2026-11-14T20:05:00Z"), task("q1", order=2)]
        return [(full, {}), (idle, {"idle_s": 120.0}), (held, {}), ([task("q1"), task("q0", order=0)], {}),
                ([task("r2", release="r2")], {"runnable": runnable}), ([], {})]

    def test_the_gate_asks_for_queued_and_leased_only(self):
        c = FakeList([task("q1")])
        g = G.SlotGate(c, 1, stats=lambda: {"nodes": {"slots": 1}}, clock=Clock(), worker="w1", log=lambda m: None)
        self.assertIsNone(g())
        self.assertEqual(c.asked, ["queued,leased"])
        self.assertEqual(g.pick, "q1")

    def test_finished_tasks_in_the_list_change_nothing(self):
        for tasks, kw in self.cases():
            got = []
            for ts, filters in ((tasks, True), (tasks + self.FINISHED, True), (self.FINISHED + tasks, False)):
                g = G.SlotGate(FakeList(ts, filters=filters), 1, stats=lambda: {"nodes": {"slots": 1}}, clock=Clock(),
                               worker="w1", uses_model=uses_model, log=lambda m: None, **kw)
                got.append((g(), g.pick))
            self.assertEqual(got[1], got[0], tasks)
            self.assertEqual(got[2], got[0], tasks)

    def test_spare_capacity_asks_alike_and_ignores_finished_tasks(self):
        tasks = [leased("a", {"in_flight": 1, "updated_at": ago(5)}), task("q1"), task("q2")]
        st = lambda: {"nodes": {"slots": 3, "busy": 0}}
        c = FakeList(tasks + self.FINISHED)
        want = G.spare_capacity(FakeList(tasks), st, clock=Clock())
        self.assertEqual(want, {"free": 2, "queued": 2, "slots": 3})
        self.assertEqual(G.spare_capacity(c, st, clock=Clock()), want)
        self.assertEqual(c.asked, ["queued,leased"])
        self.assertEqual(G.spare_capacity(FakeList(self.FINISHED + tasks, filters=False), st, clock=Clock()), want)

    def test_a_client_whose_list_takes_no_state_is_asked_for_the_whole_list(self):
        class Plain:
            gateway = "http://gw"

            def __init__(self, tasks):
                self.tasks, self.calls = tasks, 0

            def list(self):
                self.calls += 1
                return 200, {"tasks": self.tasks}

        busy = leased("a", {"in_flight": 1, "updated_at": ago(5)})
        c = Plain(self.FINISHED + [busy, task("q1")])
        g = G.SlotGate(c, 1, stats=lambda: {"nodes": {"slots": 1}}, clock=Clock(), worker="w1", log=lambda m: None)
        self.assertEqual(g(), "1 task(s) running for 1 model slot(s) online (1 per slot)")
        self.assertEqual(c.calls, 1)
        st = lambda: {"nodes": {"slots": 3, "busy": 0}}
        self.assertEqual(G.spare_capacity(c, st, clock=Clock()), {"free": 2, "queued": 1, "slots": 3})


class PerModel(unittest.TestCase):
    """Per model (/v1/stats `model_slots`, the task label `model`): each queued task is judged by its own model's slots
    and that model's leased and held tasks; tasks without the label, or stats without the counts, as before."""
    MUSE = "agent-muse"

    @staticmethod
    def muse(tid, state="queued", seq=1, **kw):
        t = task(tid, state, seq=seq, **kw)
        t["labels"]["model"] = PerModel.MUSE
        return t

    @staticmethod
    def leased_muse(tid, live=None):
        t = leased(tid, live)
        t["labels"] = {"model": PerModel.MUSE}
        return t

    @staticmethod
    def stats(agent=6, muse=1, agent_busy=6, muse_busy=0):
        return {"nodes": {"slots": agent + muse, "busy": agent_busy + muse_busy},
                "model_slots": {"agent": {"slots": agent, "busy": agent_busy},
                                PerModel.MUSE: {"slots": muse, "busy": muse_busy}}}

    def gate(self, tasks, st, **kw):
        kw.setdefault("uses_model", uses_model)
        kw.setdefault("log", lambda msg: None)
        c = WaitingList(tasks, ())
        return G.SlotGate(c, kw.pop("per_slot", 1), stats=lambda: st, clock=Clock(), worker="r-1", **kw), c

    def full_default(self):
        """12 leased default-model tasks (6 served, 6 waiting at the gateway) and default tasks queued ahead of a
        muse task in claim order."""
        return ([leased(f"d{i}") for i in range(12)] + [task("q1", seq=1), task("q2", seq=2), self.muse("m1", seq=3)])

    def test_a_free_node_of_the_second_model_is_used_behind_full_default_slots(self):
        g, c = self.gate(self.full_default(), self.stats())
        self.assertEqual((g(), g.pick, c.said), (None, "m1", []))
        g, c = self.gate(self.full_default(), self.stats(), default_model="agent")   # default tasks by agent's 6 slots
        self.assertEqual((g(), g.pick), (None, "m1"))
        # the same tasks against a gateway without per-model counts: shut, as before
        g, c = self.gate(self.full_default(), {"nodes": {"slots": 7}})
        self.assertEqual((g(), g.pick, c.said), ("12 task(s) running for 7 model slot(s) online (1 per slot)", None,
                                                 ["r-1"]))

    def test_a_muse_task_whose_slot_is_busy_is_not_picked(self):
        tasks = self.full_default() + [self.leased_muse("m0")]
        g, c = self.gate(tasks, self.stats(muse_busy=1))
        self.assertEqual((g(), g.pick, c.said), ("13 task(s) running for 7 model slot(s) online (1 per slot)", None,
                                                 ["r-1"]))
        g, c = self.gate(tasks, self.stats(muse_busy=1), default_model="agent")
        self.assertEqual((g(), g.pick), ("12 task(s) running for 6 agent slot(s) online (1 per slot)", None))
        # only muse queued, its slot taken: the muse reason
        g, c = self.gate([self.leased_muse("m0"), self.muse("m1")], self.stats())
        self.assertEqual((g(), g.pick, c.said), ("1 task(s) running for 1 agent-muse slot(s) online (1 per slot)",
                                                 None, ["r-1"]))

    def test_default_tasks_by_the_default_models_slots_when_named(self):
        # 2 leased default tasks, 6 agent slots: room for a default task; a leased muse task does not count there
        tasks = [leased("d1"), leased("d2"), self.leased_muse("m0"), task("q1")]
        g, _ = self.gate(tasks, self.stats(agent=2, muse=4), default_model="agent")
        self.assertEqual((g(), g.pick), ("2 task(s) running for 2 agent slot(s) online (1 per slot)", None))
        g, _ = self.gate(tasks, self.stats(agent=3, muse=1), default_model="agent")
        self.assertEqual((g(), g.pick), (None, "q1"))
        # no default_model: a task without the label counts against all slots and all model tasks
        g, _ = self.gate(tasks, self.stats(agent=3, muse=1))
        self.assertEqual((g(), g.pick), (None, "q1"))
        g, _ = self.gate(tasks, self.stats(agent=2, muse=1))
        self.assertEqual(g(), "3 task(s) running for 3 model slot(s) online (1 per slot)")

    def test_held_tasks_count_for_their_own_model(self):
        held_muse = self.muse("mh", seq=1, prefer_worker="r-2", prefer_until=ago(-300))
        g, _ = self.gate([held_muse, self.muse("m1", seq=2)], self.stats(agent_busy=0))
        self.assertEqual((g(), g.pick), ("1 task(s) running for 1 agent-muse slot(s) online (1 per slot)", None))
        # a held default task takes nothing from the muse slot
        held = task("dh", seq=1, prefer_worker="r-2", prefer_until=ago(-300))
        g, _ = self.gate([held, self.muse("m1", seq=2)], self.stats(agent_busy=0))
        self.assertEqual((g(), g.pick), (None, "m1"))
        # held for this worker: picked first, and counted for its model
        mine = self.muse("mh", seq=5, prefer_worker="r-1", prefer_until=ago(-300), requeued=True)
        g, _ = self.gate([mine, self.muse("m1", seq=2)], self.stats())
        self.assertEqual((g(), g.pick), ("1 task(s) running for 1 agent-muse slot(s) online (1 per slot)", None))

    def test_idle_release_and_the_ceiling_per_model(self):
        idle = {"in_flight": 0, "updated_at": ago(600)}
        g, _ = self.gate([self.leased_muse("m0", idle), self.muse("m1")], self.stats(), idle_s=20)
        self.assertEqual((g(), g.pick), (None, "m1"))
        g, _ = self.gate([self.leased_muse("m0", idle), self.leased_muse("mx", idle), self.muse("m1")], self.stats(),
                         idle_s=20)
        self.assertEqual((g(), g.pick),
                         ("2 model task(s) leased (2 idle) for 1 agent-muse slot(s) online (at most 2 per slot)", None))

    def test_calls_counted_for_one_model_mean_counted_for_all(self):
        # a muse lease past its start-up with no call yet frees its slot when a default lease shows the gateway counts
        # the project's calls (in_flight), as without per-model counts
        stale = self.leased_muse("m0")
        stale["lease"]["since"] = ago(900)
        counted = leased("d0", {"in_flight": 1, "updated_at": ago(5)})
        g, _ = self.gate([counted, stale, self.muse("m1")], self.stats(agent_busy=1), idle_s=20)
        self.assertEqual((g(), g.pick), (None, "m1"))
        self.assertEqual(G.spare_capacity(FakeList([counted, stale, self.muse("m1")]), lambda: self.stats(agent_busy=1),
                                          idle_s=20, model=self.MUSE, clock=Clock()), {"free": 1, "queued": 1, "slots": 1})

    def test_a_model_no_node_serves_or_older_stats_count_as_before(self):
        other = task("o1")
        other["labels"]["model"] = "unknown-role"
        g, _ = self.gate([leased(f"d{i}") for i in range(7)] + [other], self.stats())
        self.assertEqual(g(), "7 task(s) running for 7 model slot(s) online (1 per slot)")
        g, _ = self.gate([leased("d0"), other], self.stats())
        self.assertEqual((g(), g.pick), (None, "o1"))
        for st in ({"nodes": {"slots": 1}}, {"nodes": {"slots": 1}, "model_slots": None},
                   {"nodes": {"slots": 1}, "model_slots": []}):
            g, _ = self.gate([self.leased_muse("m0"), self.muse("m1")], {**st})
            self.assertEqual(g(), "1 task(s) running for 1 model slot(s) online (1 per slot)", st)

    def test_spare_capacity_per_model(self):
        tasks = self.full_default() + [self.leased_muse("m0", {"in_flight": 1, "updated_at": ago(5)})]
        st = lambda: self.stats(agent=6, muse=2, muse_busy=1)
        self.assertEqual(G.spare_capacity(FakeList(tasks), st, model=self.MUSE, clock=Clock()),
                         {"free": 1, "queued": 1, "slots": 2})
        self.assertEqual(G.spare_capacity(FakeList(tasks), st, default_model="agent", clock=Clock()),
                         {"free": 0, "queued": 2, "slots": 6})
        # no model named and no default: every slot and every model task, as before
        self.assertEqual(G.spare_capacity(FakeList(tasks), st, clock=Clock()), {"free": 0, "queued": 3, "slots": 8})
        self.assertEqual(G.spare_capacity(FakeList(tasks), lambda: {"nodes": {"slots": 8, "busy": 7}}, model=self.MUSE,
                                          clock=Clock()), {"free": 0, "queued": 3, "slots": 8})


class AnyModel(unittest.TestCase):
    """Either model (`any_models`): a task without a `model` label counts against the combined slots of the roles
    listed, with every model task of those roles; a labelled task against its own role only; `choose_role` and
    `free_roles` name the role with the most free slots; without the setting, as before."""
    MUSE = PerModel.MUSE
    POOL = ["agent", MUSE]

    def gate(self, tasks, st, **kw):
        return PerModel.gate(self, tasks, st, **kw)

    @staticmethod
    def stats(**kw):
        """PerModel.stats from a gateway that groups its nodes by role (`node_roles`): each role's nodes its own,
        one slot each."""
        st = PerModel.stats(**kw)
        st["node_roles"] = [{"roles": {r: 1}, "nodes": v["slots"], "busy": v["busy"], "paused": False}
                            for r, v in st["model_slots"].items()]
        return st

    def test_the_default_is_unchanged(self):
        tasks = [leased("d1"), leased("d2"), task("q1")]
        st = self.stats(agent=2, muse=2, agent_busy=2)
        for kw in ({}, {"any_models": None}, {"any_models": []}, {"any_models": ["agent"]}):
            g, _ = self.gate(tasks, st, default_model="agent", **kw)
            self.assertEqual((g(), g.pick), ("2 task(s) running for 2 agent slot(s) online (1 per slot)", None), kw)
        # the pool's roles not listed in the stats: default_model applies
        g, _ = self.gate(tasks, st, default_model="agent", any_models=["x", "y"])
        self.assertEqual(g(), "2 task(s) running for 2 agent slot(s) online (1 per slot)")
        # one of the pool's roles listed: that role alone
        g, _ = self.gate(tasks, {"nodes": {"slots": 2}, "model_slots": {"agent": {"slots": 2, "busy": 2}}},
                         any_models=self.POOL)
        self.assertEqual(g(), "2 task(s) running for 2 agent slot(s) online (1 per slot)")
        self.assertRaises(ValueError, self.gate, tasks, st, any_models="agent")

    def test_an_unlabelled_task_counts_against_the_pool(self):
        tasks = [leased("d1"), leased("d2"), task("q1")]
        g, _ = self.gate(tasks, self.stats(agent=2, muse=2, agent_busy=2), default_model="agent",
                         any_models=self.POOL)
        self.assertEqual((g(), g.pick), (None, "q1"))
        # labelled leases of the pool's roles count too: 2 unlabelled + 1 muse + 1 agent fill the 4 slots
        full = tasks + [PerModel.leased_muse("m0"), dict(leased("a0"), labels={"model": "agent"})]
        g, c = self.gate(full, self.stats(agent=2, muse=2, agent_busy=2, muse_busy=2), any_models=self.POOL)
        self.assertEqual((g(), g.pick, c.said),
                         ("4 task(s) running for 4 agent+agent-muse slot(s) online (1 per slot)", None, ["r-1"]))
        # a labelled lease of a role outside the pool does not count
        other = dict(leased("o0"), labels={"model": "other"})
        st = self.stats(agent=2, muse=1, agent_busy=2)
        st["model_slots"]["other"] = {"slots": 1, "busy": 1}
        st["node_roles"].append({"roles": {"other": 1}, "nodes": 1, "busy": 1, "paused": False})
        st["nodes"]["slots"] += 1
        g, _ = self.gate(tasks + [other], st, any_models=self.POOL)
        self.assertEqual((g(), g.pick), (None, "q1"))

    def test_a_labelled_task_counts_against_its_own_role(self):
        # the pool has room, but the muse slots are taken by muse tasks: a muse task waits
        tasks = [leased("d1"), PerModel.leased_muse("m0"), PerModel.leased_muse("m1"), PerModel.muse("mq")]
        on_agent = {"task_role": lambda t: "agent" if t["id"].startswith("d") else None}
        g, _ = self.gate(tasks, self.stats(agent=4, muse=2, agent_busy=1, muse_busy=2), any_models=self.POOL,
                         **on_agent)
        self.assertEqual((g(), g.pick), ("2 task(s) running for 2 agent-muse slot(s) online (1 per slot)", None))
        # unlabelled tasks pinned to agent, one more than its slots, do not hold back the free muse slot: the pool
        # counts agent's at most its 2 (the third waits at the gateway), so q1 (first in claim order) and mq have room
        tasks = [leased(f"d{i}") for i in range(3)] + [PerModel.leased_muse("m0"), task("q1", seq=1),
                                                       PerModel.muse("mq", seq=2)]
        g, _ = self.gate(tasks, self.stats(agent=2, muse=2), any_models=self.POOL, **on_agent)
        self.assertEqual((g(), g.pick), (None, "q1"))
        g, _ = self.gate([t for t in tasks if t["id"] != "q1"], self.stats(agent=2, muse=2), any_models=self.POOL,
                         **on_agent)
        self.assertEqual((g(), g.pick), (None, "mq"))
        # their role not known: they may run on muse, so the muse task waits too (the reason: the first, q1)
        g, _ = self.gate(tasks, self.stats(agent=2, muse=2), any_models=self.POOL)
        self.assertEqual((g(), g.pick), ("4 task(s) running for 4 agent+agent-muse slot(s) online (1 per slot)", None))
        # and it is judged the same without the setting (per model, as before)
        g, _ = self.gate(tasks, self.stats(agent=3, muse=2), default_model="agent")
        self.assertEqual((g(), g.pick), (None, "mq"))

    def test_choosing_the_role(self):
        st = self.stats(agent=3, muse=2, agent_busy=2, muse_busy=0)
        self.assertEqual(G.free_roles(st, self.POOL), [(self.MUSE, 2), ("agent", 1)])
        self.assertEqual(G.free_roles(self.stats(agent=2, muse=2, agent_busy=1, muse_busy=1), self.POOL),
                         [("agent", 1), (self.MUSE, 1)])                                   # a tie: the order given
        full = self.stats(agent=2, muse=1, agent_busy=2, muse_busy=1)
        self.assertEqual(G.free_roles(full, self.POOL), [])
        self.assertEqual(G.free_roles(full, self.POOL, only_free=False), [("agent", 0), (self.MUSE, 0)])
        self.assertEqual(G.free_roles({"nodes": {"slots": 3}}, self.POOL), [])             # an older gateway
        g, _ = self.gate([task("q1")], st, any_models=self.POOL)
        self.assertEqual(g.choose_role({}), self.MUSE)                                     # none read yet: read now
        g()
        self.assertEqual(g.pick, "q1")
        self.assertEqual(g.choose_role(task("q1")), self.MUSE)                             # the last call's stats
        self.assertEqual(g.choose_role(PerModel.muse("m")), self.MUSE)                     # a label: its own
        lab = task("a")
        lab["labels"]["model"] = "agent"
        self.assertEqual(g.choose_role(lab, self.stats(agent=1, muse=4, agent_busy=1)), "agent")
        self.assertEqual(g.choose_role(task("q2"), self.stats(agent=4, muse=2, agent_busy=1, muse_busy=2)), "agent")
        self.assertEqual(g.choose_role(task("q3"), full), "agent")                         # none free: the first least busy
        self.assertEqual(g.choose_role(task("q1"), full), self.MUSE)                       # chosen before: kept
        g, _ = self.gate([task("q1")], st, default_model="agent")
        g()
        self.assertIsNone(g.choose_role(task("q1")))                                       # no pool: the runner's default

    def test_spare_capacity_of_the_pool(self):
        tasks = [leased("d1"), PerModel.leased_muse("m0"), task("q1"), PerModel.muse("mq")]
        st = lambda: self.stats(agent=2, muse=2, agent_busy=1, muse_busy=1)
        cap = lambda **kw: G.spare_capacity(FakeList(tasks), st, clock=Clock(), **kw)
        self.assertEqual(cap(any_models=self.POOL), {"free": 2, "queued": 2, "slots": 4})
        self.assertEqual(cap(default_model="agent"), {"free": 1, "queued": 1, "slots": 2})   # as before
        # an unlabelled task whose role is not known counts against muse too; known to run on agent, it does not
        self.assertEqual(cap(model=self.MUSE, any_models=self.POOL), {"free": 0, "queued": 2, "slots": 2})
        self.assertEqual(cap(model=self.MUSE, any_models=self.POOL, task_role=lambda t: "agent"),
                         {"free": 1, "queued": 1, "slots": 2})

    def test_nodes_serving_both_roles_count_once(self):
        # 2 nodes with 1 slot each serve both roles: model_slots lists 2 under each, the nodes 2 in all
        shared = {"nodes": {"slots": 2, "busy": 2}, "model_slots": {"agent": {"slots": 2, "busy": 2},
                                                                   self.MUSE: {"slots": 2, "busy": 2}}}
        g, _ = self.gate([leased("d1"), leased("d2"), task("q1")], shared, any_models=self.POOL)
        self.assertEqual(g(), "2 task(s) running for 2 agent+agent-muse slot(s) online (1 per slot)")
        self.assertEqual(G.spare_capacity(FakeList([leased("d1"), task("q1")]), lambda: dict(shared, nodes={"slots": 2,
                         "busy": 1}), any_models=self.POOL, clock=Clock()), {"free": 1, "queued": 1, "slots": 2})

    @staticmethod
    def shared_stats():
        """Node A serves both roles with 1 slot (1 request in flight), node B an unrelated role with 1 slot."""
        return {"nodes": {"slots": 2, "busy": 1},
                "model_slots": {"agent": {"slots": 1, "busy": 1}, PerModel.MUSE: {"slots": 1, "busy": 1},
                                "deep": {"slots": 1, "busy": 0}}}

    def test_a_shared_slot_is_not_counted_twice(self):
        # one pooled task leased on A: the pool's one distinct slot is taken (0.5.4 counted 2, capped at the nodes')
        tasks = [leased("d1"), task("q1")]
        g, _ = self.gate(tasks, self.shared_stats(), any_models=self.POOL)
        self.assertEqual((g(), g.pick), ("1 task(s) running for 1 agent+agent-muse slot(s) online (1 per slot)", None))
        # the same from a gateway that groups the nodes by role
        st = dict(self.shared_stats(), node_roles=[
            {"roles": {"agent": 1, self.MUSE: 1}, "nodes": 1, "busy": 1, "paused": False},
            {"roles": {"deep": 1}, "nodes": 1, "busy": 0, "paused": False}])
        g, _ = self.gate(tasks, st, any_models=self.POOL)
        self.assertEqual((g(), g.pick), ("1 task(s) running for 1 agent+agent-muse slot(s) online (1 per slot)", None))
        self.assertEqual(G.spare_capacity(FakeList(tasks), lambda: st, any_models=self.POOL, clock=Clock()),
                         {"free": 0, "queued": 1, "slots": 1})

    def test_pool_slots_from_node_groups(self):
        groups = [{"roles": {"agent": 1}, "nodes": 2, "busy": 1, "paused": False},
                  {"roles": {self.MUSE: 1}, "nodes": 1, "busy": 0, "paused": False},
                  {"roles": {"deep": 3, "agent": 1}, "nodes": 1, "busy": 3, "paused": False},   # agent: 1 of its 3
                  {"roles": {self.MUSE: 2}, "nodes": 1, "busy": 0, "paused": True}]             # paused: none
        st = {"nodes": {"slots": 9, "busy": 4}, "node_roles": groups,
              "model_slots": {"agent": {"slots": 3, "busy": 2}, self.MUSE: {"slots": 3, "busy": 0},
                              "deep": {"slots": 3, "busy": 3}}}
        self.assertEqual(G.pool_nodes(st, G.model_slots(st), ("agent", self.MUSE)), {"slots": 4, "busy": 2})
        self.assertEqual(G.free_roles(st, self.POOL), [("agent", 1), (self.MUSE, 1)])   # muse: the paused node left out
        # without the groups: the safe lower bound, the pool's largest role (a roleless model's slots may be the rest)
        del st["node_roles"]
        self.assertEqual(G.pool_nodes(st, G.model_slots(st), ("agent", self.MUSE)), {"slots": 3, "busy": 2})

    def test_an_unlabelled_lease_holds_a_labelled_roles_slot(self):
        # one agent node and one muse node; an unlabelled task leased, its role not known; an agent task queued
        st = self.stats(agent=1, muse=1, agent_busy=0, muse_busy=0)
        agent = task("a1")
        agent["labels"]["model"] = "agent"
        tasks = [leased("d1"), agent]
        g, _ = self.gate(tasks, st, any_models=self.POOL)
        self.assertEqual((g(), g.pick), ("1 task(s) running for 1 agent slot(s) online (1 per slot)", None))
        # its role known from the task list (a label of the project's own, say; the list has no spec): muse
        child = dict(leased("d1"), labels={"runs-on": self.MUSE})
        g, _ = self.gate([child, agent], st, any_models=self.POOL,
                         task_role=lambda t: (t.get("labels") or {}).get("runs-on"))
        self.assertEqual((g(), g.pick), (None, "a1"))
        # or from this gate: chosen for it, or said by the runner
        g, _ = self.gate(tasks, st, any_models=self.POOL)
        g.note_role("d1", self.MUSE)
        self.assertEqual((g(), g.pick), (None, "a1"))
        g, _ = self.gate(tasks, st, any_models=self.POOL)
        g.note_role("d1", "agent")
        self.assertEqual(g(), "1 task(s) running for 1 agent slot(s) online (1 per slot)")
        # a task no longer queued or leased loses its pin
        g, c = self.gate(tasks, st, any_models=self.POOL)
        g.note_role("gone", "agent")
        g()
        self.assertNotIn("gone", g.chosen)
        # default behaviour: without any_models, an unlabelled lease counts against the default model only
        g, _ = self.gate(tasks, st, default_model=self.MUSE)
        self.assertEqual((g(), g.pick), (None, "a1"))

    def test_choose_role_counts_leases_still_starting_up(self):
        # two unlabelled tasks this gate put on muse, leased, no request in flight at the gateway yet
        st = self.stats(agent=1, muse=2, agent_busy=0, muse_busy=0)
        tasks = [leased("d1"), leased("d2"), task("q1")]
        g, _ = self.gate(tasks, st, any_models=self.POOL)
        g.note_role("d1", self.MUSE)
        g.note_role("d2", self.MUSE)
        g()
        self.assertEqual(g.pick, "q1")
        self.assertEqual(g.choose_role(task("q1")), "agent")       # by the stats alone: muse, 2 free
        self.assertEqual(g.chosen["q1"], "agent")

    def test_paused_nodes_and_offline_pins(self):
        paused = {"nodes": {"slots": 2, "busy": 1}, "model_slots": {"agent": {"slots": 1, "busy": 1},
                                                                   self.MUSE: {"slots": 1, "busy": 0}},
                  "node_roles": [{"roles": {"agent": 1}, "nodes": 1, "busy": 1, "paused": False},
                                 {"roles": {self.MUSE: 1}, "nodes": 1, "busy": 0, "paused": True}]}
        # one role of the pool listed, its only node paused: no slot, though model_slots counts it
        only = {"nodes": {"slots": 1}, "model_slots": {self.MUSE: {"slots": 1, "busy": 0}},
                "node_roles": [{"roles": {self.MUSE: 1}, "nodes": 1, "busy": 0, "paused": True}]}
        g, _ = self.gate([task("q1")], only, any_models=self.POOL)
        self.assertEqual((g(), g.pick), ("no agent-muse slots online (1 per slot)", None))
        self.assertEqual(G.spare_capacity(FakeList([task("q1")]), lambda: only, any_models=self.POOL, clock=Clock()),
                         {"free": 0, "queued": 1, "slots": 0})
        # a full role and a paused-only one tie at 0 free: the role that has slots first, whatever the order given
        g, _ = self.gate([task("q1")], paused, any_models=[self.MUSE, "agent"])
        self.assertEqual(g.choose_role(task("q1")), "agent")
        # a pin to a role with no usable slot (paused, or offline) is chosen again
        g, _ = self.gate([task("q1")], paused, any_models=self.POOL)
        g.note_role("q1", self.MUSE)
        self.assertEqual(g.choose_role(task("q1")), "agent")
        g.note_role("q2", "gone")
        self.assertEqual(g.choose_role(task("q2")), "agent")

    def test_a_pool_role_task_is_judged_by_the_pool_too(self):
        # one node with one slot serves both roles; an agent lease holds it: a muse task waits
        st = {"nodes": {"slots": 1, "busy": 1}, "model_slots": {"agent": {"slots": 1, "busy": 1},
                                                               self.MUSE: {"slots": 1, "busy": 1}},
              "node_roles": [{"roles": {"agent": 1, self.MUSE: 1}, "nodes": 1, "busy": 1, "paused": False}]}
        tasks = [dict(leased("a0"), labels={"model": "agent"}), PerModel.muse("mq")]
        g, _ = self.gate(tasks, st, any_models=self.POOL)
        self.assertEqual((g(), g.pick), ("1 task(s) running for 1 agent+agent-muse slot(s) online (1 per slot)", None))
        # the same lease unlabelled, pinned to agent by this gate
        g, _ = self.gate([leased("a0"), PerModel.muse("mq")], st, any_models=self.POOL)
        g.note_role("a0", "agent")
        self.assertEqual(g(), "1 task(s) running for 1 agent+agent-muse slot(s) online (1 per slot)")
        # without any_models: per model, as before
        g, _ = self.gate(tasks, st)
        self.assertEqual((g(), g.pick), (None, "mq"))

    def test_a_pin_is_dropped_when_another_worker_leases_the_task(self):
        st = self.stats(agent=1, muse=1)
        mine = dict(leased("d1"), lease={"since": "2026-11-14T19:30:00Z", "worker": "r-1"})
        other = dict(leased("d1"), lease={"since": "2026-11-14T19:30:00Z", "worker": "r-2"})
        for t, kept in ((mine, True), (other, False)):
            g, _ = self.gate([t], st, any_models=self.POOL)
            g.note_role("d1", self.MUSE)
            g()
            self.assertEqual("d1" in g.chosen, kept)

    def test_node_groups_by_requests_in_flight(self):
        # two like nodes, one with 2 requests in flight on its 3-slot model: the gateway lists them apart, and the
        # pool (one agent slot each) has the idle node's slot free
        groups = [{"roles": {"agent": 1, "deep": 3}, "nodes": 1, "busy": 2, "paused": False},
                  {"roles": {"agent": 1, "deep": 3}, "nodes": 1, "busy": 0, "paused": False}]
        st = {"nodes": {"slots": 6, "busy": 2}, "node_roles": groups,
              "model_slots": {"agent": {"slots": 2, "busy": 1}, "deep": {"slots": 6, "busy": 2}}}
        self.assertEqual(G.pool_nodes(st, G.model_slots(st), ("agent", self.MUSE)), {"slots": 2, "busy": 1})
        # a group of several alike nodes: each as busy as the others
        st["node_roles"] = [{"roles": {"agent": 1, "deep": 3}, "nodes": 2, "busy": 4, "paused": False}]
        self.assertEqual(G.pool_nodes(st, G.model_slots(st), ("agent", self.MUSE)), {"slots": 2, "busy": 2})

    def test_choose_role_reads_the_stats_when_the_gate_did_not(self):
        st = self.stats(agent=2, muse=2, agent_busy=2)
        g, _ = self.gate([task("q1")], st, any_models=self.POOL, per_slot=None)
        g()
        self.assertEqual(g.choose_role(task("q1")), self.MUSE)


class Epoch(unittest.TestCase):
    def test_gateway_times(self):
        self.assertEqual(G.epoch("2026-11-14T20:00:00Z"), NOW)
        self.assertAlmostEqual(G.epoch("2026-11-14T21:00:00.25+01:00"), NOW + 0.25)
        for none in (None, "", "yesterday", "2026-11-14 20:00:00"):
            self.assertEqual(G.epoch(none), 0.0)


if __name__ == "__main__":
    unittest.main()
