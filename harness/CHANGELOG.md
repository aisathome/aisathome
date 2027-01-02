<!-- SPDX-License-Identifier: Apache-2.0 -->
# Changelog: aisathome_harness

What changed in each release of the harness. Versions are the git tags `harness-v<version>` (the node's
releases are `v<version>` in the repository's own CHANGELOG.md). The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

## [0.5.5] - unreleased

### Fixed

- **Either model: distinct slots.** The pool of `any_models` roles counts distinct node slots: a node that serves
  two of the roles is counted once, and a slot of an unrelated role no longer makes room in the pool. With a
  gateway that groups its nodes by role (`/v1/stats` `node_roles`, added with this release) the count is exact and
  leaves paused nodes out (of a single listed pool role's slots too); with an older gateway it is a safe lower
  bound, the pool's largest role. A task of a pool role (labelled or pinned) is judged by the pool as well, which
  counts each role's tasks at most its slots.
- **Either model: unlabelled leases count for labelled tasks.** An unlabelled task whose role is not known now
  counts against each of the pool's roles when a labelled task of one of them is judged, so a labelled task no
  longer takes a slot such a lease may hold. `spare_capacity` for one role counts them alike.

### Added

- `SlotGate(task_role=...)` (and `spare_capacity(task_role=...)`): reads an unlabelled task's pinned role from the
  task list (which has no spec: a label of the project's own, say); such a task counts on that role only.
  `SlotGate.note_role(task_id, role)` says the same for a task the runner claims or resumes on a pinned role;
  `choose_role(task)` with a task id records its choice alike. A pin is kept while the task is queued or leased by
  this worker; `choose_role` chooses again for a pin to a role with no usable slot (offline, paused).
- `choose_role` ranks the roles by free slots less the larger of the gateway's busy and this project's tasks known
  to hold a slot there, so leases still starting up are seen, and puts a role with no usable slot last;
  `free_roles` takes `holding` and `per_slot`.
- `pool_nodes`, `role_nodes` and `node_roles` read the gateway's `node_roles`; a paused node's slots are left out
  of the pool and of `choose_role`.

## [0.5.4] - unreleased

### Added

- **Either model.** `SlotGate(any_models=[...])` names roles that a task without a `model` label may run on:
  such a task counts against those roles' combined slots (`/v1/stats` `model_slots`), with every model task of
  those roles, labelled or not. A labelled task still counts against its own role, with that role's labelled
  tasks only. `SlotGate.choose_role(task)` gives the role to run a claimed task on (its label, else the pool's
  role with the most free slots in the last stats read), and `free_roles(stats, roles)` ranks roles by free
  slots. `spare_capacity` takes `any_models` alike. Without the setting, or with one role listed, nothing
  changes.

## [0.5.3] - unreleased

The slot gate counts each model's slots on its own. 0.5.2 is the package at commit cc6d8d3; this change came
after it, so it gets a number of its own.

### Added

- **Per-model slots.** With a gateway that lists per role the slots of the nodes serving it (`/v1/stats`
  `model_slots`), `SlotGate` judges each queued task by the slots of the model its public label `model` names
  (a role, e.g. `agent-muse`) and by that model's leased and held tasks only, with the same rules (`per_slot`,
  idle release, the ceiling, `bootstrap`). It picks the first queued task in claim order whose model has room,
  so a free node of a second model is used while the default model's slots are full. A task without the label
  uses `default_model` (new, optional) if given. Tasks whose model the stats do not list, and stats without
  `model_slots` (an older gateway), count against every model slot and every model task, as before.
  `spare_capacity` takes `model` and `default_model` alike.

## [0.5.2] - unreleased

The client's and the slot gate's fallbacks for gateways older than the deployed one are gone. 0.5.1 is the
package at commit a6e9345; this change came after it, so it gets a number of its own.

### Removed

- **No fallbacks for older gateways.** The gateway is deployed ahead of its clients, so these never apply any
  more:
  - `QueueClient.complete` no longer sends a refused result again without `cached_tokens`, and `claim` no longer
    sends a refused claim again without `hold_seconds` (`QueueClient.hold_refused` is gone, and so is the
    worker's log line about it).
  - `queue.waiting_refused` and `slotgate.WAITING_RETRY_S` are gone: a refused `waiting` claim is logged like any
    other refusal, and the gate asks again at its next wait.

## [0.5.1] - unreleased

The slot gate's poll asks for the tasks it reads, not every task of the project. 0.5.0 is the package at commit
c98fc45; this change came after it under the same number, so it gets a number of its own.

### Changed

- **The slot gate asks for the queued and leased tasks only.** `SlotGate` and `spare_capacity` listed every task
  of the project at each poll, the finished ones too, which they never read: a list that grows with every task
  the project ever had, fetched by every waiting worker once a poll. They now ask the gateway for
  `state=queued,leased` (`slotgate.LIVE_STATES`). The gate's answers are the same, also against a gateway that
  ignored the filter. A client of one's own whose `list()` takes no `state` is still asked for the whole list.

## [0.5.0] - unreleased

The claim order by campaign priority, with its client calls and command line, two fixes to the session loop, and
the loop split into its steps (no change in what a session does). The package on main had changed since the tag
`harness-v0.4.2` while still numbered 0.4.2; this version number tells the two apart for a project's `harness_min`.
From here a check in CI (`scripts/harness_version.py`) fails when the package differs from the tag of its version.

### Fixed

- **An error is taken for the endpoint's only when it says so.** The check for an endpoint error (busy, a
  server stopped mid-request) matched 502, 503 or 504 anywhere in the event, also inside its millisecond
  timestamp, which holds one of them in a few percent of events: any error at such a time, a tool's or a
  context overflow, was resumed after a backoff as an interruption. A status code now counts only as a number
  of its own.
- **A retried follow-up round is told the steps left of its own attempt.** When it stopped on the step limit
  early, the prompt to go on counted the steps of the round's first attempt too, so it named fewer steps than
  the retry's cap left, and with one left or fewer it was not told to go on at all.

- **A proof may repeat the definitions its statement brings with it.** The kernel replay (`lean.replay`) refused
  every name of the proof's file that the checking environment already had. A statement whose definitions are
  written in front of it, with no module to import them from, has them in the target's module, and a proof has to
  repeat them to compile, so no proof of such a statement could pass (`... is declared already`). A constant that
  the target's own module declares is now left out of the replay when the proof's copy is the same constant: the
  same kind, as many universe parameters, and the same type and value (as expressions, or definitionally equal by the
  kernel; a theorem by its statement; an inductive type, constructor or recursor field by field). The rest of the
  proof is then checked against the target's copy. A copy that differs is refused and named
  (`... is declared already, and differs from the target's ... (value)`), and so are a name of any other import,
  the checked declaration and the target itself, as before.

### Added

- **The claim order by campaign priority.** The gateway now claims requeued tasks first, then by the priority of
  the task's campaign (higher first), then by `order`; a task's list entry carries that `priority`. The slot
  gate's pick sorts the same way (`slotgate.claim_key`). A gateway from before priorities lists none, so the
  order is the old one. `QueueClient` gets `priorities`, `campaign_priority`, `set_campaign_priority`,
  `clear_campaign_priority` and `set_order`, and `python -m aisathome_harness.queuectl` is their command line.

## [0.4.2] - unreleased

The slot gate tells the gateway when its worker waits for a model slot, so the gateway's pilot demand counts that
worker. Needs a gateway that counts waiting workers (2026-11-29); against an older one the gate works as before.

### Fixed

- **A worker waiting at the slot gate counts for the pilot demand.** The gateway asks a connector for pilots (GPU
  nodes made on demand) for the sessions its project's workers could run, and counted only the workers it saw
  claim or renew a lease. A worker the gate holds back claims nothing, so the slots online capped the sessions
  the gateway saw at those they already served, and no pilot was asked for while any GPU was online (46 open
  tasks, 10 workers and 2 busy slots asked for none). While it waits for a model slot (the slots or the
  idle-release ceiling full, the memory gate allowing a session, and a model task queued that the worker could
  claim) the gate now says so with `QueueClient.waiting(worker)`, a claim with `waiting` that leases nothing, at
  most every `waiting_s` seconds (`SlotGate(waiting_s=60)`; None: never). Not when the worker may claim, nor
  when it waits for anything else. A gateway from before it refuses the field (400, nothing claimed): the gate
  logs it once and asks again an hour later; another refusal or an unreachable gateway is logged and changes
  nothing of the gate's answer. `bootstrap` is no longer needed for a pilot to be asked for with no slots online,
  and still works.

## [0.4.1] - unreleased

opencode 2.4 on the session loop's path (checked against 2.4.2 and 2.0.28, both run against a scripted endpoint),
and the fixes since 0.4.0. The opencode 2.4 changes leave a session on opencode 2.0 as it was: every 2.4 setting is
the project's choice, and the loop reads 2.4's new events only where 2.0 has none. Runners ran main at bb71a41
(still numbered 0.4.0) from 2026-11-27; this version number tells the two apart for a project's `harness_min`.

### Added

- **opencode 2.4's settings, for a project to choose.** `Session.config_extra` (a dict, or a function of the
  segment's context window) is merged into opencode's config of every segment (`merge_config`; the loop's own
  keys, the endpoint, model, agent and its step cap (`default_agent` too) and tools, are refused). `opencode24_config(context)` gives the settings
  under which 2.4 compacts and runs as 2.0.28 did: compaction at the window less 2.0.28's buffer
  (`compaction_buffer_2028`: a tenth of the window, at least 16,000 tokens; 2.4 keeps 15%), 15,000 tokens of
  recent conversation kept (both versions' default), no background summary (on by default since 2.3.1) and no
  automations (on since 2.4.0). `OPENCODE24_ENV` is the sandbox's environment for 2.4: no Claude Code files
  (`OPENCODE_DISABLE_CLAUDE_CODE`, read again since 2.3.1) and no opencode free models
  (`OPENCODE_DISABLE_FREE_MODELS`). opencode 2.0.28 accepts both and changes nothing.
- **An outer limit on 2.4's wait for background jobs.** In 2.4 a shell command that reaches its timeout moves to
  the background instead of being killed, and after the turn `run` waits for the turn's background jobs with no
  limit (a `background_wait` event), then wakes the session with their results. `Timing.background_wait_s`
  (default 0: at the first check after the event, as 2.0's run ended with the turn) stops such a segment,
  counted from its first such event through any wake (opencode writes the event again only when the number of
  jobs changes), and so does a woken turn that goes past the segment's steps left (opencode counts a woken turn's
  steps afresh). The session ends, and run.json says `background_wait_stopped`; the segment's exit code is then
  the stop's. A turn that failed while a job ran (2.4 writes its error only after the jobs end) is resumed as an
  endpoint error when its retries show it.
- run.json: `opencode_version` (`Session.version`, by default the sandbox's new `opencode_version()`:
  `opencode --version` in the image, once per image), `retries` and `background_waits` (2.4's events; each only
  when there is one), and in `session_usage` `compactions`, `compactions_failed` and `compactions_unfinished` (each
  compaction record in the session export by its status, either version; only when there is one). Compaction itself is silent in `run --format json` in
  both versions; a failed one ends the run with an error event of type `compaction.failed`.
- `SlotGate(..., bootstrap=N)`, off by default (0: with no model slots online the gate waits for a slot, as
  before). With N >= 1 and no model slots online (`nodes.slots` 0) a model task may still be claimed while the
  project's leased (and held) model tasks are fewer than N; its first model request waits in the gateway's queue
  for a pilot. The gateway asks a connector for a pilot only for workers it has seen claim or holding a lease, so a
  project whose GPUs are all pilots needs this to start. The memory gate still applies.

### Changed

- The Lean example's sandbox image (`examples/lean/Dockerfile`): opencode v2.4.2 (was v2.4.1), checked against
  its release's SHA256SUMS as before.

### Fixed

- **The stale step-limit notice is taken out of an opencode 2.4 session too.** From 2.4.0 each part of an
  assistant message is a `session_part` row and the message row holds none, so `clear_step_notice` changed
  nothing and the next round still read "CRITICAL - MAXIMUM STEPS REACHED" as its own last message. It now
  replaces the notice in the `session_part` text rows of assistant messages as well (with 2.4.2, the next
  request then carries the replacement, checked).
- **opencode 2.4's retried attempts are read as endpoint errors.** 2.4 reports an attempt it retries within its
  step as a `retry` event, where 2.0 wrote an error event and started a new step; it starts no new step for the
  retried attempt, and exits 0 when the turn ends well (2.0: 1 after any failed step). The loop now reads a
  `retry` as it reads an error: for a resume (only the error a 2.4 segment ended on counts, not a retried attempt
  that recovered before it), for a stall (silence counted from when the attempt is sent again, up to
  `Timing.stall_after_retry_s`, 30 min: the retried attempt streams with no event until a part ends), and for a
  preemption (`preempted`, `preempt_wait_s`, the preemption pause). Model time and steps.jsonl count a retried
  step from the retried attempt's first output in the events (a text or tool part's start), so the wait and the
  retried attempt's queue are not the model's, nor its generation before that first output; a retried step
  with no output counts nothing. A retry after partial output starts a new message (and step), counted once.
  With 2.0's events every count is as before.
- **A proof with its own recursive definition passes the replay check.** Lean compiles every recursive `def`,
  structural recursion included, through a partial `<f>._unsafe_rec` that it adds itself and the logic never uses;
  `lean.replay` refused that constant as "not a safe definition", so any proof defining a recursive helper failed.
  The check now leaves `<f>._unsafe_rec` out of the replay when `f` is a safe definition of the same module. Every
  other definition must still be safe, and a constant that used the helper does not replay.
- **A resume after a stop of the worker counts against `max_resumes`.** A session resumed from a partial run.json
  started its resume count at the interruptions in the record, leaving out the resume it made itself, so it allowed
  one endpoint-error (or suspend) resume more than `max_resumes`; run.json's `resumed` already counted it. The count
  now includes it. The record's format is unchanged: a partial run.json written by an earlier harness resumes with
  one resume fewer left than before, as it should have had. A later endpoint-error resume's backoff
  (`gateway_backoff_s` times the resumes so far) grows by one step accordingly.
- **A resume after a give-back counts the resumes before it.** The segment that ends on a give-back (the
  preemption wait cap spent) frees the resume after it from `max_resumes`, but the count subtracted it even when
  nothing came after it yet. A finished run.json that ended on a give-back said one resume fewer than were used,
  and the session's resume after the give-back allowed one endpoint-error (or suspend) resume more than
  `max_resumes`. The same held for a round that ended with its budget spent right after a nudge. A mark now frees
  only a segment that follows it. The record's format is unchanged: a run.json that ended on a give-back after
  N > 0 resumes, written by an earlier harness, now resumes with `max_resumes - N` resumes left instead of one
  more, and a later endpoint-error resume's backoff grows by one step accordingly.
- `SlotGate` and `spare_capacity`: a `/v1/stats` reply cut short (`http.client.IncompleteRead`) counts as stats
  unreadable (no slot limit that time, logged; the memory gate and the pick still apply) instead of escaping the
  gate, which left the worker to claim with no gate at all.

## [0.4.0] - 2026-11-26

### Added

- **A queue worker's slot gate** (`slotgate`), taken out of prove2me's runner (which now uses it, with the same
  behaviour). `SlotGate` is a `Worker` `gate`: no new task that uses the model while the project's leased model
  tasks, and the tasks given back and still held for their worker, reach `per_slot` times the model slots online
  (the gateway's public `/v1/stats` `nodes.slots`; unreadable: no slot limit that time, logged). With idle release
  (`idle_s`) a leased task holds its slot only while it starts up (no model request ended in its lease, for at most
  `startup_s`, default 300 s), has a model call in flight (`live.in_flight`) or ended one less than `idle_s` ago
  (`live.updated_at`); a gateway without `live.in_flight` leaves every leased task counted; a ceiling of
  `max_per_slot` (default 2, never below `per_slot`) leased tasks per slot stays. An optional memory gate
  (`MemoryGate`: MemTotal less the memory the page cache cannot have and a reserve must leave room for one more
  session) holds model tasks too. The gate picks the task to claim, by id (`Picking` wraps the client): the first
  queued one in the gateway's claim order (requeued first, then `order`, then `seq`) of the worker's kinds, not
  held for another worker, not skipped by this worker, and one this release can run (`runnable`); while the slots
  are full only tasks that use no model (`uses_model`) are picked. `spare_capacity` counts the room left alike.
  Standard library only; the project passes its settings as values.
## [0.3.0] - 2026-11-25

The first tag since 0.2.0. It holds the entries below, the queue worker (the next section) and the fixes
listed as 0.2.1 and 0.2.2, which were never tagged on their own.

### Added

- **A Lean example that runs end to end** (`examples/lean/`): the template filled in for one exercise in
  Lean's core, with a sandbox image (`Dockerfile`: opencode v2.4.1, checked against its release's
  SHA256SUMS), a check that builds the model's file in a jail and checks the theorem's type and axioms, and
  a `clean` command. The README's "Run one task" walks through it with a small model in llama.cpp's server
  image, CPU only, and says how the sandbox reaches an endpoint of your own.
- A preemption can be a pause instead of a failure (off by default). `Timing.preempt_wait_cap_s`: a segment that
  opencode ended inside a step the endpoint preempted (an aisathome gateway's preemption, before or during the
  stream: a person's request took the node; not a later error after opencode recovered from one) is resumed after a
  backoff (15 s doubling to 60 s), without counting against `max_resumes`, until the round has waited the cap in
  all; a segment still waiting when the cap is spent is stopped, and the session ends with `preempt_wait_exhausted`
  in run.json. Each segment records its wait after preemptions (`preempt_wait_s`, on the awake clock: a suspend is
  not a wait) and the backoff after it (`preempt_pause_s`), so a resume after a stop goes on counting the round's
  wait and its pauses are not counted against `max_resumes`. Waits after preemptions do not count against the
  awake ceiling, nor against a running segment's own awake timer; run.json records `preempted` and
  `preempt_wait_s`; a wait ends at the next step's start or at another endpoint error. `rounds.run_rounds` neither
  checks nor retries such a round: it calls `Rounds.pause` (by default raising `worker.Pause`) and resumes the
  session at its next call, with a fresh wait. A resume that runs no segment never repeats an earlier pause, and one
  that added no event is checked as it stands, so a pause and reclaim cannot loop without progress.
  `Recipe.hold_preempted` (`egress_forward.py --hold-preempted`): after a preempted response (the gateway's 503 with
  `"code":"preempted"` or its stream's `"reason":"preempted"` event) the forwarder holds the next requests (5 s
  doubling to 60 s) so a retry is not preempted again at once; the hold starts as the preemption passes through,
  before the client has it. Such a forwarder is one of its own. `worker.Pause`: a child that waited as long as it
  may is checkpointed and given back, as after a stop, not counted as a crash.

### Fixed

- A resumed session that finds its round's time or awake budget already spent, and so runs no segment, says so in
  run.json (`timed_out`, `cap`) instead of reading as not timed out.
- Build slots are first come, first served: a waiter takes `<state>/slots/turnstile` before it polls for a slot
  (`Host.slot` and `buildslot.sh` alike), so a holder that asks again right after its build no longer takes the slot
  back before a waiting session. With one slot, a pre-pass's back-to-back compiles kept another session's build
  waiting (measured on a 2-vCPU runner, 2026-11-18).

### Security

- A project's builds and checks of a model's text can run in a throwaway container (`sandbox.jail`,
  `LeanToolchain.jail`): no network, read-only root with a tmpfs at /tmp, every capability dropped, a uid
  that is neither root nor the invoking user, CPU, memory, process and file-size limits, no inherited
  environment, elan and the package farm read-only. Lean runs code while it elaborates a file, so a
  host-side `lake build` of a model's file ran whatever elaborator or initialiser the file registered,
  as the host's user and with its network. `open_build_dirs` opens only a workspace's `.lake` to the
  jail's uid, and neither it nor a bind source is ever reached through a symlink; the Docker client's
  proxy settings are blanked and Docker keeps no log of the output; `pkgsets.make_readable` makes a
  package set (Mathlib's cache unpacks files mode 600) readable for it.
- An allow-list for a proof file (`lean.proofscan.refusals`): only plain-named imports from allowed roots in
  the header (every `import` token, however laid out; no `module` or `prelude` header),
  `open`/`namespace`/`section`/`end`/`universe`/`variable`/`set_option` (allowed options only) and
  `theorem`/`lemma`/`def`/`abbrev`/`example` declarations at column 0; no attribute, syntax extension
  (`syntax`, `notation`, `macro`, `elab`, ...), instance or new type, `#` command, `run_tac`, `by_elab`,
  `initialize`, simproc, syntax quotation, `unsafe`/`partial`/`opaque`/`implemented_by`/`extern`, or name
  under `Lean`, `IO` or `System`, anywhere. Lines the task gives (its preamble) stay allowed.
  `axioms.scan`'s denylist also refuses elaborators registered through an attribute (`@[command_elab]`,
  `@[term_elab]`, `@[tactic]`, `@[init]`, ...), `by_elab`, simprocs and `decide +native`.
- A kernel replay of a compiled proof (`lean.replay`): a small Lean program reads the proof's .olean as
  data, sends every constant to the kernel in an environment of the proof's imports and a target module
  compiled before and without the proof (no initialiser runs, no extension loads), and compares the
  proof's theorem with the compiled target constant (`==`, else the kernel's definitional equality).
  Every import of the proof must be a plain name under an allowed root that resolves under the search
  path's own entries, and a `module` file is refused; the jail it runs in mounts only the package farm,
  the trusted outputs and a copy of the proof's .olean.
  A check file that imports the proof and restates the target there lets an instance or notation the
  proof exports change what the target says, and lets the proof's initialisers print a verdict.
- The egress forwarder adds the endpoint's key only to the model calls: `POST <base>/chat/completions` and
  `GET <base>/models`, the exact path. Every other path under the base path, and every other method, is
  refused (403) before the endpoint is contacted. Before, any path under the base path got the key, so code
  run in the sandbox could use a gateway project key for the project's task, campaign and result API under
  the same `/v1`. A request target with a query string is now refused too.

## 0.3.0: the queue worker (not tagged on its own)

The execution side of a stateless queue worker, taken out of prove2me's worker (which now uses it, with the
same behaviour).

### Added

- `queue`: `QueueClient`, one client for a gateway's task API (create, list, get, claim with `kinds`, `task`,
  `max_class` and `hold_seconds`, heartbeat, complete, fail, give back, cancel, max_tries, review, decide,
  exported, continue, the public queue without a key). URL, key or key file, and project passed explicitly;
  each call a `Reply` (status, body) whose `check()` raises a typed error (`BadRequest`, `Unauthorized`,
  `Forbidden`, `NotFound`, `Conflict`, `Unavailable`); the key never follows a redirect; optional retries with
  backoff on network errors. `complete` sends a result once more without `cached_tokens` to a gateway from
  before it. `safe_text` (one line the gateway's text check accepts), `task_headers` (`X-Aisathome-Task`).
- `worker`: `Worker`, one task at a time: held tasks first (resumed with their lease, else claimed back by
  id), the lease renewed while a child process runs the task (an expired lease claimed back, a lost one stops
  the child, as does a gateway unreachable until the lease would run out: checked every second, apart from
  a heartbeat call that may hang), the result or the crash reported
  (retried while the gateway is unreachable, else held and reported later; for an unreported result the
  child, which must be idempotent, runs again), three crashes in a row pause it, SIGTERM or a watcher's
  notice stops the child, takes its checkpoint (`checkpoint-task`) and gives the task back with its try; a
  busy marker file while a child runs.
  `child_main` dispatches the child's commands (`run-task`, `cleanup-task`, `checkpoint-task`) to the
  project's callbacks; `GiveBack` gives a task back instead of failing it. Clock and process calls injectable.
- `checkpoint`: the store interface and `DirStore`; a task's state as a `Layout` of named parts (excluded
  paths, optional parts, parts cleared by the project's remover) packed into one tar.zst with a manifest,
  `save` (latest, and previous from a latest whose archive matches its manifest; a failed download of latest
  stops the save, nothing is overwritten), `restore` (only when the
  store's copy is newer or the local one incomplete; sha256 checked, `previous` after a cut upload; an
  optional part the checkpoint lacks is removed here), `sync_evidence` and `fetch_evidence` (changed files only,
  an index, every file checked on the way back).
- `aws` (optional): `S3Store` (path-style SigV4 requests, standard library only), `Credentials` (environment,
  `aws configure export-credentials`, or the instance role), `NoticeWatch` (spot interruption and Auto Scaling
  termination from IMDSv2).

- `queue.QueueClient.claim`: a gateway from before `hold_seconds` refuses the field; the claim goes once more
  without it and later claims leave it out (`hold_refused`; the worker says so once). Nothing is claimed twice:
  the refused claim claimed nothing.
- `task.Endpoint.headers` and `loop.Session.headers`: extra headers on every model request of a task (opencode's
  provider `headers` option; the sandbox's forwarder passes them on). A queue worker's project sets
  `queue.task_headers(task_id)`, so the gateway's account pages show which task a node is serving. Checked
  (`loop.request_headers`): a token as the name, printable ASCII as the value, never Authorization or Host.
  Without headers the opencode config is as before.
- `Worker(gate=..., claim_lock=...)`: the project's gate (a reason to wait, or None) holds new claims, e.g. while
  as many tasks run as the model has slots; held tasks still resume. A gate that raises is logged and ignored.
  With `claim_lock`, the gate and the claim run under one host-wide file lock.

### Changed

- `Worker.run_forever` installs its signal handlers only on the main thread (it can run in a thread in tests).

## [0.2.2] - not tagged (part of 0.3.0)

### Fixed

- `lean.holes.context_text`: a local binder with the same name as a theorem it left out is no longer a use of
  that theorem. After `theorem h : True := by sorry`, the independent `def keep (h : Nat) : Nat := h` was left
  out too (and what used `keep`). The names a declaration binds (its header's binder groups before its type,
  `fun`, `∀`, `∃`, `intro`, `obtain`, `have`, `let`, patterns after `with` and in `|` alternatives) shadow a
  bare use of the same name; a qualified use (`_root_.h`, `Foo.h`) still counts, and so does `(h : T)` in the
  type, a term with a type ascription, unless a dependent arrow follows it (`(h : Nat) → h = h`). A group binds
  only where a term starts: an argument (`P (h : T) → B`) or a group inside a binder's type (`(p : P (h : T))`,
  `∀ (p : P (h : T)), …`) is an ascription, so `h` there is a use; a binder nested in a binder's type
  (`∀ (p : ∀ (h : Nat), h = h), …`, `(p : (h : Nat) → h = h)`) still binds. Best effort: a local bound anywhere
  in the declaration shadows the name in all of it.

## [0.2.1] - not tagged (part of 0.3.0)

Three fixes in `lean.holes`, found on prove2me's trial-5 outlines and in a review.

### Fixed

- `commands`: the comment lines that belong to a declaration no longer stop at a blank line inside a block or
  doc comment. The command then started inside the comment, and `dry_assembly` inserted hole lemmas there.
- `normalise` (and so `statement_key`, `signature_key`) no longer collapses whitespace inside string and char
  literals: `"a  b"` and `"a b"` are different values. Keys of statements with such literals change.
- `context_text` also leaves out every declaration that uses a theorem it left out (one that still holds a
  `sorry`), and what uses those in turn. Before, such a declaration stayed, the context module did not compile
  ("Unknown identifier"), and every later hole's statement failed to compile alone, so the holes went in place
  (prove2me's trial 5: 11 of 12 holes of one outline).

### Added

- `lexer.comments` and `lexer.literal_spans`: the spans of comments and of literal text.

## [0.2.0] - 2026-11-13

A new module and two round-engine changes.

### Added

- `lean.holes`: one proof, many holes. A copy of an outline in which each `sorry` marks its position (tactic or
  term) and runs Mathlib's `extract_goal *` (`standin_copy`); the extracted statements read from Lake's output,
  with why a hole is not extracted (not reached, elaborated more than once, data, metavariables; `extracted`);
  a key per statement from the environment, the normalised context and the normalised statement
  (`statement_key`, `signature_key`); the file's top-level commands, the scope lines and the definitions a lemma
  file needs (`commands`, `scope_lines`, `context_text`); the dry assembly (each hole's lemma in a
  `namespace <block>` above the declaration that holds it, the hole replaced by its application;
  `dry_assembly`, `failed_blocks`) and the assembly from the lemmas' proof files (`assemble`). Text only: the
  project compiles. The stand-in copy raises `maxHeartbeats` to 2,000,000 (`STANDIN_HEARTBEATS`): the holes of one
  proof share its budget, and at Lean's default the 4th extraction of a real 8-hole outline ran out (prove2me's
  validation on a runner, 2026-11-13).

### Changed

- A follow-up round that made no tool call runs again once (continued in its session with its own caps,
  like a round the endpoint consumed) instead of ending the task at once; a second one still ends it not
  scored (`unscored: "no_tool_calls"`). It never reaches the project's feedback. prove2me's trial 4 lost a
  leaf's last fix round to one reply cut after 98 characters.
- The first-edit watcher may fire more than once in round 1 when the session sets `first_edit_again` and
  the watcher's `again()` says so (a project's later nudge, sent as `Prompts.first_edit` at that moment);
  run.json's `first_edit_nudge` keeps the first firing and lists the later ones in `again`. The default
  is unchanged: one nudge. prove2me's step-20 progress nudge never fired because the step-8 first-edit
  nudge used the only one.

### Fixed

- `Sandbox.drop` removes the root-owned, mode-000 `work/work` directories that overlayfs leaves in a
  session's state: after a spot reboot in the middle of a session they still held files, the ordinary
  removal skipped them silently, and the project's next removal of the state directory failed with a
  PermissionError (prove2me, 2026-11-10: one leaf's prepare ended a whole run). What an ordinary
  removal leaves goes by `sandbox.remove_as_root`: `rm -rf --one-file-system` as root in a container
  of the recipe's image, with no network, only DAC_OVERRIDE, no new privileges and only the state
  directory mounted. `drop_overlays` does it when given an image; without one it behaves as before.

## [0.1.2]

### Security

- The egress forwarder refuses a request head with a bare CR or LF anywhere, a method or target with any
  byte outside visible ASCII (a TAB, LF, CR, NUL or DEL in the target passed the base-path check, and a
  lenient endpoint could split it into a second request, to another path, with the key), and a header
  value with a control byte other than TAB. Header values lose only spaces and tabs at their ends.
- The key no longer follows a redirect: the host-side calls to the endpoint (its /models for the context,
  `rounds.gateway_probe`) sent it on to wherever the endpoint redirected, another host or plain HTTP.
- The build-slot directory is mounted read-only into the model's container (`buildslot.sh` locks with a
  read descriptor): the model could replace a lock file, so builds stopped sharing the slots, or plant a
  link that the host then opened. The host opens slot files only as regular files, never through a link.

### Fixed

- `safefs.write_bytes` writes all the bytes: a short `os.write` (a full disk, a quota) left a truncated
  file that replaced the target, which could be opencode's session database. A write that makes no
  progress now fails, and the target stays as it was.
- The time cap counts a step that a stop interrupted. Its model time was lost (only finished steps
  counted), so a resume, also after the time cap itself stopped the run, got that time again. Each
  segment records it as `open_step_s` (a checkpoint records it for a segment still running); run.json's
  `model_s` includes it.
- A container left by an earlier run is removed when a run starts: a resume whose budget was spent ran no
  segment, so the old container could still change the tree after the final diff. If `docker rm -f`
  cannot remove it, or Docker cannot confirm it is gone, the run stops (`Sandbox.before` raises)
  instead of going on beside it.
- An open step stops counting against the time cap at an endpoint error: the wait for opencode's retry
  counted as model time (a failed attempt is still the endpoint's, as before).
- A failed final checkpoint removes model.diff and sets `model_diff_failed` in run.json: an earlier
  checkpoint's diff passed for the final tree.
- The model's container runs as the invoking user by default (`Recipe.user`), not a fixed 1000:1000,
  which could not write the tree and HOME a project prepared on a host whose user is not 1000. Root is
  refused.

## [0.1.1]

### Security

- The endpoint's API key no longer enters the model's container. In 0.1.0 it was mounted read-only at
  /run/harness/key, where the model's shell tools could read it (and its output would land in the
  evidence). Now the egress forwarder holds it: opencode talks plain HTTP to the forwarder (the endpoint's
  name still maps to it), and the forwarder drops any Authorization header the client sent, adds the key,
  and forwards over TLS with the endpoint's certificate and name checked. It forwards only origin-form
  requests under the endpoint's base path (no other host, no `..`), one request per connection. Any
  OpenAI-compatible endpoint still works. The forwarder image needs python3 and CA certificates, and with
  a key the forwarder runs as the calling user so it can read the key file.
- One forwarder per endpoint URL and key (a changed key gets a new one); a forwarder that no session uses
  any more is removed when the last session closes, so none keeps an old key.
- After each session the key is masked in every evidence file (same length, so event offsets stay valid;
  `evidence.redact`), and the log says so if it ever had to.

### Fixed

- model.diff is written as git's bytes: a CRLF file's patch applied no more after text decoding.
- A retried round is judged on its own attempt: its steps and error events are counted from the retry's
  start, so two endpoint failures in one round are both unscored infrastructure (`round_steps_all` keeps
  the whole round's steps).
- Forwarder names end in a hash of the endpoint: two long host names with the same first 40 characters
  shared one forwarder, and the second endpoint replaced the first's while it ran. Forwarders named the
  0.1.0 way are removed by the idle sweep once no session uses them.

## [0.1.0]

### Added

- First version (0.1.0): `run_task`, one task to its end, the seam for a queue; the session loop
  (opencode in a hardened container against any OpenAI-compatible endpoint; step and model-time caps,
  checkpoints, resume, the first-edit and stuck-loop nudges, the step-limit notice); the fix-round engine
  with infrastructure rounds kept apart; the evidence layout and per-step metrics; the sandbox (a network
  per session, a forwarder per endpoint, a container recipe, build slots shared with host builds); safe
  host access to the model's files and tree (no symlink is followed, the tree's git config never runs);
  the Lean kit (toolchain, package sets, a lexer for the text checks, the sorry check, the
  forbidden-construct scan and the type-and-axioms check, a proof playbook); the project contract with its
  status and submit lock; a template adapter; offline tests.
