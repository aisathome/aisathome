# Public statistics

Part of [Running a gateway](../gateway.md).

Without authentication, for the website (aggregates only: never users, keys, nodes or
operators):

- `GET /v1/stats`: nodes online, slots, busy, paused and held now (a held node counts only in `held`); `serve`, how many
  of the nodes online may serve each kind of request from someone who is not their operator right now: `chat` (people's
  chats and API requests without tools), `tools` (agents: `chat` and past probation) and `science` (a project's requests
  without tools). They ask the placement rule itself, so the operator terms, a draft of them, the own-only switch and a
  pilot's science-only switch all count; context and free slots do not. Nodes online with `chat` 0 refuse every chat and
  API request (2026-11-20, `reason=operator_terms` for 8 hours): the operations page then shows a `no-chat-nodes` health
  warning with the reasons (counts), and the log a `WARN` line "no online node may serve people's requests" when such a
  request is refused (at most once per 10 minutes, with the refusals since the last line). Today's (UTC) requests and tokens,
  in all, per class (`today.classes`) and per project (`today.projects`, with `node_seconds`),
  each with `preempted` (of its requests, those stopped for a person's) when not zero; totals
  since the usage log began (`total`, with `total.projects`). Here `prompt_tokens` includes the
  tokens re-read from the nodes' caches; each class and project also has `cached_tokens` and
  `uncached_prompt_tokens` (the part the model computed).
  `model_slots`: per role a node announces (the names in `models`), `{"slots": N, "busy": M}` of the nodes
  online that serve it (held ones left out, paused ones in, as in `nodes.slots`): a node's slots for a role are
  those of its largest model that serves it, and its busy for that role is its requests in flight, at most those
  slots. A node that serves several roles counts in each, so the roles do not add up to `nodes.slots`. Counts only.
  A runner whose tasks name a role (the harness slot gate's task label `model`) sizes its work by that role's
  entry; a role no node online serves has none.
  `node_roles`: the same nodes grouped by what they serve, a list of `{"roles": {role: slots}, "nodes": N, "busy": M,
  "paused": bool}`: nodes with the same roles and slots per role, alike paused or not and with as many requests in
  flight (at most each node's slots), so each has `busy / nodes`. A runner whose task may run on any of several roles
  counts their distinct slots from it (per entry, the largest of those roles' slots times its nodes) and leaves paused
  entries out. Counts only.
- `GET /v1/stats/history`: one entry per UTC day (oldest first, at most 400 days, today
  included so far): `requests`, `completed`, `prompt_tokens`, `completion_tokens`, `classes`
  (per class: `requests` and tokens), and `nodes_peak` / `nodes_avg` (nodes online, sampled
  every minute; missing for days before the gateway kept samples). Kept in
  `state_dir/history.json`; on start the days the usage log still covers are recounted from it.
- `GET /v1/stats/pressure?range=24h|48h|7d|14d|30d|90d` (default `7d`): how full the network was,
  per UTC hour (up to 14 days) or per UTC day (up to 90 days), oldest first, hours or days without
  data left out; `total` sums the range and `last_24h` the last 24 hours; `now` is the current
  sample. Per bucket: `slots` and `busy` (GPU slots on nodes that serve: not held, not paused; a
  node's slots are its largest model's), `utilisation` (busy slot-time over slot-time online,
  missing without slots), `queue.people` and `queue.science` (requests waiting for a slot) and
  `queue.all` (both together, so its peak is the most that waited at once),
  `held` (nodes held by a guard) and `holds` (new holds), `science_slots` (slots science may use:
  each project's agent rules and its share of nodes), `open_tasks` (science tasks queued
  or running) and `demand` = min(open tasks, science slots) per project, capped by the slots of
  the nodes the projects with work may use (each node once), the signal a runner pool can be sized
  by; `runners` (science runners that reported in the last 150 s). Each of these is sampled every
  10 s and given as `avg` and `peak` (the queue's peak also counts every request that starts to
  wait). `now` alone also has `pilot_slots`, `pilot_slots_max` and `reach` ("Science reach", below), and `limit` with the counts
  behind it ("What limits science now", below). `wait_s` (from arrival to a
  slot, or to giving up) and `first_token_s` (from arrival, once its body is read, to the first
  generated token the gateway receives) per class: `count`, `p50`, `p95`, in seconds, each the
  upper edge of a log-spaced bin (never more than the longest seen; 0 = no wait). `outcomes`: one
  per request, however many nodes it tried: `ok`, `failed`, `blocked` (a guard),
  `refused` (no node took it: busy until its time ran out, queue full, no node with the model or
  context), `preempted` (science given up for a person) and `cancelled` (the client left).
  `node` (when an answer finished): `requests`, `prefill_share` (node time reading the prompt over
  node time in all), `prefill_tok_s` (uncached prompt tokens per prefill second), `decode_tok_s`
  (generated tokens per decode second, per answer), `cache_hit` (prompt tokens read from the
  engine's cache over prompt tokens), `engine_timed` (answers timed by the engine itself:
  llama-server's `timings`, used when they fit within the gateway's own measure; the others are
  split at the first generated text the gateway receives, so their prefill includes the network).
  `runner` (when a runner reported, below): averages over runner-minutes and peaks of `cpu`,
  `iowait`, `steal` (shares 0-1), `mem_private_gb` (processes' own memory), `refaults_s` (file
  pages read again after eviction: the page cache too small), `disk_read_mb_s`, `disk_write_mb_s`,
  `sessions`; `mem_total_gb`; `page_cache_gb` (`avg`, `low`); `free_gb_low`; `psi` (`cpu`,
  `memory`, `io` stall shares, where the kernel has them); `lean`: `slots`, `busy` and `waiting`
  (builds holding and waiting for a slot), `run_s` and `wait_s` (`count`, `p50`, `p95`);
  `spot_notices` (runners the cloud announced it would interrupt).
  Only projects with `public_queue` count here (their tasks, slots, demand and runners): a project
  that keeps its queue private would otherwise show its queue depth by subtraction.
  Answers are built at most every 15 s. Kept in `state_dir/pressure.json`, written every minute
  and at shutdown.
- `GET /v1/stats/credit` and `/stats/`: credit (see [credit.md](../credit.md)).

### The latest node release

`GET /v1/node/release`, without authentication: the node release the website's Windows download offers
(`site/src/data/node-release.ts`, on the home page, `/node/` and `/node/windows/`), so a release shows
there within minutes of being published, with no change to the site:

```json
{"version": "v0.7.0", "installerBytes": 390380154, "bundleBytes": 478190808, "versionFreeInstaller": true, "fetched_at": "2026-11-26T12:00:00Z"}
```

With `node_release_url` set, the gateway reads that release from GitHub's public API at start and
every 10 minutes, without a token (GitHub allows 60 such requests an hour per address; an unchanged
release answers 304 to `If-None-Match`, which does not count). It takes a release only when it is one
the block can offer: a tag `vX.Y.Z` (no pre-release suffix), not a draft or a pre-release, and
`AIsAtHome-node-setup.exe` (or `AIsAtHome-node-setup-<tag>.exe`; with both, the same size) and
`aisathome-node-bundle-linux-amd64.tar.xz` fully uploaded. `installerBytes` and `bundleBytes` are
those files' sizes, `versionFreeInstaller` whether the version-free installer is there (the button
then links to `releases/latest/download`), `fetched_at` when GitHub last confirmed it. It follows
`releases/latest`, the release the site's static download link serves (an older release made latest
by hand is answered too).

A failed read (GitHub down or refusing, a release that fails the checks) keeps the last good release
and logs `WARN` "reading the latest node release failed; keeping the last good one" with the release
kept and when it tries again: after 1 minute, doubling with each failure in a row up to an hour, or
later when GitHub says when (`Retry-After`, or the rate limit's reset; honoured up to a day). A new release logs `INFO`
"node release". The answer is cached for 5 minutes (`Cache-Control: public, max-age=300`). Before the
first good read, and without `node_release_url`, it answers 503 (not cached). The release is kept in
memory only: a restart reads it again at once.

The site reads it in the browser, same origin like `/v1/stats`, and shows it only when it is well
formed and not older than the release the site was built with; the Windows button then links that
release's own file by its tag (`releases/download/<tag>/…`), so the version, size and file always
match. Otherwise, and without JavaScript, it shows the build's copy, whose button links
`releases/latest/download`. The JSON-LD's `softwareVersion` is the build's.

### Runner metrics

A science project's runners report their host once a minute to
`POST /v1/projects/{id}/runner-metrics` with the project's key (another project's key: 403; none:
401), as `application/json` of at most 16 KB with exactly these fields (others are refused):
`schema` (1), `runner` (a random id of 16-32 lowercase hex characters the runner draws at boot:
never an instance id, host name or address, which the pattern refuses), `at` (within 10 minutes of
the gateway's clock), `period_s` (10-600), `cpus`, `cpu_busy`, `cpu_iowait`, `cpu_steal` (shares
of the period), `mem_total_gb`, `mem_private_gb`, `mem_private_peak_gb` (anonymous memory),
`page_cache_gb`, `page_cache_low_gb`, `refaults_s`, optional `psi` (`cpu`, `memory`, `io`: the
"some" stall share), `disk_read_mb_s`, `disk_write_mb_s`, `free_gb` (the work volume),
`lean_slots`, `lean_busy`, `lean_busy_peak`, `lean_waiting`, `lean_waiting_peak`, `lean_runs_s`
and `lean_waits_s` (each Lean process and each wait for a build slot that ended in the period,
seconds, at most 300 each), `sessions`, `sessions_peak` (agent sessions running) and
`spot_notice` (the cloud announced the interruption). One report a minute per runner (429
otherwise). The report goes into the hour's and the day's buckets of `GET /v1/stats/pressure`
(`runner`, `runners`); the runner id is kept in memory only, to count runners and to rate-limit,
and is never saved or served. A project without `public_queue` gets `{"counted": false}`. A
metrics collector on each runner sends it.

### Science reach

`demand` stops at the GPUs online. A runner pool sized by it never grows beyond them, and pilots
are asked for only for the runner workers beyond those GPUs ("Pilots wanted"), so neither side grew
the other: 29 open tasks waited on 2 busy slots with no pilot wanted. `now.reach` also counts pilot
slots that are not online yet, in sessions, as the pilots' demand counts them: the pilots on their
way, and a headroom of those that can still come.

```
pilot_slots = Σ over the connectors whose pilots may serve a project with open tasks:
              coming + min(room, max(0, headroom − unsent)) (a pilot is one slot)
              coming   = its pilots created (unsent), bound and not connected yet (not unconnected),
                         or disconnected and not ended (they may connect again)
              unsent   = of those, the created ones no machine has taken
              room     = min(max_pilots − its pilots not ended, mint_per_hour − those created in the
                         last hour, spend cap − its pilots not ended)
              headroom = max(reach_headroom, unsent_buffer)   (reach_headroom: 7 by default)
              0 for a connector that has not asked for its demand in the last 10 minutes (no bridge
              runs), or of which a pilot was unsent for 30 minutes in the last 3 hours and none was
              bound since (no machine takes its pilots)
pilot_slots_max = the same sum of coming + room: every pilot the limits still allow
reach       = Σ per project min(open tasks, spo × its science slots online
                                + sessions_per_slot × pilot slots of the connectors that may serve it)
              capped by spo × the slots of the nodes the projects with work may use
              + sessions_per_slot × pilot_slots
spo         = the largest sessions per slot the connectors count by (sessions_per_slot, or the measured
              one in measured mode), of those that asked for their demand in the last 10 minutes, else
              of all of them (2 without one); each connector's pilots count at its own
```

"May serve" is what the pilots' demand asks: the project's `agent_ok` and rules allow a pilot, and
some tier clears its `min_node_ctx`.

A runner pool sized as ceil(reach / workers per runner) starts workers that wait at their slot gates,
the pilots' demand asks for pilots for them, and the pilots that connect become slots online. Counting
all of `room` (as `pilot_slots` did before, and `pilot_slots_max` does) sized the pool for every
pilot the limits allow as soon as tasks were open, whoever took pilots: with 8 slots online, 3 pilots
on their way and room for 14 more, a pool ran for 25 sessions on 8 GPUs, while a volunteer's machine
takes a pilot every 10 to 30 minutes. So `room` counts only up to a headroom, and the unsent pilots
are inside it. For one connector with room left:

```
its slots online + its pilot_slots = its pilots online + those bound, not connected yet
                                     + those disconnected + max(headroom, unsent)
```

That is the pilots the demand counts as its supply (`outstanding`), with the headroom in the place of
the unsent ones. A disconnected pilot is no slot online, but the demand counts it until it ends, so it
counts here too: otherwise a pool would have no more workers than the connector has pilots once a
headroom's worth of them had disconnected, and none would be wanted to replace them.

- Creating a pilot moves nothing: it adds one to `coming` and takes one off the headroom. The
  headroom is at least `unsent_buffer`, the most the bridge keeps unsent, so a bridge filling its
  buffer cannot raise `reach`, and with it the workers and the pilots asked for, round after round.
- A machine taking a pilot adds one slot: the pilot is bound, and the unsent one that replaces it is
  inside the headroom again. `reach` stays the headroom ahead of the pilots taken, so a pilot that
  connects finds a waiting worker.
- Growth never stops by itself: while room is left and fewer than `unsent_buffer` pilots are unsent,
  the headroom is at least 1, the pool has more workers than the connector has pilots, and the
  demand wants another. The pilots' demand is unchanged, so the bridge keeps as many pilots unsent
  as before.

What a pool does with it, if a raise and a runner's boot take one cycle:

| | |
|---|---|
| Nobody takes pilots | `reach` stays at the slots online + headroom; after 30 minutes (pilots left unsent) at the slots online alone, until one is bound. |
| Pilots taken now and then | The pool follows, one slot per pilot taken, the headroom ahead. |
| Many machines ask at once | The first headroom of them (and what rounding up to whole runners left spare) take pilots as fast as the bridge creates them. Then every worker is spoken for and no pilot is wanted until the pool has grown: each cycle serves at least headroom more. With the defaults and 7 workers a runner, 10 machines: 7 within 4 minutes, the other 3 one cycle later. |

`reach_headroom` (a connector's, 7 by default: one runner's workers on a runner of 7) is that burst.
A larger one serves a larger burst without a wait and keeps more workers waiting; set it to about
one runner's workers. When no pilot can come (`max_pilots` reached, no connector asking, pilots left
unsent), `reach` is the sessions of the slots online alone, and `pilot_slots` is 0 exactly when
`pilot_slots_max` is. The 3-hour hold matters because the connector cancels its unsent pilots once the
waiting workers are gone. Without the hold the signal would clear within minutes, and runners would
start again and again for pilots no machine takes. A pilot bound ends the hold. Runners
should claim as many sessions per slot as `sessions_per_slot` says; in measured mode the gateway follows
what they do instead. Only projects with
`public_queue` count, as for `demand`; `reach`, `pilot_slots` and `pilot_slots_max` are only in `now`,
never in a bucket.

### Sessions per slot, measured

A session alternates model calls with its own tools, so one GPU slot serves more than one session: about
1 / the share of a session's time spent in model calls. That share moves with the workload (the
scaffold, the tasks, the tools' speed), so a `sessions_per_slot` set by hand goes stale without a word.
Set too high, the slots online seem to cover the runner workers, and no pilot is asked for while workers
wait at their slot gate. The gateway measures it every 10 seconds, over the projects whose agents may
use pilots:

```
observed = leased tasks / (busy slots of their requests + science requests waiting for a slot)
average  = exponential moving average of observed, time constant 30 minutes
measured = clamp(average, 1, sessions_per_slot); 1 before the first observation; while runner workers
           wait at their slot gate, at most clamp(observed now, 1, sessions_per_slot)
used     = measured × target_utilisation (0.85)
```

A request waiting for a slot holds one as soon as one is free, so a full network does not read as more
sessions per slot. The waiting workers' bound exists because the average lags, while a worker that waits
says the slots are full now. With `sessions_per_slot_mode` `measured`, the connector counts `used` for
the slots online and for its pilots ("Pilots wanted"), and `reach` counts the same number, so runners
and pilots size each other by one value. The target keeps a slot busy about 85% of the time on average,
so a session's model call seldom waits for one. Volunteers' GPUs then idle part of the time on purpose;
lower targets idle them more.

Either mode, the demand answer's `science` has `sessions_per_slot` (configured),
`sessions_per_slot_mode`, `sessions_per_slot_measured`, `sessions_per_slot_used`, `pilots` (by the mode
in use), and `pilots_configured` and `pilots_measured`: what each mode would want. `now.pilots` of
`/v1/stats/pressure` has the same, summed. The gateway logs a connector's demand with both numbers
every 10 minutes ("connector demand"), so the two can be compared for a while before the mode is
switched. The measurement is in memory: after a restart it starts again from the first busy slot.

### What limits science now

A task reaches a busy GPU through a chain of limits: the runner pool, each runner's slot gate, the pilots'
demand, the connector's caps, and the machines that take a pilot. Any of them can bind alone. While one
binds, the others can look healthy: the slots online stay busy, so their utilisation reads high. `now`
names the limit that binds and gives the counts behind it. These counts cover the `public_queue` projects
only, like the rest of the endpoint:

| field | what |
|---|---|
| `queued_tasks`, `leased_tasks` | `open_tasks` split: waiting for a worker, and held by one |
| `runner_workers` | workers active in the last 5 minutes (a claim, a renewal or a word from the slot gate) |
| `runner_workers_waiting` | of them, those that last said they wait at their slot gate and hold no lease |
| `runner_workers_idle` | of them, in projects with tasks queued, those that claimed and got nothing: `runner_workers − leasing − waiting` (a project's workers claim only its own tasks) |
| `pilots` | the demand ("Pilots wanted") of the connectors that asked for it in the last 10 minutes, for these projects, summed: `connectors` (configured), `connectors_asking`, `sessions_per_slot` (the largest configured), `sessions_per_slot_mode` (`measured` if any connector's is), `sessions_per_slot_measured` and `sessions_per_slot_used` (the largest), `needed_configured` and `needed_measured` (the science pilots each mode would need), `slots_online`, `sessions`, `sessions_uncovered` (not covered by the slots online), `needed` (the science pilots for them, before the caps), `target`, `outstanding`, `unsent`, `unsent_stale` (of the unsent pilots kept, those unsent for 30 minutes or more), `bound` (taken, not connected yet), `unconnected`, `open` (every pilot not ended, chat pilots too: what `max_pilots` counts), `pilots_wanted`, `unmet` (needed but not offered: `max_pilots`, the mint or `unsent_buffer` left no room), `max_pilots`, `mint_left`, `capped_by`, `hosts` (the connectors' last host reports, if no older than 15 minutes: `asked`, `busy`, `eligible_idle`, `ineligible` by reason), and `tiers` with each tier's `target`, `pilots_wanted`, `outstanding`, `unsent`, `unsent_stale`, `bound`, `unconnected`. Missing without connectors, and while a project whose agents may use pilots keeps its queue private: the pilots' numbers move with its work |
| `limit`, `limit_reason` | the limit that binds, below, and one line of English with its numbers |

`limit` is the first of these that holds:

| `limit` | when |
|---|---|
| `queue_empty` | no science task is open |
| `none` | no task is queued: every open task is leased |
| `workers_idle` | tasks are queued, no worker waits at its gate, and some workers claimed and got nothing: their kinds or lanes do not match the queued tasks, or they stopped in the last 5 minutes |
| `runners` | tasks are queued and every worker holds one: more runner workers are needed. The pool may be at its cap or still starting; the autoscaler's log says which |
| `no_pilot_fits` | workers wait at their gate (as for every row below), and all of them in projects whose agents may not use pilots (`agent_ok`) |
| `pilots_private` | a project whose agents may use pilots keeps its queue private, so the pilots' side is not named |
| `unknown` | the pilot records could not be read |
| `no_connector` | no connector is configured |
| `connector_not_asking` | no connector asked for its demand in the last 10 minutes (its bridge is down) |
| `no_pilot_fits` (also) | the slots online leave sessions uncovered, but no pilot may serve them: the project's rules forbid it, or no tier has the context the project asks for |
| `spend` | the spend cap cuts the science pilots needed |
| `max_pilots` | `max_pilots` cuts them, or leaves no room for the pilots still to offer |
| `no_eligible_hosts` | pilots have been unsent for 30 minutes, and the connector's host report (`pilots.hosts`) says that of the machines that asked it for work lately, none that runs no pilot fits one; the reason names the counts by cause |
| `unsent_not_taken:<tier>` | pilots of that tier (`unsent_not_taken` without tiers) have been unsent for 30 minutes: no machine that can take one asks for work (BOINC: the plan classes, app versions or hosts), or, with a host report, machines that fit ask and get none (the scheduler's other rules) |
| `mint_rate` | pilots are still to offer and `mint_per_hour` has none left this hour |
| `pilots_coming` | pilots are wanted, offered (unsent) or taken and starting: they should connect within minutes |
| `workers_at_gate_no_pilot_wanted` | none of the above: workers wait, but the demand counts the slots online times the sessions per slot it uses, plus its pilots, as enough for them and asks for none. The runners admit fewer sessions per slot than that (measured mode follows them) |

Every connector is asked for the whole need, so with two connectors the sums are what they would create
together, and a cap is judged on the sums, not per connector. A project that keeps its queue private is
in none of these numbers (its connector's own demand still counts it). The runner autoscaler sizes the
pool by `reach`; `limit` says why tasks wait. A capacity alert can fire on these fields: tasks
queued and a `limit` that names a cap or a fault (anything but `none`, `queue_empty`, `pilots_coming`
and `runners` while the pool is still below its cap).

### Demand for autoscaling (design; not built yet)

The public `demand` counts only projects with `public_queue`. Runner autoscaling needs every
project: the gateway will compute the same number over all projects in the same sample
(`pressureNow`, one more sum: no new walk of the nodes), keep it out of every public answer, and
serve it to the operator only, either as a field of the admin page's status or as a CloudWatch
metric pushed by a timer in the deployment that reads it with an admin-only key. The ASG then targets
ceil(demand / workers per runner). Not built here: the IAM, the metric and the scaling policy
are part of the deployment.
