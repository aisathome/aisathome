# SPDX-License-Identifier: Apache-2.0
"""A queue worker's slot gate: whether it may claim another task that uses the model, and which task.

The model slots are the gateway's: `nodes.slots` of its public /v1/stats is what a runner may size its work by.
The gate is the runners' own accounting against them, not a reservation on a node. It is a `worker.Worker`
`gate` (a reason to wait, else None) that also picks the task to claim (`pick`, claimed by id through
`Picking`):

    gate = SlotGate(client, per_slot=1, worker="host-1", kinds=["my-kind"], uses_model=..., runnable=...)
    w = Worker(Picking(client, gate), "host-1", state, child, gate=gate, claim_lock=state / "claim.lock")

Model slots (`per_slot`): no new model task while the project has as many leased model tasks as `per_slot` times
the model slots online (`per_slot` None: no limit). A task given back and still held for its worker counts as
running (that worker resumes it without asking). Tasks that run no model (`uses_model(task)` false: a project's
own check or submission, say) neither count nor wait: while the slots are full, or the memory gate says no, the
gate picks the first queued task of that sort instead. /v1/stats unreadable (or cut short): no slot limit this
time (logged), as a worker without the gate; the memory gate still applies. The task list unreadable: OSError, which
the worker logs before claiming as without a gate.

The task list: the gate reads the project's queued and leased tasks only, and asks the gateway for those
(`LIVE_STATES`), not for the finished ones, which it never looks at and which only grow in number. A gateway that
sent the other states too would change nothing: every count and the pick go by a task's `state`. A client of
one's own whose `list()` takes no `state` is asked for the whole list, as before (`live_tasks`).

Waiting is demand (`waiting_s`): the gateway asks a connector for pilots (GPU nodes made on demand) for the
sessions its project's workers could run, counting a worker it has seen claim, renew a lease, or say it waits. A
worker held back here claims nothing, so while the gate waits for a model slot (the slots, or the idle-release
ceiling; the memory gate allowing a session, and a model task queued that this worker could claim) it says so:
`client.waiting(worker)`, a claim with `waiting` that leases nothing, at most every `waiting_s` seconds (default
60, the worker's poll; the gateway counts a worker for 5 minutes). Without it the slots online would cap the
sessions the gateway sees at those they already serve, and no pilot would be asked for while any GPU is online.
Not when the gate lets the worker claim (the claim says it), nor when it waits for anything else. A refusal or
an unreachable gateway is logged (each problem once in a row) and changes nothing of the gate's answer. A client without `waiting`,
`worker` "" or `waiting_s` None: never said.

No model slots online (`bootstrap`, off by default): before a gateway counted waiting workers it asked for a pilot
only for the workers it had seen claim or holding a lease, so a gate that waits for a slot before it claims would
wait for good where pilots are the only GPUs. With `bootstrap` N >= 1 and `nodes.slots` 0 the gate still lets a
model task be claimed while the project's leased (and held) model tasks are fewer than N. That lease is the demand
as well; the task's first model request waits for the pilot as long as the gateway queues it (the project's queue
timeout). The default, 0, waits for a slot (and says it waits). The memory gate still applies. /v1/stats
unreadable is not 0 slots.

Idle release (`idle_s`): a leased model task counts against the slots only while it uses the model
(`holds_slot`), from the task list's `live` record of its model calls:
  (a) it has no live record of this lease yet (start-up: no `live`, or a `live.updated_at` before the lease's
      `since`, a continued try), for at most `startup_s` of the lease, so a try resumed after its model work does
      not hold the slot to its end;
  (b) a model request of it is in flight (`live.in_flight` > 0); or
  (c) its last request ended less than `idle_s` seconds ago (`live.updated_at`).
So a task in a long stretch with no model request (its own checks, say) frees its slot for the next task. The
gateway reports `live` (with `in_flight`) only for a project with a public queue and requests that name their
task: a project without that leaves every leased task counted, so a task is never taken for idle without the
field. A hard ceiling stays: no new model task while the leased (and held) model tasks reach
`max_per_slot` (or `per_slot`, if larger) times the slots. The runner's clock is compared with the gateway's
`updated_at`. `idle_s` None: every leased model task counts, and no ceiling beyond `per_slot`.

Memory (`memory`, e.g. `MemoryGate`): a callable giving a reason to claim no new model task, or None.

The pick: the first queued task, in the gateway's claim order (requeued first, then its campaign's `priority`,
higher first, then `order`, then creation, `seq`; `claim_key`), of the worker's `kinds`, not held for another worker, not skipped by this worker (`skip`: task id to
the time until which it is left alone, e.g. after the worker gave it back as one it cannot run), and that this
release can run (`runnable(task)`: None, or why not). Always claimed by id: a claim left to the gateway can land
on a task this release cannot run when another host took the first one meanwhile. A claim by id that another
worker won is answered 409, and the worker asks again at its next poll.

Per model: a gateway that serves more than one model lists per role the slots of the nodes that serve it
(/v1/stats `model_slots`, role -> {"slots", "busy"}). A task names its model in its public label `model` (a role,
e.g. `agent-muse`; none: `default_model`, the model the runner's tasks use by default, if given). A task whose model
is listed is counted against that model's slots, with only that model's leased and held tasks (the same rules:
`per_slot`, idle release, the ceiling, `bootstrap`); a task whose model is not listed (no `model` label and no
`default_model`, a model no node online serves, or stats without `model_slots`, an older gateway) against every
model slot online and every model task, as before. The pick is the first queued task in claim order whose own
model has room, so a free node of a second model is used while the default model's slots are full. When no task
can be claimed the gate's reason is the first blocked task's; it says it waits (above) when one of them waits for
its model's slots. Two models (roles) served by the same nodes are counted as separate pools, so tasks naming
each could together lease more than those nodes' slots: name a model for tasks whose model has nodes of its own.

Either model (`any_models`, a list of roles; default None, as before): a task without a `model` label that may run on
any of these roles is counted against their combined slots, with every model task of those roles (labelled or not);
two or more of them listed in `model_slots` make the pool (its slots and busy added up, at most the gateway's
`nodes` totals, since a node serving two of the roles lists its slots under each), one alone is that role, none
falls back to `default_model`. A labelled task still counts against its own role, with that role's labelled tasks only (an
unlabelled task's role is chosen at claim time and is not in the task list). The runner picks the role for an
unlabelled task it claims with `choose_role` (the pool's role with the most free slots in the last stats read;
`free_roles` ranks them from any stats) and pins it for that task.

`spare_capacity` counts alike for a project that sizes its next tasks by the room left (`model`: per model;
`any_models`: an unlabelled next task against the pool).

The clock (`clock.time`), the stats (`stats`) and the log are parameters, for tests. Standard library only.
"""
from __future__ import annotations

import http.client
import json
import re
import sys
import time
import urllib.request
from collections.abc import Callable
from datetime import datetime
from pathlib import Path

from .queue import DEFAULT_LEASE_S, error_text, safe_text

STARTUP_S = 300.0              # idle release: a leased task with no model request ended in its lease holds its slot so long
MAX_PER_SLOT = 2               # idle release: the ceiling of leased model tasks per model slot
WAITING_S = 60.0               # a worker waiting for a model slot says so at most this often (the gateway counts it 5 min)
LIVE_STATES = "queued,leased"  # the states the gate and spare_capacity read: the task list is asked for these only


def epoch(ts) -> float:
    """A gateway time (RFC 3339, any fraction, Z or an offset) in seconds since the epoch; 0 for none."""
    if not ts:
        return 0.0
    m = re.match(r"^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(\.\d+)?(Z|[+-]\d\d:\d\d)$", str(ts))
    if not m:
        return 0.0
    frac = float(m.group(2) or 0)
    return datetime.fromisoformat(m.group(1) + ("+00:00" if m.group(3) == "Z" else m.group(3))).timestamp() + frac


def get_json(url: str, timeout: float = 15, user_agent: str = "aisathome-harness") -> dict:
    """A public GET (no key), e.g. the gateway's /v1/stats."""
    with urllib.request.urlopen(urllib.request.Request(url, headers={"User-Agent": user_agent}), timeout=timeout) as r:
        return json.loads(r.read())


def live_tasks(client):
    """The client's reply to a list of the queued and leased tasks, (status, body). A client whose `list` takes
    no `state` (one of a project's own, from before the gate asked for states) is asked for the whole list."""
    try:
        return client.list(state=LIVE_STATES)
    except TypeError:
        return client.list()


def holds_slot(t: dict, now: float, idle_s: float | None, inflight_known: bool = False,
               startup_s: float = STARTUP_S) -> bool:
    """Whether a leased model task (a list entry) holds a model slot at `now` (idle release, see the top). idle_s None:
    always. Else only with a model request in flight, within idle_s of its last one's end, or while it starts up: no
    request of this lease has ended yet (no `live`, or a `live.updated_at` before the lease's `since`, a continued try)
    and the lease is younger than startup_s. A `live` without `in_flight`: always. A task with no `live` at all counts
    as starting up only when `inflight_known` (some leased task's `live` has `in_flight`, so the gateway counts this
    project's calls); otherwise always (the gateway counts calls only for a project with a public queue)."""
    if idle_s is None:
        return True
    since = epoch((t.get("lease") or {}).get("since"))

    def starting() -> bool:
        return not since or now - since < startup_s

    live = t.get("live")
    if not isinstance(live, dict):
        return starting() if inflight_known else True   # no request ended yet; calls not counted: always
    if "in_flight" not in live:
        return True                     # a record without the in-flight count
    try:
        if int(live.get("in_flight") or 0) > 0:
            return True
    except (TypeError, ValueError):
        return True
    last = epoch(live.get("updated_at"))
    if not last or last < since:
        return starting()               # none ended in this lease yet (a continued try's last one was in the lease before)
    return now - last < idle_s


def inflight_known(tasks: list[dict]) -> bool:
    """Whether the gateway counts model calls in flight: some leased task's `live` has `in_flight`."""
    return any(isinstance(t.get("live"), dict) and "in_flight" in t["live"] for t in tasks if t.get("state") == "leased")


def held_for_other(t: dict, worker: str, now: float) -> bool:
    """The gateway's heldFor: a task that came back waits for its last worker until prefer_until."""
    return bool(t.get("prefer_worker")) and t.get("prefer_worker") != worker and epoch(t.get("prefer_until")) > now


def every_task(t: dict) -> bool:
    """The default `uses_model`: every task takes a model slot."""
    return True


def any_task(t: dict) -> str | None:
    """The default `runnable`: this release runs every task."""
    return None


def _stderr(msg: str):
    print(msg, file=sys.stderr, flush=True)


# ----------------------------------------------------------------------------- memory

def meminfo(path: str = "/proc/meminfo") -> dict:
    """/proc/meminfo in GB (kB / 2**20)."""
    out = {}
    try:
        for line in Path(path).read_text().splitlines():
            k, _, v = line.partition(":")
            if v.split():
                out[k.strip()] = int(v.split()[0]) / 2**20
    except (OSError, ValueError):
        pass
    return out


def private_gb(m: dict) -> float:
    """The machine's memory that the page cache cannot have: processes' anonymous pages, shared memory (tmpfs,
    containers' /dev/shm), the kernel's own unreclaimable slab, page tables and stacks."""
    return sum(m.get(k, 0.0) for k in ("AnonPages", "Shmem", "SUnreclaim", "PageTables", "KernelStack"))


class MemoryGate:
    """A reason to claim no new model task while MemTotal - private memory - `reserve` leaves less than `session` GB
    (one more session); None otherwise, or when it is off (session 0) or /proc/meminfo is unreadable. `reserve` is
    the page cache a host's tasks need kept warm (a toolchain's working set, say): MemAvailable is no measure of
    this, since it counts those cached pages as free."""

    def __init__(self, session_gb: float, reserve_gb: float = 0.0, read=meminfo):
        self.session, self.reserve, self.read = float(session_gb), float(reserve_gb), read

    def __call__(self) -> str | None:
        if self.session <= 0:
            return None
        m = self.read()
        if not m.get("MemTotal"):
            return None
        left = m["MemTotal"] - private_gb(m) - self.reserve
        if left >= self.session:
            return None
        return (f"memory: {private_gb(m):.1f} GB private of {m['MemTotal']:.1f} leaves {left:.1f} GB beside the page "
                f"cache's {self.reserve:.1f}, a session needs {self.session:.1f}")


# ----------------------------------------------------------------------------- the gate

def task_model(t: dict) -> str | None:
    """The model a task asks for: its public label `model` (a role nodes announce, e.g. `agent-muse`), or None
    (the runner's default model)."""
    m = (t.get("labels") or {}).get("model") if isinstance(t.get("labels"), dict) else None
    return m if isinstance(m, str) and m else None


def model_slots(st) -> dict[str, dict] | None:
    """The stats' per-model slot counts (`model_slots`: role -> {"slots", "busy"}), or None from a gateway that
    has none (or stats not read)."""
    m = (st or {}).get("model_slots") if isinstance(st, dict) else None
    if not isinstance(m, dict):
        return None
    return {k: v for k, v in m.items() if isinstance(k, str) and isinstance(v, dict)}


ModelKey = str | tuple[str, ...] | None


def model_pool(roles: dict[str, dict] | None, any_models: list[str] | None) -> ModelKey:
    """The roles of `any_models` the stats list (`roles`), in the order given: a tuple of two or more (the pool), the
    one role listed, or None (no pool: `default_model` applies)."""
    if roles is None or not any_models:
        return None
    pool = tuple(r for r in dict.fromkeys(any_models) if r in roles)
    return pool if len(pool) > 1 else (pool[0] if pool else None)


def model_key(t: dict, roles: dict[str, dict] | None, default_model: str | None = None,
              any_models: list[str] | None = None) -> ModelKey:
    """The model whose slots t is counted against (see "Per model" and "Either model" at the top): its label `model`
    when the stats count that model's slots (`roles`, from `model_slots`); without the label, the pool of
    `any_models` (a tuple of roles) or its one listed role, else `default_model` when listed; else None, every model
    slot online and every model task, as from a gateway without per-model counts."""
    if roles is None:
        return None
    m = task_model(t)
    if m is None:
        pool = model_pool(roles, any_models)
        if pool is not None:
            return pool
        m = default_model
    return m if m in roles else None


def pool_nodes(st, roles: dict[str, dict], pool: tuple[str, ...]) -> dict[str, int]:
    """A pool's {"slots", "busy"}: its roles' counts added up, at most the gateway's totals (`nodes`): a node that
    serves two of the roles lists its slots under each, and may run only its own slots at once."""
    nodes = (st or {}).get("nodes") or {} if isinstance(st, dict) else {}
    out = {}
    for f in ("slots", "busy"):
        n = sum(int(roles[r].get(f) or 0) for r in pool)
        total = int(nodes.get(f) or 0)
        out[f] = min(n, total) if total > 0 else n
    return out


def counts_for(key: ModelKey, k: ModelKey) -> bool:
    """Whether a task whose key is `key` is counted in model k's pool: the same key, or (k a pool) a role of it."""
    return key == k or (isinstance(k, tuple) and isinstance(key, str) and key in k)


def free_roles(st, roles: list[str], only_free: bool = True) -> list[tuple[str, int]]:
    """The roles of `roles` the stats list in `model_slots`, with their free slots (slots less busy, the gateway's
    count over every project), most free first (a tie: in the order given); `only_free`: those with a slot free."""
    listed = model_slots(st) or {}
    out = []
    for r in dict.fromkeys(roles):
        if r in listed:
            try:
                out.append((r, int(listed[r].get("slots") or 0) - int(listed[r].get("busy") or 0)))
            except (TypeError, ValueError):
                continue
    out.sort(key=lambda rf: -rf[1])       # stable: ties keep the order given
    return [rf for rf in out if rf[1] > 0] if only_free else out


def claim_key(t: dict) -> tuple:
    """A queued task's place in the gateway's claim order (gateway/tasks_priority.go): requeued first, then its
    campaign's `priority` (higher first; none listed: 0), then
    `order` (lower first), then creation (`seq`)."""
    return (not t.get("requeued"), -int(t.get("priority") or 0), int(t.get("order") or 0), int(t.get("seq") or 0))


class SlotGate:
    """The worker's gate (worker.Worker `gate`, see the top): a reason to wait, else None, and the task to claim in
    `pick`. `client` needs `list` (and `gateway` for the default `stats`)."""

    def __init__(self, client, per_slot: int | None, stats: Callable[[], dict] | None = None, clock=time,
                 worker: str = "", kinds: list[str] | None = None, runnable: Callable[[dict], str | None] | None = None,
                 memory: Callable[[], str | None] | None = None, idle_s: float | None = None,
                 max_per_slot: int = MAX_PER_SLOT, startup_s: float = STARTUP_S,
                 uses_model: Callable[[dict], bool] | None = None, log: Callable[[str], None] = _stderr,
                 bootstrap: int = 0, waiting_s: float | None = WAITING_S, default_model: str | None = None,
                 any_models: list[str] | None = None):
        if per_slot is not None and per_slot < 1:
            raise ValueError("per_slot: a whole number >= 1")
        if not isinstance(bootstrap, int) or bootstrap < 0:
            raise ValueError("bootstrap: a whole number >= 0")
        if idle_s is not None and not idle_s >= 0:
            raise ValueError("idle_s: seconds >= 0")
        if idle_s is not None and max_per_slot < 1:
            raise ValueError("max_per_slot: a whole number >= 1")
        if not startup_s >= 0:
            raise ValueError("startup_s: seconds >= 0")
        if waiting_s is not None and not waiting_s >= 0:
            raise ValueError("waiting_s: seconds >= 0")
        if any_models is not None and (isinstance(any_models, str)
                                       or not all(isinstance(r, str) and r for r in any_models)):
            raise ValueError("any_models: a list of role names")
        self.c, self.per_slot, self.clock = client, per_slot, clock
        self.idle_s, self.max_per_slot, self.startup_s = idle_s, max_per_slot, startup_s
        self.stats = stats or (lambda: get_json(client.gateway + "/v1/stats"))
        self.worker, self.kinds = worker, kinds
        self.runnable = runnable or any_task
        self.uses_model = uses_model or every_task
        self.memory, self.log, self.bootstrap = memory, log, bootstrap
        self.pick: str | None = None
        self.skip: dict[str, float] = {}
        self.waiting_s = waiting_s
        self.default_model = default_model or None
        self.any_models = list(any_models) if any_models else None
        self.last_stats: dict | None = None      # the stats the last call read (choose_role), None if unread
        self.waited_at: float | None = None      # when this worker last said it waits (clock.time())
        self._waiting_said = ""                  # the last waiting problem logged (each said once in a row)

    def __call__(self) -> str | None:
        self.pick = None
        code, body = live_tasks(self.c)
        if code != 200:
            raise OSError(f"list: HTTP {code}")
        now = self.clock.time()
        tasks = body.get("tasks") or []
        uses_model = self.uses_model
        try:
            st = self.stats() if self.per_slot else None
        except (OSError, ValueError, http.client.HTTPException) as e:  # the slot limit unknown: as without the gate
            st = None
            self.log(f"gate: /v1/stats unreadable ({type(e).__name__}); no slot limit this time")
        self.last_stats = st if isinstance(st, dict) else None
        roles = model_slots(st)
        verdicts: dict[ModelKey, tuple[str | None, bool]] = {}

        def judged(t: dict) -> tuple[str | None, bool]:
            """The slots' (or the ceiling's) reason to claim no new task of t's model, and whether the bootstrap
            lets one be claimed anyway (see the top); (None, False) without stats."""
            k = self._model_key(t, roles)
            if k not in verdicts:
                verdicts[k] = self._judge(k, roles, st, tasks, now) if st is not None else (None, False)
            return verdicts[k]

        mem: list[str | None] = []

        def memory() -> str | None:
            if self.memory is None:
                return None
            if not mem:
                mem.append(self.memory())
            return mem[0]

        self.skip = {k: v for k, v in self.skip.items() if v > now}
        queue = sorted((t for t in tasks if t.get("state") == "queued" and (not self.kinds or t.get("kind") in self.kinds)
                        and not held_for_other(t, self.worker, now)),
                       key=claim_key)
        ok = [t for t in queue if t.get("id") not in self.skip and self.runnable(t) is None]
        if not ok:
            why = judged({})[0] or memory()     # the default model's slots, then the memory gate
            if why is not None:
                return why
            if not queue:
                return None             # nothing queued: the claim says so (204)
            return f"{len(queue)} queued task(s), none this release can run (e.g. {queue[0].get('id')}: " \
                   f"{self.runnable(queue[0]) or 'skipped here'})"
        first_why, slot_wait = None, False
        for t in ok:                    # the first in claim order whose model has room (tasks without a model: always)
            if not uses_model(t):
                self.pick = t["id"]     # always by id (see the top)
                return None
            why, boot = judged(t)
            if why is not None and boot:
                why = memory()
                if why is None:
                    self.log(f"gate: no model slots online; claiming a model task ({t.get('id')}) so the gateway "
                             f"sees the demand for one")
                    self.pick = t["id"]
                    return None
                first_why = first_why or why
                continue
            slot_wait = slot_wait or why is not None
            why = why or memory()
            if why is None:
                self.pick = t["id"]
                return None
            first_why = first_why or why
        if slot_wait and memory() is None:  # the slots (or the ceiling) say wait: the gateway hears it (see the top)
            self._say_waiting(now)
        return first_why

    def _model_key(self, t: dict, roles: dict[str, dict] | None) -> ModelKey:
        return model_key(t, roles, self.default_model, self.any_models)

    def choose_role(self, t: dict | None = None, st: dict | None = None) -> str | None:
        """The role to run task t on (see "Either model" at the top): its label `model` if it has one; else, with
        `any_models`, the role of those listed in the stats (`st`, default the last call's, read now if the last call
        read none) with the most free slots (none free: the least busy of them); else None (the runner's default
        model)."""
        m = task_model(t or {})
        if m is not None:
            return m
        if not self.any_models:
            return None
        if st is None and self.last_stats is None:
            try:
                st = self.stats()
            except (OSError, ValueError, http.client.HTTPException):
                st = None
        ranked = free_roles(st if st is not None else self.last_stats, self.any_models, only_free=False)
        return ranked[0][0] if ranked else None

    def _judge(self, k: ModelKey, roles: dict[str, dict] | None, st: dict, tasks: list[dict],
               now: float) -> tuple[str | None, bool]:
        """The slot count and the ceiling (see the top) for model k's tasks against its slots (k None: all; a tuple:
        the pool of those roles, their slots together)."""
        uses_model = self.uses_model
        if k is None:
            slots = int(((st or {}).get("nodes") or {}).get("slots") or 0)
            mine = [t for t in tasks if uses_model(t)]
            name = "model"
            what = "model slot(s)"
        else:
            slots = (pool_nodes(st, roles or {}, k)["slots"] if isinstance(k, tuple)
                     else int((roles or {}).get(k, {}).get("slots") or 0))
            mine = [t for t in tasks if uses_model(t) and counts_for(self._model_key(t, roles), k)]
            name = "+".join(k) if isinstance(k, tuple) else k
            what = f"{name} slot(s)"
        held = [t for t in mine if t.get("state") == "queued" and t.get("prefer_worker")
                and epoch(t.get("prefer_until")) > now]
        leased = [t for t in mine if t.get("state") == "leased"]
        known = inflight_known([t for t in tasks if uses_model(t)])   # the project's calls counted: any model's lease
        busy = len(held) + sum(holds_slot(t, now, self.idle_s, known, self.startup_s) for t in leased)
        idle = len(held) + len(leased) - busy
        cap = max(self.max_per_slot, self.per_slot)
        if busy >= slots * self.per_slot:
            none = f"no {name} slots online"
            why = (f"{busy} task(s) running for {slots} {what} online" if slots else none) + \
                f" ({self.per_slot} per slot)" + (f"; {idle} more leased, idle" if idle else "")
            return why, not slots and len(held) + len(leased) < self.bootstrap   # the demand for a pilot (see the top)
        if self.idle_s is not None and busy + idle >= slots * cap:
            return f"{busy + idle} model task(s) leased ({idle} idle) for {slots} {what} online (at most {cap} per slot)", False
        return None, False

    def _say_waiting(self, now: float):
        """Tell the gateway this worker waits for a model slot (see the top), at most every `waiting_s`."""
        say = getattr(self.c, "waiting", None)
        if say is None or not self.worker or self.waiting_s is None:
            return
        if self.waited_at is not None and now - self.waited_at < self.waiting_s:
            return
        self.waited_at = now
        try:
            code, body = say(self.worker)
        except (OSError, ValueError, http.client.HTTPException) as e:
            self._waiting_log(f"gate: could not say this worker waits for a slot (gateway unreachable: {type(e).__name__})")
            return
        except Exception as e:  # noqa: BLE001 - saying it waits never changes the gate's answer
            self._waiting_log(f"gate: could not say this worker waits for a slot ({type(e).__name__})")
            return
        if code in (200, 204):
            self._waiting_said = ""
        else:
            self._waiting_log(f"gate: saying this worker waits for a slot: HTTP {code} {safe_text(error_text(body), 200)}")

    def _waiting_log(self, msg: str):
        if msg != self._waiting_said:
            self._waiting_said = msg
            self.log(msg)


class Picking:
    """The worker's client with the gate's pick: a new claim takes the task the gate picked (by id), else the
    gateway's choice. Everything else is the client's."""

    def __init__(self, client, gate: SlotGate):
        self._c, self._gate = client, gate

    def __getattr__(self, k):
        return getattr(self._c, k)

    def claim(self, worker: str, lease_seconds: int = DEFAULT_LEASE_S, kinds: list[str] | None = None,
              task: str | None = None, **kw):
        if task is None and self._gate.pick:
            task, self._gate.pick = self._gate.pick, None
        return self._c.claim(worker, lease_seconds, kinds=kinds, task=task, **kw)


def spare_capacity(client, stats: Callable[[], dict], per_slot: int = 1, idle_s: float | None = None,
                   max_per_slot: int = MAX_PER_SLOT, startup_s: float = STARTUP_S,
                   uses_model: Callable[[dict], bool] | None = None, exclude: str | None = None,
                   clock=time, model: str | None = None, default_model: str | None = None,
                   any_models: list[str] | None = None) -> dict | None:
    """The model capacity a project's next tasks would meet, {"free", "queued", "slots"}, or None when it cannot be
    read. free = slots online (/v1/stats `nodes.slots`) x `per_slot`, less the larger of the gateway's busy nodes
    (`nodes.busy`) and the project's leased model tasks (`exclude`, e.g. the task asking, not counted: its slot frees
    now); queued = the project's queued model tasks. With idle release (`idle_s`) only the leased model tasks that
    hold a slot (`holds_slot`) count, and free is at most the room under the ceiling: `max_per_slot` (or `per_slot`,
    if larger) x slots, less all leased model tasks. Per model: with `model` (the model the next tasks name; None:
    `default_model`) among the stats' `model_slots`, slots and busy are that model's and only the project's tasks of
    that model count (`model_key`); otherwise every model slot and every model task, as before. With `any_models` and
    no `model`: the pool's slots and busy added up, and the project's tasks of the pool's roles (see "Either model")."""
    uses_model = uses_model or every_task
    try:
        st = stats()
        code, body = live_tasks(client)
        if code != 200:
            return None
        nodes = (st or {}).get("nodes") or {}
        roles = model_slots(st)
        k = model_key({"labels": {"model": model}} if model else {}, roles, default_model, any_models)
        if isinstance(k, tuple):
            nodes = pool_nodes(st, roles or {}, k)
        elif k is not None:
            nodes = (roles or {})[k]
        slots = int(nodes.get("slots") or 0)
    except (OSError, ValueError, TypeError, AttributeError, http.client.HTTPException):
        return None
    now = clock.time()
    every = [t for t in body.get("tasks") or [] if uses_model(t) and t.get("id") != exclude]
    tasks = [t for t in every if k is None or counts_for(model_key(t, roles, default_model, any_models), k)]
    leased = [t for t in tasks if t.get("state") == "leased"]
    queued = sum(t.get("state") == "queued" for t in tasks)
    known = inflight_known(every)   # the project's calls counted: any model's lease
    busy = max(int(nodes.get("busy") or 0), sum(holds_slot(t, now, idle_s, known, startup_s) for t in leased))
    free = slots * per_slot - busy
    if idle_s is not None:
        free = min(free, slots * max(max_per_slot, per_slot) - len(leased))
    return {"free": max(0, free), "queued": queued, "slots": slots}
