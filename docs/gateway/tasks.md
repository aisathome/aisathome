# Workload classes and science projects

Part of [Running a gateway](../gateway.md).

Every chat request has a **class**: `chat` (people in the chat front end, through a
`forward_users` key), `agent` (people's own API keys: config keys, keys-file keys and accounts'
keys) or `science` (a project's key, below). When nodes are busy, waiting requests are served
in that order: chat, then agent, then science. A request never takes a node that a waiting
request of a higher class could use, so a science request never delays a person's; within a
class the order is as before. Science requests wait in their own queue, so they never fill the
queue of people's requests (`max_queued` applies to each). The usage log records `class` (and
`project`) for each request.

**Preemption.** A chat or agent request that has waited `preempt_after_seconds` (default 1;
`-1` = off) for a node stops a running science request on a node it could use (judged as for
placement, with its own context threshold): the one that started last, so the least work is
lost. The node is told to cancel it, as when a client leaves; once the node confirms, the
waiting request gets the slot. It waits for that slot past its own queue timeout: an engine
still reading a long prompt lets go only after up to a minute, and the gateway frees the slot
after `cancel_ack_timeout_seconds` at the latest. A request preempts one science request at a time (another only
if someone else took the freed slot), and people's requests are never preempted. The science
request:

- if nothing of it reached its client yet (it was still reading the prompt, or the client did
  not ask for a stream), the gateway sends it again itself, behind the people (at most 3 times,
  then 503 below);
- otherwise its stream ends with an error event `{"error": {"message": "preempted for a person:
  ... try again shortly", "type": "server_error", "code": 503, "reason": "preempted"}}`, and a
  request that could not be placed again gets HTTP 503 with `Retry-After: 10` and `"code":
  "preempted"`. Both are retryable for OpenAI-compatible clients; opencode v2 continues the
  step.

A preempted attempt is logged with outcome `preempted`, counted as `preempted` per class and
project in `/v1/stats`, credited to the node for what reached the client (as a cancelled
answer), and charged to the project's quota only if something reached the client.

A **project** is a workload the operator runs, for example an agent runner.
Everything the gateway knows of a project is this data; no project's name or workflow is in the
code. It exists only in the config, has its own keys, its own daily quota instead of
an account's budget, the lowest priority, and a cap on its share of the nodes:

```json
"projects": [{
  "id": "prove2me",
  "key_sha256": ["<64 hex characters>"],
  "daily_tokens": 0,
  "max_node_share": 0.7,
  "agent_ok": true,
  "queue_timeout_seconds": 300,
  "kinds": ["p2m-v7"],
  "public_queue": true,
  "page": "/science/prove2me/",
  "page_anchor": "leaf",
  "public_links": ["https://prove2.me/theorems/"],
  "campaign_auto_finish": {"labels": ["trial", "campaign"], "idle_hours": 6, "keep_finished_roles": ["submit"]}
}]
```

| Field | What |
|---|---|
| `id` | Lower-case letters, digits and dashes. It is public: `/v1/stats` counts requests, tokens and node time per project. |
| `key_sha256` | SHA-256 (hex) of each of the project's keys. Keys are never in the config. |
| `daily_tokens` | The project's budget in weighted tokens per UTC day, shared by all its keys; `0` = no limit. Accounts' budgets never apply to it. Over it, requests get 429 with `Retry-After`. |
| `max_node_share` | At most this share of the nodes that may serve a request work for the project at once (rounded down, at least one node, so a small network still does science when people leave it idle); `0` = no cap. |
| `agent_ok` | The project's requests with tools (agents) may go to volunteer nodes past their probation, as an account key with consent may; without it they go to no node (a project has no nodes of its own). Requests that look like personal data are refused, and secrets are redacted, as for everyone. |
| `pilot_probation_ok` | With `agent_ok`: the project's agents may also use connector pilots (below) whose account is still in probation (science only, where every proof is checked). Standalone nodes in probation stay excluded. |
| `min_node_ctx` | Keeps the project's sessions off nodes with a small context: its requests for a role (`agent`, `deep`) reach only models that announce at least this many tokens of context (a model that announces none is assumed to have it), and the pilots its demand asks for come from a tier that large (`pilot_tiers`, below). An agent session grows, and one that started on a small node fails there once it outgrows it (a session stays on its model). A request that names a model itself (`qwen3.8-27b-q3`) is not held to it: it chose that model. `0` (default) = no floor. |
| `rpm`, `concurrent` | Request limits for the project (all keys together); `0` = none. |
| `queue_timeout_seconds` | How long its requests wait for a node (default the gateway's `queue_timeout_seconds`); science waits behind people, so give it more. |
| `kinds` | The task kinds the project may create besides `other`: one per scaffold generation (`p2m-v7`), 1-32 lower-case letters, digits, `_` or `-`. Its workers claim by kind, so a worker never takes a task of a generation it does not run. None: `other` only. |
| `public_queue` | Publishes the public fields of the project's tasks without a key, at `GET /v1/projects/<id>/queue` and in `GET /v1/tasks` (below). Never the spec, the title, the worker, the lease, the error text or the raw evidence. Built at most every 15 s. The website's prove2me page reads it. Off: 404, and none of its tasks in `/v1/tasks`. |
| `page`, `page_anchor` | The project's page on the website (a path such as `/science/prove2me/`), and a label name whose value places a task on it (`leaf`: `#leaf-<value>`). The account page links a node's science work there. Both optional. |
| `task_compact_days` | Days after a finished task's end until it is compacted (below), 1-3650; default 30. |
| `public_links` | The https prefixes (each ending in `/`, at most 8) that the project's campaign items and external results may link to (below). None: they carry no links. |
| `campaign_labels` | The task labels whose value is the id of the campaign a task belongs to, for campaign priority (below, "Campaign priority"): 1-4 label names, such as `["trial", "campaign"]`. None: `campaign_auto_finish`'s labels; without either, no task belongs to a campaign and every priority is 0. |
| `heartbeats` | The heartbeats of the project's scheduled jobs that the gateway watches (below, "Heartbeats"): `[{"name": "replenish", "max_age": "36h", "min_lead_h": 6, "notify": "ops@example.org"}]`, at most 16. `name` as the job posts it; `max_age` a duration from `1m` to `720h`; `min_lead_h` optional; `notify` optional, one bare address. A bad name, duration or address stops the config from loading. None: nothing is watched. |
| `campaign_auto_finish` | Finish the project's campaigns by themselves (below, "Campaigns that finish by themselves"): `{"labels": ["trial", "campaign"], "idle_hours": 6}`. `labels` (1-4 label names) are the task labels whose value is the id of the campaign a task belongs to; `idle_hours` (more than 0, at most 720; default 6) is how long its tasks must be idle; `keep_finished_roles` (at most 8 task roles, such as `["submit"]`) are roles whose new tasks never reopen a finished campaign. None: off, and campaigns end only when the project finishes them. |

Before the typed task schema the gateway also ran TauCeti's review loop (`auto_rounds`, `review_loop`,
`max_review_rounds`, and the `review`, `decide` and `continue` calls) and kept TauCeti's public
results (`/v1/projects/<id>/science`). They are gone; a config that still has those keys starts,
and they are ignored.

Make a key with:

```bash
aisathome-gateway project-key /path/to/prove2me.key   # writes the key (mode 600), prints its SHA-256
```

The key goes only into the file (an existing file is never overwritten); put the printed hash
into `key_sha256` and give the file to the project's runner. Project keys are the operator's:
their answers carry the served-by headers (above). Projects are read at start and on SIGHUP;
removing a hash revokes the key. A config with an invalid project does not start (on SIGHUP the
old config stays).

A task is created with `kind`, `spec` (an object the worker reads, at most 64 KiB) and,
optionally, `order`: after tasks that came back from a lease and the priority of the task's
campaign (below, "Campaign priority"; 0 until an operator sets one), lower `order` is claimed first
(default 0), then oldest first. A project that runs a planned sequence sets it, as prove2me's
trials do (calibration leaves first, then a comparison set, then new leaves). The gateway does
nothing at a task's end: its worker reports `complete` or `fail` and that is all, and what comes
next is the project's business (one exception: with `campaign_auto_finish`, the campaign of tasks
that have all ended finishes by itself later, below).

A task may also carry, written when it is created, the typed fields every project
shares, all of them public:

| Field | What |
|---|---|
| `role` | Its part in the project's pipeline (`outline`, `hole`, `rest`, `assembly`), like a kind. |
| `parent` | The task that defined its place (a hole's outline). |
| `needs` | The tasks whose results it uses (at most 64), for information: the gateway schedules nothing by it. |
| `retry_of` | The try before it. The gateway counts `try` from it: 1, or one more than that task's (2 when it is gone). |
| `replaces` | The task it supersedes (the outline before). |
| `labels` | The project's own short public names (`trial`, `leaf`, `alias`, `outline`, `hole`, ...): at most 16, names of lower-case letters, digits and `_`, values of 1-200 printable bytes, nothing key-shaped and no e-mail address. |
| `hole_id` | The hole it works on (prove2me: `h-` and 12 hex of its ledger key). |

**Creating a task again.** `create` is idempotent by the task's id: an existing task with the same
content answers 200 with `"created": false` and stays as it is, one with other content answers 409.
One exception, on request: a `create` with `"repost_cancelled": true` of the id of a cancelled task
that never ran (no worker ever claimed it: `tries` 0, no `started_at`, no lease, no result, no
interruptions, and not yet compacted) replaces that task, with the same content or another: the new
task is queued, takes a new place in creation order (its `order` counts as for any task), keeps
nothing of the cancel (`closed_by`, the reason) and answers 201 with `"created": true`, as a new
task. A project that withdrew queued work can so post it again under its own ids. The flag is not
stored with the task. Without it a create of a cancelled task answers as above, so a tool that
repeats its creates never brings withdrawn work back; and a task that was cancelled after a worker
took it, and every queued, leased, done or failed task, answers as above with the flag too.

`closed_by` comes with `complete` or `cancel` when a task ended without work because something else
closed it: another task's id, or `reuse:<by>`. A claim names the `kinds` its worker runs (none: any).
A task made before these fields has none of them, and the public views read its spec as before.

**Campaign priority.** Which campaign's tasks go first can be changed after they are posted, so
trials run before benches and an operator can reorder queued work without reposting it. The claim
order is:

1. tasks that came back from a lease (requeued);
2. the priority of the task's campaign, **higher first**: an integer from -1000 to 1000;
3. the task's `order`, lower first;
4. creation, oldest first.

A task belongs to a campaign through the project's `campaign_labels` (or `campaign_auto_finish`'s
labels): prove2me's `trial` label on its proof tasks and `campaign` on its submissions. The priority
is kept per campaign id, the label's value, in `state_dir/priorities-<project>.json`. It needs no
campaign record, so a bench that posts none can be ranked, and a campaign can be ranked before its
tasks are posted. A campaign's priority is:

- **no record: 0.** Every task ranks as before priorities, so the claim order stays the old one until
  an operator sets a priority;
- a record with a number: that number;
- a record without a number: its **class**'s default. `trial` is 0, `bench` is -100 and `probe` is
  -200, so by default trials go before benches, and tasks of no campaign rank with the trials.

The class is set with the record (`"class"`). A record made without one takes its class from the id:
`bench-` first is a bench, anything else is a trial. A task that names more than one campaign with a
record takes the highest of their priorities. A record that does not read back (damaged by hand) is
left out and logged; a file that does not parse at all is kept as
`priorities-<project>.json.unreadable` before the next write replaces it. The list and the task's own view show each task's
`priority`.

Writes take the project's key (an admin's session reads but does not write). Each write names who made
it (`by`: 1-64 letters, digits, `.`, `_`, `-`) and may give a `reason` (at most 200 bytes). The gateway
logs it (`campaign priority set`, `campaign priority cleared`, `task order set`, with who, why and
the old value), the record keeps its last 10 changes, and it applies from the next claim:

```
GET    /v1/projects/{id}/priorities                     every record, the class defaults and the labels
GET    /v1/projects/{id}/campaigns/{campaign}/priority  one campaign's: class, priority, source (set, class, none), queued
PUT    /v1/projects/{id}/campaigns/{campaign}/priority  {"priority": N, "class": "bench", "by": "...", "reason": "..."}
DELETE /v1/projects/{id}/campaigns/{campaign}/priority  {"by": "...", "reason": "..."}: no record, as before
POST   /v1/projects/{id}/tasks/{task}/order             {"order": N, "by": "...", "reason": "..."}: an open task (409 when finished)
```

In a `PUT`, a `priority` that is absent keeps the record's number (a new record gets its class's
default), `null` goes back to the class's default, and a `class` that is absent keeps the record's
class. The same `PUT` again answers `"changed": false` and writes nothing. A task's `order` change is an
`order` event on the task; the order it was created with stays in `posted_order`, and a repeated
create with that order is still the same task (200). Children that a project makes later from the
task's spec take the spec's order, not the changed one. The command line:
`python -m aisathome_harness.queuectl --gateway URL --project ID --key-file FILE --by WHO
set|clear|show|list|order ...` (harness/aisathome_harness/queuectl.py). The harness's slot gate sorts
by the same order. It picks from its last list and claims that task by id, so a change made between
its list and its claim reaches that worker at its next pick; a worker whose harness is from before
priorities claims in the old order until it is updated.

**Retention.** The gateway keeps every task: a finished task (done, failed, cancelled) is never
dropped, and only open tasks (queued and leased, at most 500 per project) can make `create` refuse.
A finished task is compacted `task_compact_days` after its end: its spec, events, lease, error text
and live counts go; its public fields, result, `updated_at` and `exported_at` stay, so the public
views show it as before. It keeps `spec_sha256` (the spec's SHA-256), its title and creator, so a
repeated `create` of it still answers 200 (other content: 409). A task made before the typed fields
keeps the part of its spec the public views read. While the finished tasks not yet compacted hold
more than 64 MiB, the oldest are compacted early. A compacted task is about 1 KB plus its result's
`score`. `POST .../tasks/{task}/exported` and `?exported=` remain for a project's own snapshots and
gate nothing.

`GET /v1/tasks`, without a key, lists the tasks of every project with `public_queue` in one schema:
`project, id, kind, role, state, outcome, try, parent, needs, retry_of, replaces, closed_by, labels,
hole_id, steps, model_min, tokens, prompt_tokens, cached_tokens, completion_tokens,
uncached_prompt_tokens, tokens_computed, tokens_with_cache, created_at, started_at, finished_at,
updated_at, node_classes, served_by, live` (`node_classes`: the classes, volunteer or pilot (a connector's pilot, below; `trusted` in tasks from before 2026-11-20), of the nodes that
served the requests that named the task; `served_by` and `live`: below). A field a task does not have is `null`.
Query `project`, `state`, `kind`, `role` (comma-separated), `limit` (1-500, default 100) and `after`
(the answer's `next`); newest first.

**Token counts.** A finished task's counts are its worker's. Read the explicit ones:

| Field | What |
|---|---|
| `uncached_prompt_tokens` | Prompt tokens the model computed (cache re-reads left out). |
| `cached_tokens` | Prompt tokens re-read from a node's cache. |
| `completion_tokens` | Tokens written. |
| `tokens_computed` | `uncached_prompt_tokens + completion_tokens`: the work the GPUs did. |
| `tokens_with_cache` | `tokens_computed + cached_tokens`: every token the model read or wrote. |

The explicit fields are `null` when the worker did not report `cached_tokens` (prove2me's tasks before
2026-11-14): then nobody knows what its `prompt_tokens` held. `prompt_tokens` and `tokens`
(`prompt_tokens + completion_tokens`) keep their old meaning for existing readers: for a task that
reported `cached_tokens` they leave the cache out (so `tokens` equals `tokens_computed`), for one
that did not they are an incomplete count. New readers should not use them.

A project's model request may name the task it belongs to in an `X-Aisathome-Task` header, and the
gateway uses that name only when it is one of the project's running tasks (any other name is
ignored, and the request is served as usual). It tells a node's operator, on the account page, which
task the node is working on (without the header, a project with one running task is taken to be
working on that one), and, for a project with `public_queue`, it counts the task's progress live.

**Live counts.** While a task runs, `GET /v1/tasks` and `GET /v1/projects/{id}/queue` show what the
gateway itself relayed for it so far, from the model calls that named it and ended with a whole
answer (streamed or not):

```json
"live": {"requests": 41, "prompt_tokens": 1520330, "cached_tokens": 1398112,
         "completion_tokens": 18227, "uncached_prompt_tokens": 122218, "tokens_computed": 140445,
         "tokens_with_cache": 1538557, "model_s": 1310.4, "in_flight": 1,
         "updated_at": "2026-11-15T14:02:11Z"}
```

| Field | What |
|---|---|
| `requests` | Model calls that ended ok (close to the worker's steps; a failed, cancelled or preempted call does not count). |
| `prompt_tokens` | Prompt tokens of those calls, the cached ones included, as the node reported them (clamped like credit). |
| `cached_tokens` | The part of `prompt_tokens` read from the node's cache. |
| `completion_tokens` | Tokens written. |
| `uncached_prompt_tokens`, `tokens_computed`, `tokens_with_cache` | As in a finished task's counts (above): `prompt_tokens - cached_tokens`, that plus `completion_tokens`, and `prompt_tokens + completion_tokens`. Unlike a result's, `live.prompt_tokens` includes the cached ones. |
| `model_s` | Seconds the gateway measured from sending each call to the node to its end (prefill and any wait on the node included). |
| `in_flight` | Calls that named the task and have not ended yet, from the moment the gateway took them (a wait for a node included) to their end, however they end. |
| `updated_at` | When the last counted call ended; absent before the first. |

`live` is `null` (on the queue view: absent) until a call counted or while none is in flight, and
again once the task ended:
then the result's numbers, which the worker reports, are the ones to show. A claim that starts a new
try starts from zero; one that continues an interrupted try goes on counting. The count is kept with
the task and saved with its next heartbeat, so a gateway restart loses at most the calls since then.
Both views are built at most every 15 seconds. `in_flight` is kept in memory only (a restart starts
it from zero) and also shows, for a running task, in the project's own `GET
/v1/projects/{id}/tasks` and task, as `live.in_flight`, which is there whenever that task has a
`live`: a worker can tell a task that waits on the model from one working without it (its tools,
its checks after a session) and size its claims by that.

The project's own view of one task (`GET /v1/projects/{id}/tasks/{task}`, the project's key) also
has `live.calls`: the task's last 256 counted calls, oldest first, each `{"at", "ms", "model",
"node"}`: when it ended, the gateway's time for it (as `model_s`), the model the node served, and
the node as a pseudonym of the project (`n` and 16 hex digits of a keyed hash of the project and the
node id: the same node is the same label across the project's tasks, a different one in another
project's). A worker can match the calls to its own steps by time and tell which node served which
step. They are kept in order of their ends, reset with the count, are saved with it, and are never
in the task list, the public views, a node id or anything about the node's operator or machine. A
gateway without a session secret (accounts off) leaves `node` out, and a rotated secret starts new
labels.

**Who served a task.** `served_by` says whose nodes did a task's model work, from the usage log: the
calls that named the task (`X-Aisathome-Task`) and ended ok, one row per public name and class of
node, most calls first:

```json
"served_by": [{"name": "ada", "class": "volunteer", "nodes": 1, "requests": 38},
              {"name": null, "class": "pilot", "nodes": 2, "requests": 4}]
```

| Field | What |
|---|---|
| `name` | The node's account's username, the same consent as the leaderboard and the BOINC exports: set one, and your nodes are named here too; clear it (or an operator clears it), and the next build of the list leaves it out. `null` for a node whose account has no username, a node without an account, and a config token's. |
| `class` | `volunteer` (an account's node, or one without an account), `pilot` (a connector's) or `trusted` (a config token's, before 2026-11-20). |
| `nodes` | The nodes of the row. The nodes without a name are one row per class. |
| `requests` | Their calls that ended ok. |

Never node ids, account ids, pseudonyms or anything about the machines. The gateway rebuilds it from
the whole usage log at start and adds each call as it logs it, so it covers old tasks as far back as
the log names their task (prove2me's runner has sent the header since 2026-11-14); a task the log
does not name has `served_by: null`. At most 16 nodes per task (more count as one unnamed node of
their class).

### The task queue when the disk fails

A project's task queue lives in `state_dir` (`tasks-<project>/`), one file per task. A write that
fails (a full disk, a read-only directory) is handled like a crash of that project's queue, and what
is on disk stays the truth:

- A call whose change did not reach the disk answers 503 with `Retry-After` and changes nothing, so
  a worker repeats it. The log says `task queue write failed`, with the file and the reason.
- A queue that cannot be read answers 503, never an empty list, and the ops page says so.

The queue heals by itself once the disk can be written again: free the space or fix the directory;
no restart is needed, and a restart does no harm. While it lasts, a worker's lease cannot be renewed,
so a fault longer than the lease (10 minutes by default) sends those tasks back to the queue when
the disk returns; the worker takes them back without losing a try.

### Heartbeats

A project's scheduled job (a cron that decides whether the queue needs a new campaign, for instance a
trial replenisher run from CI) says that it ran, and what it decided, with a heartbeat:

```
POST /v1/projects/{id}/heartbeat   {"name": "replenish", "decision": "wait", "reason": "lead 9.5 h", "lead_h": 9.5, "next_check_s": 3600}
```

It takes the project's own key (401 without one, 403 with another project's), at most 4 KiB, and
unknown fields are refused. `name` is 1-40 lower-case letters, digits or `-`; `decision` (required,
at most 40 bytes) and `reason` (at most 300) are short text without control characters,
key-shaped strings or email addresses (they go into the log and the mails); `lead_h` (hours of queued work the job measured, 0 to 100000) and
`next_check_s` (when it runs next, 0 to 30 days) may be `null` or left out. The gateway keeps the
latest heartbeat of each name with the time it got it, at most 16 names per project (409 beyond),
one per name every 10 s (429 with `Retry-After`; a request older than the newest by less than that
is refused the same way, so a heartbeat never replaces a newer one), in `state_dir/heartbeats.json`,
so a restart keeps them. The answer is `{"stored": true, "saved": true, "heartbeat": {...}}`;
`"saved": false` means the file write failed (logged): the heartbeat counts until a restart. An
unreadable file is moved aside to `heartbeats.json.unreadable` (logged as an error) and the gateway
starts without it. The operations page (`/account/ops`, Science tab)
shows them per project: name, when received, decision, reason, lead, and whether it is watched.
Beside them, the card "Automatic posts" lists the project's ten newest campaigns that such a job
created by itself, labelled `posted_by=replenisher` (its `run` and `bundle` labels shown), newest
first: the campaign with a link to its read, when it was created, its status and number of items. A
campaign the job gave up on (a `voided` label, finished and without items) is marked voided,
without its bundle; one with that label that has items or runs again (a new task reopened it) shows
its bundle and a note that it was voided, then reopened.

A project's `heartbeats` (above) watches some of them. A watched heartbeat's rule fires when:

- the last one is older than `max_age`, or none came: counted from the gateway's start (a restart
  keeps the heartbeats it had, so it only restarts the count for one never received); or
- `min_lead_h` is set, the last heartbeat's `lead_h` is below it, and no campaign of the project was
  created since that heartbeat came (to the second). The job should post its heartbeat before it
  creates the campaign it decided on; a lead the job did not measure (`null`) never fires this.

While it fires, the project has a `heartbeat` health warning, as the other rules (shown on the
operations page and given to the project's key by `GET /v1/projects/<id>/status`). Health warnings
are otherwise pull-only; this is the one exception, and only for a rule with `notify`: the gateway
checks the rules every minute and mails that address once when the warning starts, once a day while
it holds, and once when it clears ("recovered"). The mail is plain text from the sign-in mail's sender
through its server (`accounts.email`); without that, nothing is sent and the log says
`heartbeat mail not sent`. Each mail goes out once: a failed send is logged and not tried again, and
an open incident survives a restart (in the same file), so a restart sends no second "started" mail.
An incident of a rule removed from the config ends without a mail. An incident of a heartbeat never
received ends only when one comes (a restart's new count from the start is no recovery). When the
science records cannot be read, the low-lead check is unknown: the warning says so and an incident
stays as it is. The log says
`heartbeat incident` when one starts or reminds and `heartbeat incident over` when it ends, with the
project and the heartbeat's name, never the address.
