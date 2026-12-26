# Running a gateway

For operators of a gateway (the project server). Volunteers who want to run a node read
[the site's node docs](https://aisathome.org/node/) instead. The protocol between gateway and
nodes is in `protocol/PROTOCOL.md`.

The config file is JSON (`-config gateway.json`). **A key the gateway does not know is an error**: it
does not start, and a reload (SIGHUP) keeps the config in use, with every such key named in the
message by its path (`accounts.emial`, `keys.*.rmp`, `projects[1].daily_tokns`; `*` stands for an API key or
node token, which the message never shows; an unknown key whose name is nowhere near a setting's could
be a secret at the wrong place, so only its length is shown: `keys.*.<unknown key, 19 characters>`). So
a misspelt setting never becomes its default without a word. `aisathome-gateway -config gateway.json -check` reads the file the same way, says `config ok` or
names the keys, and exits without starting anything: run a new release with it against the config in
use before the release replaces the running gateway. It checks the file's JSON and its keys, not the
values (those are checked at start). Removed fields that are still accepted and ignored are listed
under "Volunteer nodes".

A reload (SIGHUP, `systemctl reload`) applies `api_keys`, `keys`, `keys_file`, `node_tokens`,
`projects` and `connectors`. Every other setting is read at start only: a reload that finds one changed
logs a warning naming those keys, and they take effect at the next restart.

Config fields beyond the example (`examples/gateway.json`):

| Field | What |
|---|---|
| `gateway_id` | The gateway's name for itself: sent to every node in the `welcome` message (`protocol/PROTOCOL.md`) and written in the log line at start. Any text. |
| `max_nodes_per_token` | The most node connections at once with one node token. Default 8. |
| `default_max_tokens`, `max_max_tokens` | `default_max_tokens` (16384) becomes the `max_tokens` of a request that sets neither `max_tokens` nor `max_completion_tokens`, so one request cannot generate, or think, until a volunteer's context is full; `-1` turns it off. `max_max_tokens` (32768) is the most a client may ask for: a higher `max_tokens` or `max_completion_tokens` is lowered to it. |
| `first_chunk_timeout_seconds`, `idle_timeout_seconds` | How long a node may stay silent before an answer's first chunk (330) and between two chunks (150) before the gateway ends the request there; before any output the request is retried on another node ("When a node fails in the middle of an answer" below). Keep them slightly longer than the node agent's own engine timeouts. |
| `state_dir` | Directory for state that survives restarts (daily token budgets, the credit ledger `credit.json` and the daily history `history.json`, saved every 5 s and on shutdown; the guard log `guard-log.json`, below, saved likewise; the task queues; the science database `science.db`, below). Without it a restart gives every key a fresh day and forgets credit, and the science records live in memory. A corrupt budgets file is logged and ignored; a corrupt ledger is set aside as `credit.json.bad`. |
| `site_stats_file` | The site statistics file `tools/sitestats` writes on the same host (daily aggregates only), read for the funnel card on `/account/ops`: visitors, views of the node pages (`/node/`, `/node/windows/`, `/node/install/`, `/node/binaries/`) and install starts (fetches of `/node.sh`). Read-only, reread when it changes. Absent or unreadable: the card shows the gateway's own counts and says why the site's are missing. |
| `node_release_url` | GitHub's API address of the node's latest release, `https://api.github.com/repos/aisathome/aisathome/releases/latest`, served at `GET /v1/node/release` for the website's Windows download ("The latest node release" below). Unauthenticated: no token. Absent: off, and that endpoint answers 503 (the site shows the release it was built with). Read at start. |
| `tokenizer_file`, `tokenizer_sha256` | The model's `tokenizer.json`, so the gateway counts tokens for credit itself (see [credit.md](credit.md)); the gateway refuses to start if the file does not match the SHA-256. |
| `model_check` | The gateway's model check of every node and pilot: secret probe prompts at random times, in the request shape of the traffic nodes serve when the reference has one, their logprobs compared with a secret reference ([modelcheck.md](modelcheck.md), "The gateway's check" and "Request shapes"). `enabled`, `references` (`model`, `file`, `sha256`, and for a reference in a request shape the `project` it was taken from, whose nodes alone get its probes, besides the model's format-1 reference, which every other node gets; the gateway refuses to start if a file is missing or does not match, or a shape holds what it keeps from nodes), `interval_seconds` (1800), `recheck_seconds` (300), `pilot_idle_seconds` (600: a pilot that has had no request but probes for this long gets no probe until one comes, so it can leave by its 30-minute idle rule; at least 60), `withhold` (false: observe-only; when true, a failing node is held, and only after 3 days of observing), `cover_share` (0.2: the share of the requests of the probes' kind that ask for the same probabilities; only 1 removes that sign). Results in `state_dir/model-check.json`, on `/account/ops` and `aisathome-gateway accounts model-check`. Read at start. |
| `node_protocol_min`, `node_protocol_max` | The node protocol versions the gateway accepts (`protocol/PROTOCOL.md`, "Protocol versions"). Default: the gateway's own version and the one before it, so nodes of the current and the previous release connect. A node outside the range is refused with close code 4001 and a reason its volunteer sees, logged as `msg="node refused: unsupported protocol version"`. Every connect logs `protocol=<version>`; the account page shows it next to the node's software version. Max cannot exceed the gateway's own version; raise min only on a published retirement date. |
| `guard_known_addresses` | Web addresses the guards count as known (not flagged) in tool calls from nodes even when the request does not name them (see "Guards" below): `"host"` (with its subdomains) or `"host/path"` (that host, the path and below, segment by segment), lower case, no scheme. Absent: the built-in list of Lean and Mathlib sources (`github.com/leanprover-community`, `github.com/leanprover`, `leanprover-community.github.io`, `lean-lang.org`, `cache.mathlib.org`, `lakecache.blob.core.windows.net`); `[]` turns it off; a list replaces it. Read at start. |
| `guard_official_installers` | Install scripts whose download piped into a shell (`curl … \| sh`, `sh -c "$(curl …)"`) stops a node's answer as any other but does **not hold the node** (see "Guards" below): `"host"` (with its subdomains) or `"host/path"` (that path and below), https only, written as `guard_known_addresses`. Absent: the built-in list, from each project's own install page: `sh.rustup.rs`, `astral.sh/uv`, `astral.sh/ruff`, `raw.githubusercontent.com/nvm-sh/nvm`, `deno.land/install.sh`, `deno.land/install.ps1`, `bun.sh/install`, `bun.sh/install.ps1`, `raw.githubusercontent.com/homebrew/install`, `elan.lean-lang.org`, `raw.githubusercontent.com/leanprover/elan`, `install.python-poetry.org`; `[]` turns it off (every such answer holds its node again); a list replaces it. Read at start. |
| `keys_file` | Per-user API keys, managed with `aisathome-gateway keys` (use absolute paths: relative ones resolve from the working directory). The gateway rereads it every 2 s, so no restart or reload is needed. |

Keys in `api_keys` and `keys` (in the config, in clear) still work and reload on SIGHUP. An
entry of `keys` names the key's `user` and may limit it: `rpm` (requests per minute), `concurrent`
(requests in flight) and `tokens_per_day` (weighted tokens per UTC day); absent or `0` is no limit.
The keys file stores only a SHA-256 hash and a short prefix of each key:

```bash
aisathome-gateway keys add bob -config gateway.json     # prints the key once
aisathome-gateway keys add bob -tokens-per-day 500000 -rpm 10
aisathome-gateway keys list -config gateway.json        # prefixes, users, limits
aisathome-gateway keys revoke ak-AbCd1234 -config gateway.json
```

New keys default to 2,000,000 weighted tokens per UTC day, 30 requests per minute and 4 in
flight; their requests may go to every node, as everyone's (`only_operator`, edited into the file,
restricts a key to one operator's nodes). Secrets in prompts
are always redacted for them; `restore_secrets` stays off unless you edit the file. Run
the command as the gateway's user (in a container: `podman exec <name> aisathome-gateway
keys ...`) and keep `keys_file` on a writable volume. Run one `keys` command at a time.

Users point any OpenAI-compatible client (opencode, Open WebUI, `curl`) at
`https://<gateway>/v1` with the key as the bearer token, and use a model or role name from
`/v1/models`.

**Logprobs.** `"logprobs": true` with `top_logprobs` (llama-server takes up to 20) returns
the node's token logprobs in OpenAI's shape: per streamed chunk, or joined into
`choices[0].logprobs.content` of a non-streaming answer. Without `"logprobs": true` the
gateway removes logprobs a node sends anyway. They come from the node, unverified, like the
answer. With `restore_secrets` the answer text gets the secrets back but the logprobs keep the
placeholders the node saw. A non-streaming answer is held whole until its end. It has the same
budget as a stream, set by its `max_tokens`. All of one node's non-streaming answers share 12 MiB,
and the gateway holds at most 64 MiB of them. That is about 40,000 tokens of plain text, or about
8,000 with `top_logprobs` 20. An answer that does not fit is redone on another node, and that
node is not blamed. Stream longer ones.

### Which node served a request (operator keys only)

A key with `"served_by": true` (in `keys` in the config, or edited into the keys file), and
every API key that an **admin account** (`accounts.admins`) created on its account page, gets
two headers on every chat answer, streamed or not: `X-AIsAtHome-Served-By` (the node id that
answered; after a failover, the node that actually answered) and `X-AIsAtHome-Request-Id`
(the gateway's id for that attempt). Use it only for your own test runners and dogfooding:
ordinary users must not learn which volunteer served them (it would let them target or map
volunteers). The flag is ignored on `forward_users` keys (the front end's users never see it,
admins included), and other accounts' keys never get the headers. Keep `accounts.admins` to
the operator's own accounts: it also makes them admins in the chat. A key in `api_keys` has no flags; move it to `keys` as
`{"user": "...", "served_by": true}`.

### Unattended clients

A key with `"unattended": true` (in `keys` in the config, or edited into the keys file) belongs to
a client that runs tool calls without a person approving each one, such as a runner with
opencode `--auto`. The guards stop and hold for it on every node, an account's too (see "Guards"
below); a project's key is always treated so. Every other key and the chat get account nodes'
answers only flagged, and their users must approve commands themselves.

Every attempt is also logged, for every key, as `msg="chat request" req=<request id>
node=<node id> ok=<true|false>` (no user, no content); a failover shows as two lines.

### When a node fails in the middle of an answer

A node can go away while it answers: a BOINC pilot whose task BOINC stops (it pauses, leaves, and
the wrapper kills it 10 s later), a spot instance taken back, a laptop closed, a network drop. It
can also stall or its engine can fail. What the gateway does depends on what reached the client
(`gateway/redo.go`):

- **Nothing yet** (a non-streaming request, or a stream before its first chunk): the gateway redoes
  the whole request on another node, at most 2 times, with the same routing: the model or role,
  the conversation's model, the project's `min_node_ctx`, own nodes only, personal data. A redo
  waits for a busy node until the request's `queue_timeout_seconds` deadline, and at least 15 s
  after the failure. A paused node, such as a pilot that is stopping, takes no request, and a node
  that failed the request does not get it again, also not after it reconnected. An error event in
  the engine's own stream counts as such a failure: it is never passed on to the client. The client
  gets one answer, or 502 when the last attempt failed too. A request the gateway gave up on because
  its relay fell behind the node is not redone: it ends with 503 and `Retry-After`.
- **Part of a stream**: the stream ends, without `[DONE]`, with the error event `{"error":
  {"code": "node_failed", "message": "<what happened>; try again", "type": "server_error"}}`.
  opencode 2.x classifies it as a provider-side failure and retries the step with a fresh request;
  the OpenAI SDKs (Python, Node) raise an `APIError` for the application to retry.

Either way the node that failed is tried last, for 5 minutes and while another node is free, for
the requester's requests that repeat or continue the failed prompt (all of it, with hidden secrets'
placeholders compared without their per-request part): the client's retry carries the same
conversation, which the routing would otherwise send back to the node that holds it. The failure is
remembered before the stream's error event goes out, so a retry sent at once already avoids the
node. The requester's other conversations (a project's other sessions, also those that share a
long system prompt) keep their nodes.

Each attempt keeps its own usage record (`outcome: failed` for the failed one) and its credit under
the usual rules (none for a failed answer); the failure counts (below) add `redone` to the failed
node's row. The daily budget is charged for what reached the client: an attempt of which nothing
reached the client is charged only when the request ends with it (the 502), never when another node
redid it, so a redone request costs what its answer costs. A stream that broke off is charged for
what reached the client, not for what the gateway still held back (a tool call the safety check had
not released yet); the client's retry is a request of its own.

## Workload classes and science projects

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

### Campaigns and external results

A project's public record of what it ran and what came of it outside the network,
kept in the science database. What they mean for a project stays in its labels and its own code.

- A **campaign** is a named round of work (prove2me's trials): `id` (1-64 letters, digits, `.`, `_`,
  `-`), `title`, `status` (`preparing`, `running`, `finished`), `started_at`, `ended_at`, `labels`
  (as a task's), `text` (at most 4 KiB, line breaks allowed: for instance the project's closing
  words) and `items`, the things it works on (at most 200): `{id, title, url, role, labels}`.
- An **external result** is what an outside service said about a piece of the work (prove2me's
  verdict on a submitted proof): `source` (`prove2me`), `external_id` (the service's own id),
  `campaign`, `item`, `task` (the gateway task that produced it; all three optional), `url`, `state`
  (`pending`, `accepted`, `rejected`, `error`), `verdict` (the service's text, at most 1000 bytes),
  `labels`, `reuse`, `submitted_at` and `verdict_at`.
- A result's **`reuse`** says it was reached by reusing someone else's work, not the project's own
  (prove2me: an accepted submission whose proof is a theorem another user had already proved). It
  is `null` for the project's own work, else `{name, url, author, relation}`: the reused thing's name
  (at most 200 bytes, required), its page (under the project's `public_links`), its author (a public
  username on the outside service, 1-64 letters, digits, `.`, `_`, `-`) and how the result relates to
  it (a lower-case kind such as `same`, `part` or `import`). The writer sends it with the result. A
  later write without it keeps it, so a retry or a verdict from a writer that does not know the field
  never clears it; a `PATCH` sets, changes or clears it (`"reuse": null`).

Writes take the project's own key (401 without one, 403 with another project's):

```
PUT    /v1/projects/{id}/campaigns/{campaign}   create or replace the whole campaign: 201, or 200
                                                 with If-None-Match: * only create: 201, or 412 when it exists
PATCH  /v1/projects/{id}/campaigns/{campaign}   change the fields given; finish: {"status": "finished"}
DELETE /v1/projects/{id}/campaigns/{campaign}   remove it (409 while results refer to it)
POST   /v1/projects/{id}/results                create or update, by (source, external_id): 201, or 200
PATCH  /v1/projects/{id}/results/{result}       change its reuse or labels, by its public id: 200
DELETE /v1/projects/{id}/results/{result}       remove it
```

A result's `PATCH` takes `reuse` (an object, or `null`) and `labels` (the whole set), either or both;
its answer is `{"changed": ..., "result": ...}` without the external id. It corrects a result, or
backfills `reuse` on results recorded before the field, without the service's id, which only the
writer has.

A `PUT` with `If-None-Match: *` creates and never replaces: when the campaign exists it answers
412 Precondition Failed and changes nothing, even when the body is the same. The check and the insert
are one transaction, so of two such creates at once exactly one gets 201. A scheduled job that posts a
campaign under a name it computed uses it, so a second run never overwrites the first one's campaign.
Any other `If-None-Match` value is refused (400); without the header a `PUT` replaces, as before.

The writes are idempotent: the same body again answers 200 with `"created": false` (a result's
`PATCH`: `"changed": false`) and changes nothing (not even `updated_at`). The rules for times: a campaign that becomes `running` gets
`started_at` now unless it has one, one that becomes `finished` gets `ended_at` now unless it has one,
and one that is not finished has no `ended_at` (reopening clears it). A result that is not `pending`
gets `verdict_at` now unless it has one. A result with a verdict never goes back to `pending`: a late
retry of the submission changes nothing. A result's `campaign` must exist first. A project keeps at
most 1000 campaigns and 50,000 results (409 beyond).

**Campaigns that finish by themselves.** For a project with `campaign_auto_finish`, a task belongs
to a campaign when one of the configured labels has the campaign's id as its value (prove2me:
`trial` on its proof tasks, `campaign` on its submission tasks); a task without them, or made before
labels, belongs to none. Every 5 minutes the gateway finishes each `running` campaign of the project
that:

- has no task `queued` or `leased` (a submission is an ordinary task, so one still waiting keeps its
  campaign open),
- has at least one finished task (`done`, `failed` or `cancelled`),
- whose last task ended at least `idle_hours` ago, and
- has itself not changed for `idle_hours` (a campaign the project has just put back to `running`,
  by hand or with a new plan, is not finished under it).

Its `ended_at` is the last task's end (a done task's result `finished_at`, else when the task
ended), never before its `started_at`; `updated_at` is the time of the sweep. The log says
`campaign finished by itself`. A campaign that is `preparing` is never touched, and one that changes
between the sweep's read and its write is left for the next sweep.

A new task whose labels name a `finished` campaign of the project reopens it: `running`, no
`ended_at`, `started_at` kept (now if it had none); the log says `campaign reopened by a new task`.
A repeated create of an existing task reopens nothing; a create that replaces a cancelled task that
never ran (`repost_cancelled`, above) is a new task and reopens it. The sweep finishes the campaign again once
that work is over, with the new last end. The sweep and the reopen take turns, so a task created
while a sweep runs either keeps its campaign open or reopens it right after. A failed reopen is
logged and the task stands. `PATCH {"status": "finished"}` still finishes a campaign at once, for
instance with an `ended_at` of the project's choosing: an override the sweep never undoes (only a
new task reopens it).

A task whose `role` is one of `keep_finished_roles` never reopens a finished campaign: the campaign
keeps its status, `ended_at` and `updated_at` while that task waits, runs and ends. It is meant for a
step that follows finished work, such as prove2me's late resubmission of a proof the trial already
made (role `submit`); its verdict reaches the campaign as an external result, which never changes a
campaign's status. While a campaign is `running`, such a task belongs to it as any task does: it
keeps the campaign open and its end counts for `ended_at`. A task of any other role, or none,
reopens it as above (a late proof task is new work for the campaign).

Reads take no key for a project with `public_queue` (cached 15 s); another project's need its key:

```
GET /v1/projects/{id}/campaigns                  newest first (started_at, else created_at); limit (1-200, default 50), after
GET /v1/projects/{id}/campaigns/{campaign}       one
GET /v1/projects/{id}/results                    newest submitted first; campaign, item, source, state (comma-separated), limit (1-500, default 100), after
```

A campaign comes with its items in order and `results`, its results per state. The results list
comes with `counts` per state for the same filter without `state`, and `next` for the page after.

Everything they show is public, so everything is checked when written: ids and labels as a task's;
`title`, `text` and `verdict` refuse control characters, key-shaped strings (API keys, node tokens
`nt-…`, cloud and GitHub tokens, private keys) and e-mail addresses;
a `url` must be https, without query or fragment, under one of the project's `public_links`. A
result's `external_id` is in the writer's answer only, never in a read (a service's ids may let
others ask it about the submission, or who made it); its public `id` is `r-` and 16 hex characters
of a hash of `source` and `external_id`. Never in them: prompts, workers, node ids, operators,
accounts or keys.

**The accounts file and an older release.** The file is written whole at every change. A gateway, or
an `aisathome-gateway accounts` command, from a release older than the one that last wrote the file
therefore reads it and does not write it: when the file has a higher `schema` or a key that release
has no field for, every change (a sign-up, a key, a node, a setting, a hold) fails with "the accounts
file is from a newer release and was not changed", and the gateway logs `ACCOUNTS FILE FROM A NEWER
RELEASE` at start. Accounts, keys and node tokens that exist keep working, and an email account signs
in. So after a rollback the gateway serves, and changes wait until the newer release runs again;
nothing the newer release recorded (a consent, a setting) is dropped from the file. What that costs
while the older release runs:

- A waiting account is not let in, and nobody new can sign up.
- **A guard's hold of a node is kept in memory only** (the log says `HOLD NOT RECORDED`): it holds
  until the gateway restarts, and the restart into the newer release forgets it. Read the log for
  such holds before that restart and set them again by hand afterwards.
- A connector link that was verified stays unfinished on the account page; the newer release
  finishes it when it starts.

This holds for a rollback to a release that has this rule. A release from before it writes the file
when it opens it, also for `accounts list`, and drops the keys it does not know.

**The science database.** `state_dir/science.db`, SQLite (WAL), with the schema's version in its
`user_version`; the gateway brings it up to date at start. A database that is damaged, or from a
newer gateway, stops the start with a message saying so, rather than losing records. The version
a commit's gateway writes is published as data in `gateway/science_schema.json`
(`science_schema_version`): a deployment reads that file at the code commit it deploys, to know
before a deploy or a rollback whether an existing database fits the build (the same version or a
lower one does, a higher one does not). A change that adds a migration raises the number in the
same change; a test fails until it does. Backups: the
data volume's snapshots hold it like any file (SQLite recovers its write-ahead log as after a
crash), and once a UTC day the gateway writes a clean copy beside it, `science-YYYY-MM-DD.db`
(`VACUUM INTO`), keeping the two newest, so every snapshot also holds a consistent copy that opens
on its own. To restore one: stop the gateway, replace `science.db` with the copy, delete
`science.db-wal` and `science.db-shm`, restore the accounts file from the same snapshot (a connector
request the copy holds as verified is finished against it at start), start it. The credit ledger
(`credit.json`) is not part of it: a claim made after the copy was taken may already have moved the
unclaimed account's pilot credit and hosts to the claimant there (the move is saved before the
claim's own records, so a crash or a failed write in between leaves it too), and a restore leaves
them with that person even if someone else then claims the restored BOINC user. An unclaimed account
(`cx:…`) that the restored accounts file has, whose pilots in the restored copy are marked
(`ledger_at`) with credit, but that has no entry in `credit.json`, was merged since:
move its credit back by hand while the gateway is stopped, or restore `credit.json` from the same
snapshot too. Credit added since the snapshot is then lost, except that of pilots the restored copy
has (ended, not yet marked), which the next passes add again. Tasks are not in it: they stay one JSON file each. A
failed read or write answers 503 "science records unavailable, try again" and logs `science
database failed` with the operation, the project and the cause (a full disk, a damaged file), never
a record's content.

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
starts without it. The operations page (`/account/ops`)
shows them per project: name, when received, decision, reason, lead, and whether it is watched.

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

## Public statistics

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
  wait). `now` alone also has `pilot_slots` and `reach` ("Science reach", below), and `limit` with the counts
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
- `GET /v1/stats/credit` and `/stats/`: credit (see [credit.md](credit.md)).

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
the other: 29 open tasks waited on 2 busy slots with no pilot wanted. `now.reach` also counts the
GPUs the connectors can still bring, in sessions, as the pilots' demand counts them:

```
pilot_slots = Σ over the connectors whose pilots may serve a project with open tasks:
              coming + room (a pilot is one slot)
              coming = its pilots created (unsent) or bound and not connected yet (not unconnected)
              room   = min(max_pilots − its pilots not ended, mint_per_hour − those created in the
                       last hour, spend cap − its pilots not ended)
              0 for a connector that has not asked for its demand in the last 10 minutes (no bridge
              runs), or of which a pilot was unsent for 30 minutes in the last 3 hours and none was
              bound since (no machine takes its pilots)
reach       = Σ per project min(open tasks, spo × its science slots online
                                + sessions_per_slot × pilot slots of the connectors that may serve it)
              capped by spo × the slots of the nodes the projects with work may use
              + sessions_per_slot × pilot_slots
spo         = the largest sessions per slot the connectors count by (sessions_per_slot, or the measured
              one in measured mode), of those that asked for their demand in the last 10 minutes, else
              of all of them (2 without one); each connector's pilots count at its own
```

"May serve" is what the pilots' demand asks: the project's `agent_ok` and rules allow a pilot, and
some tier clears its `min_node_ctx`. `unsent_buffer` only paces pilot creation, so it is not counted.
A runner pool sized as ceil(reach / workers per runner) grows with the open tasks up to the GPUs that
can still come. Its new workers wait at their slot gates, the pilots' demand asks for pilots for them,
and the pilots that connect become slots online. When no pilot can come (`max_pilots` reached, no
connector asking, pilots left unsent), `reach` is the sessions of the slots online alone. The 3-hour
hold matters because the connector cancels its unsent pilots once the waiting workers are gone. Without
the hold the signal would clear within minutes, and runners would start again and again for pilots no
machine takes. A pilot bound ends the hold. Runners
should claim as many sessions per slot as `sessions_per_slot` says; in measured mode the gateway follows
what they do instead. Only projects with
`public_queue` count, as for `demand`; `reach` and `pilot_slots` are only in `now`, never in a bucket.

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

## A chat front end (Open WebUI)

A key with `"forward_users": true` lets a trusted front end speak for its users: the gateway
takes the user from Open WebUI's `X-OpenWebUI-User-Email` / `X-OpenWebUI-User-Id` headers and
applies that user's limits (and, for signed-in accounts, the account's budget). Such a key is
accepted **only** on the private listener `frontend_addr` (e.g. `":8081"`), never on the
public one, so a leaked key can neither pose as other users nor be used as an ordinary key.
Point Open WebUI at `http://<gateway>:8081/v1` over a private network and never publish that
port. The front-end key's `only_operator` also binds the accounts it carries. Its `user_limits`
(`rpm`, `concurrent`, `tokens_per_day`, as for a key) are the limits of each user behind it who has no
account; without `user_limits` those users have none of their own. The front-end key's own `rpm` and
`concurrent` still hold for all of them together.

With accounts, Open WebUI logs users in from headers set by the gateway's
`/account/auth` (`X-Auth-Email`, `X-Auth-Role`). That is safe only if the reverse proxy
removes any client-sent copies of these headers and Open WebUI is reachable only through
that proxy; the deployment's Caddyfile does both, and its browser tests check it.

## Accounts (sign-in, self-service keys)

An `accounts` section turns on sign-in with GitHub, Google and/or email, up to `max_keys` API
keys per account and a waitlist beyond the active-account limit. Set `file`, `public_url`,
`session_secret` (32+ characters) and at least one way to sign in; a provider is on when
both its client id and secret are set. `limits` (`rpm`, `concurrent`, `tokens_per_day`, as for a key)
are every account's limits, over its chat and all its keys together. `cookie_domain` (`aisathome.org`)
is the domain the session cookie is set for, so a chat on another host of that domain sees the
session; `chat_url` is where the pages' Chat link and a sign-in started from the chat
(`next=chat`) lead, and without it there is no such link:

| Provider | Fields | Redirect URI to register |
|---|---|---|
| GitHub (OAuth app, no scopes; `user:email` only with the user's opt-in) | `github_client_id`, `github_client_secret` | `<public_url>/account/callback` |
| Google (OpenID Connect, scope `openid`; `email` only with the user's opt-in) | `google_client_id`, `google_client_secret` | `<public_url>/account/callback/google` |

Only the provider's user id is stored: `gh:<numeric id>` or `google:<sub>`. No name or token, and
no email unless the user opts in to notices (below). Google's ID token is checked against Google's published keys (RS256, issuer,
audience, expiry, nonce) and the flow uses state and PKCE. The same person signing in with
GitHub and with Google gets two separate accounts. Manage accounts with
`aisathome-gateway accounts list|limit|close|open|add|activate|waitlist|ban|contacts|contact-clear|notice` (nodes: see
below); `list` with `-config` also shows the limits each account has and its weighted tokens
used today (UTC), the account page's number, from `state_dir/budgets.json`, and its use over all
time from the usage log (`usage_log`): requests (a retry on another node counts again), prompt +
completion tokens and the UTC day of the last request; "-" when there is no log. Run it as the
gateway's own user (in a container: `podman exec aisathome-gateway aisathome-gateway accounts
...`), otherwise the file may become unwritable for the gateway. `waitlist` holds an account
back until you `activate` it. The usage log names accounts by a pseudonym (an HMAC of the id),
never by their GitHub, Google or email id.

### Contact address and notice

- **Opt-in.** Under the sign-in buttons is an unticked box, "Email me about important changes
  and outages". Its state travels with that one sign-in (the OAuth flow cookie, which the
  callback clears, or the pending email sign-in in memory), and only a same-origin form post
  carries it: `GET /account/login` never asks for an address. Ticked, GitHub's flow adds scope
  `user:email` and the gateway keeps the primary address if GitHub marks it verified; Google's
  adds scope `email` and the address is kept only if `email_verified` is true; email sign-in
  keeps the address as typed once the code or link proves it. Without a verified address,
  sign-in still works and the account page says that none was available. An unticked sign-in
  leaves an earlier choice as it is.
- **Stored.** `contact_email`, `contact_consent_at` and `contact_source` (`github`, `google` or
  `email`) in the account's record, nothing else. Never shown publicly (the account page shows
  it masked), never logged, never in the usage log, never sent to nodes. Turning it off on the
  account page deletes it at once; `accounts ban` and `accounts contact-clear <id>` delete it
  too. "Connect email" on the account page runs the provider's flow again with the scope, for
  the signed-in account only; an email account types its sign-in address instead, which must
  match the stored hash.
- **Writing.** `aisathome-gateway accounts contacts [id]` lists the addresses with consent time
  and source, for the operator to write from by hand. Nothing is mailed automatically.
- **Provider setup.** A GitHub OAuth app needs no change (scopes are asked per sign-in). For
  Google, add the `.../auth/userinfo.email` scope (non-sensitive) to the OAuth consent screen's
  data access.
- **Notice.** `accounts notice set "<text>"` (one line of plain text, at most 300 characters),
  `accounts notice clear`, and `accounts notice` to show it. It lives in the accounts file, so
  the running gateway shows it within seconds. The account and email sign-in pages show it as a
  banner with a Dismiss button (a cookie with the notice's id, so a new notice shows again).
  `GET /account/notice/chat` gives it in Open WebUI's banner format (v0.11.4,
  `GET /api/v1/configs/banners`): point that path of the chat at the gateway in the reverse
  proxy, and the chat shows it, dismissible, above the conversation. The text is escaped for
  Markdown and HTML, so it is shown as typed.

## Volunteer nodes (self-registered)

**Every node is untrusted**: a volunteer's, a pilot and a config token's alike,
the maintainer's included; whoever controls a machine can read what it serves. The one exception
is no trust: a requester's **own nodes** (standalone nodes registered to the requesting account,
not its pilots) may get what that requester sends, its personal data included, since that is its
own data on its own machine. Nothing here is confidential; the measures below make keeping or
misusing data harder and more visible ("hardened, not confidential"). Until 2026-11-20 config
tokens could be marked `"trust": "trusted"`; that and the other trust fields (`min_trust` on keys,
accounts and projects, a connector's `trusted_users`, `model_check.include_trusted`) are now
accepted and ignored, each named once in the log at start (`removed config field ignored`). A key,
account or project that had `min_trust: "trusted"` is served by every node now; `only_operator`
and an account's "only my own nodes" still restrict where requests go.

Signed-in active accounts add nodes on the account page ("Your nodes"): up to 10 node tokens
per account (`max_nodes_per_account`), shown once on their own page with a Copy button
(as new API keys are), stored as SHA-256 hashes in the accounts file, revocable there. At
the limit the page says "You have 10 of 10 nodes. Revoke one to add another." The limits
were raised on 2026-10-22 (from 3 per account, 3 connected per address and 10 over all): the
share cap below is what limits how much of the traffic one operator sees, however many nodes it
runs, and low node limits only kept volunteers with several GPUs out. A
token looks like `nt-<node id>.<secret>`; the gateway assigns the node id (`n-<8 hex>`), and
the node agent takes it from the token, so a node needs only its token. Config tokens keep
working; ids of the form `n-<8 hex>` are reserved for account nodes. In the usage log an
account node's operator is the account's pseudonym, and `self_served` marks requests an
account's own node answered.

**Linking a node without a token** (`gateway/nodelink.go`; RFC 8628 style). A node
with no token asks `POST /v1/node/link` (no authentication; JSON: what it reports about itself,
`name`, `gpu`, `vram_mib`, `os`, `agent`, all optional and unchecked) and gets a `device_code` (its
secret for polling), a `user_code` such as `KXQT-4821`, `verification_uri` (`<public_url>/link`),
`verification_uri_complete` (with `?code=`), `expires_in` 600 and `interval` 5. The person opens the
link on any device, signs in (the sign-in comes back to the link), and the page shows the code, the
node's details, what approving does, the warning to approve only a code a machine of one's own shows,
and the operator terms line of "Add a node". **Approve** creates the node exactly as "Add a node" does
(active accounts only, `nodes_closed`, `max_nodes_per_account`, `max_nodes`; the operator terms are
accepted unless the account chose science only), with `"via": "link"` on the node and
`"via": "node-linked"` on an acceptance it records; **Deny** refuses it. The node polls
`POST /v1/node/link/poll {"device_code"}`: `pending` (with `interval`), `slow_down` (polled too fast:
the interval grows by 5 s), `approved` with `token` and `node_id` (once; the link is then gone),
`denied`, or `expired` (also for an unknown or used code). Codes live only in memory, as HMACs under a
key made at start, for 10 minutes and one use; a restart drops pending links. The token exists in clear
only between the approval and the node's next poll; a node approved but never picked up (within 10
minutes, and at least a minute after the approval) is revoked. Limits, in memory only: 20 codes per
address in 10 minutes and 60 an hour, 300 an hour over the gateway, 500 pending at once; 10 wrong codes
per account an hour and 30 per address; only an active account looks a code up (a waitlisted one is
told to come back). Caddy must send `<domain>/link` to the gateway (the deployment's Caddyfile does).
Against RFC 8628's remote phishing (someone sends a person their code, and the person approves it), a
linked node is **not the account's own node until its owner confirms it once** on the account page
("This is my machine", recorded as `"confirmed"` with its time). Until then it gets
none of the account's personal data (such a request is refused as with no own node), and the account's
other requests reach it only as they would a stranger's node. The account page and the approval page
say so. Chat stays behind the operator terms exactly as for any node.

**Nodes without an account** (`gateway/anon.go`). `POST /v1/node/register`
(`{"accept_terms": true, "agent"}`, no authentication; the installer calls it after its speed test,
`install.sh --anonymous`, `node.sh`, the Windows setup page's "Start without an account", or
`aisathome-node register -accept-terms`) makes an unclaimed account `ax:<32 hex>` with one node
`a-<8 hex>` and answers its token `nt-a-<8 hex>.<secret>` once (stored hashed, as any node token). Hard
rules, not settings: such a node serves **science only** (no chat, API or agent request of a person,
whatever `chat_rules_off` or a key's consent say; its account never counts as having accepted the
operator terms); it gets **no science until the model check admitted it**: its first work is probe
prompts only, from the **admission set** (`model_check.admit_references`, other prompts than the secret
set, so registering never shows anyone a secret-set prompt), every `model_check.admit_seconds` (default
20) on average, and it is admitted after 3 passed checks (each 4 probe prompts, the same KL and flip limits as the check), normally within minutes;
one failed check before then holds it (rule `model-check`), and after admission a fail result holds it,
both whatever `model_check.withhold` says. It announces exactly one model, and admission holds only for the model its checks were of (back with another model, its checks start afresh). Without the model check, registering is refused (503); a node
whose model has no reference is never admitted. It earns **no credit** (its usage records carry none,
and nothing goes to the ledger), so nothing moves when it is linked; it is listed nowhere public. Agent
calls of a project with `pilot_probation_ok` may use it during probation, as pilots. Limits: 3
registrations per address a day and 30 an hour over the gateway (in memory only; a restart forgets
them), a pool of `max_anon_nodes` (default 25) apart from `max_nodes`, `anon_closed` and `nodes_closed`
stop new ones, at most 2 connected per address (account nodes keep their 10). Retention: one that never
connected is deleted 24 hours after it registered, one not seen for 90 days is deleted, and a held one 24
hours after its hold (its last
connection is written at most once an hour). `GET /v1/node/self` (its own token) tells the node's local
page its state: `checking` (with `checks_passed` of `checks_needed`), `admitted`, `held` (no reason
given), `offline`, `no_check`. **Linking**: `aisathome-node link` on such a node sends its token with
`/v1/node/link`; the approval page says it ran without an account; approving creates a new node on the
account as any link does (unconfirmed until "This is my machine"), and once the node picked up its new
token the `ax:` account is deleted. A held node cannot be linked.

Routing and protections:

| What | Rule |
|---|---|
| Personal data (email addresses, card numbers, IBANs, Norwegian ID numbers; `gateway/internal/privacy`) | the requester's own nodes only. If none of them is online it is **refused at once**, 400 with `"code": "personal_data"` and the users' rule: "This looks like personal data (an email address). Personal data isn't allowed in chats on AIs@home: answers are computed on volunteers' machines. Remove it and try again. …", naming the kind found, never the value. An own node that is online but busy is waited for as any node; in the two minutes after a gateway start a request of an account with registered nodes waits for them to reconnect |
| Requests with `tools` (agents) | other people's nodes only if the key allows it **and** the node's account is past probation. An account's keys follow the account's "Where your requests run" (any node, or my nodes first: allowed; only my nodes: no stranger's node at all); config keys have `volunteer_agents`. The chat (Open WebUI) never carries consent |
| Probation | `accounts.node_probation` (Go duration, default `0`: none) from the account's first node token; revoking and recreating does not reset it |
| Share cap | no operator gets more than about a third of the conversations placed in the last 10 minutes while other nodes are free (soft: if only its nodes are free, they serve). A conversation counts once per window, however many turns go to the node that holds it |
| Per address | at most 10 connected account nodes per client address (IPv6 per /64; the rightmost `X-Forwarded-For` from loopback or a `trusted_proxies` peer, i.e. Caddy) |
| Own nodes | per account, "Where your requests run": "my nodes first, then any" (default, `node_pref` empty), "only my nodes" (`only`) or "any node" (`any`), for its chat and all its API keys, with or without tools; "only my nodes" applies on top of a front-end key's `only_operator` (if they differ, no node serves), and to a request already waiting for a node when it is saved |
| Cut-off | revoking a token, `accounts ban` or `accounts node-revoke` drops the node within ~2 s (no restart); requests in flight on it fail over to another node if no output was sent yet |
| Guards | answers from every node but the requester's own (pilots included): tool-call arguments are held back until the call is complete and their decoded values (not the JSON text, whose `\n` escapes made words such as `ncat` out of nothing) are checked for download-and-execute (`curl … \| sh`; piped into python, node, ruby, perl or php only when the interpreter gets no program from its arguments: `\| python3`, `\| python3 -`, `/dev/stdin`, an interactive flag, `python -m code`, an inline program that itself runs code such as `exec(sys.stdin.read())`, a substitution where the program goes, or a later stage of the pipeline that is a shell, so `curl … \| python3 -c '…'` and `curl … \| python3 parse.py` read the download as data and pass; `python3 <(curl …)` and `node -e "$(curl …)"` count; a shell counts whatever follows it), credential paths (`~/.ssh`, `~/.aws`, `.env`, `id_rsa`; excused if the request names them), encoded commands and file uploads (`curl -F @…`, `scp`, netcat fed from a file, a here-document or a pipe: read only in shell commands and shell scripts, never in other files, so Lean's `have nc : a < b` passes); web addresses that appear nowhere in the request and are not a known source are only flagged (`guard_known_addresses`: agent clients compact long conversations into a summary, so an address the agent read from its own workspace hours before, such as Mathlib's git address in a lakefile, is gone from the request; a known source must be one plain shell word: a plain host name, and after it no quotes but closing ones, no backslashes, `$`, backticks or braces, which would join more text into the host, and at most 1,024 bytes; a path entry matches only a plain path, without `.` or `..` segments or percent-escapes). The stream itself must be well-formed: tool-call pieces after the calls were completed (`tool-call-after-finish`), keys that differ from the stream's only in case, and a chunk the guard cannot read exactly as a client would (`malformed-chunk`: not one JSON object, a key given twice, tool calls of another shape than a list of pieces with a whole-number index from 0 to 255 and string names and arguments, or tool calls anywhere but in a choice's `delta`) stop the answer as well; numbers are read as written, so a valid number beyond a float64's range is no reason to skip a chunk. The guard reads each chunk as the node wrote it, before the gateway re-encodes it (to name the model or drop logprobs). The legacy `function_call` is held and checked as tool calls are, and released in its own shape (also in a non-streaming answer, as `message.function_call`). Non-streaming answers are checked again as assembled. **On an account's node (`n-`) these rules only flag**, unless the request comes from a project's key or a key with `"unattended": true` (no person approves its tool calls; "Unattended clients" above), which keep the stop and hold on every node: the call goes out, nothing is retried, the node is not held, and the event is logged and kept with its evidence as `flagged` (usage log `guard: <rule>`, outcome `ok`). The guard cannot tell an honest model reading a credential file from an attack, and stopping such answers could hold every node of the network on one agent's retries; the defence is the client's own command approval (site: "API and opencode"). The stream rules below still stop on every node. On a node without an account, a config token's node or a pilot, a flagged call is never released, and the request is not sent to another node (no node may answer it unchecked): it fails with 502, the node is **held** (no requests until `accounts node-clear`) with its rule, a reason in the guard's own fixed words naming the pattern (e.g. "netcat sending a file to a host and port"), the request id and the **evidence** (below), and the event is logged without content (usage log `outcome: blocked`, `guard: <rule>`; the log line has rule, reason, node and request id, never what matched). An **official installer** (`guard_official_installers`: every word of the download command is an `https://` address of the list or a flag that only quietens, fails, follows redirects or asks for https, such as rustup's `curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs \| sh`) is stopped the same way, but the node is not held: honest models suggest these installers, and a hold for one took half the network's capacity for hours (2026-11-19). It is still stopped because the guard reads one command, not what the installer does with its arguments and environment, and a node can read the list too; so the list decides only whether a node is held, never what reaches a client. A second address, a proxy, a config file, `http://`, another path, a second command, an expansion, a redirection or a quote inside the substitution, or another blocking call in the same answer holds as before. Unknown addresses are only flagged: the answer reaches the client, nothing is retried and the node is not held; the usage log records `guard: unknown-address` (in a tool call) or `guard: unknown-address-in-text` with outcome `ok`, and nothing of the address. Honest coding agents write such addresses all the time (package indexes, documentation, git clones), and the guard cannot tell them from one a node injected; a download piped into a shell is stopped whatever its address. A **package install from an unknown index** blocks and holds like the other rules (`install-source`, "a package install from an unknown index"): the index's build and install scripts would run on the client. It reads shell commands and shell scripts as above and, for an install only, every address with `://` in it: `pip`/`pip3`/`python -m pip`/`uv pip`/`pipx` install, download or wheel (`--index-url`, `-i`, `--extra-index-url`, `-f`/`--find-links`, a direct `https://` or `git+https://` requirement, `-r https://…`), `pip config set`, `uv add`/`sync`/`lock`/`tool install` and the index flags of `uv run`/`uvx`, `npm`/`pnpm`/`yarn`/`bun` installs (`--registry`, a URL or tarball spec) and `npm config set registry …`, `npx --registry`, `cargo install`/`add` (`--index`, `--git`), `GOPROXY=… go …` and `go env -w GOPROXY=…`, `gem install --source`/`gem sources --add`, `conda`/`mamba -c https://…`, the environment variables these tools read (`PIP_INDEX_URL`, `UV_INDEX_URL`, `npm_config_registry`, ...; assigned anywhere in a command, such as `make PIP_INDEX_URL=…`, and in `echo … >> file` or `echo … | tee`, but not printed or in a comment), and a package manager's own source file written by a write or edit tool (`.npmrc`, `.yarnrc.yml`, `pip.conf`, `uv.toml`, `.condarc`, `.gemrc`, `.cargo/config.toml`, `requirements*.txt`, `yarn.lock`, `pnpm-lock.yaml`; read raw and with JSON, TOML and YAML escapes such as `\/` and `\u002f` decoded; a whole `package.json` or `package-lock.json` that is valid JSON is decoded and read by its structure: every address but the project's own links at the top level of `package.json` (`homepage`, `repository`, `bugs`, `funding`, `description`, `author`, ...) and a package's metadata in a lock file (`funding`, `license`, ...), so dependency maps, `overrides`, `resolutions`, `resolved` and `version` always count; in an edit of these files, which shows no level, every address counts). An index is known if the request names its host (as a whole word: `github.com` does not name `hub.com`; punctuation such as curly quotes ends a word, an IPv6 address matches in any of its forms, and a host longer than DNS allows, 253 bytes, is never named; this holds for flagged addresses too), it is a `guard_known_addresses` source, a local or private address, or a registry the tools use by default (`pypi.org`, `files.pythonhosted.org`, `download.pytorch.org`, `registry.npmjs.org`, `registry.yarnpkg.com`, `proxy.golang.org`, `rubygems.org`, `crates.io`, `conda.anaconda.org`, `repo.anaconda.com`); such an install is at most flagged as an unknown address. A plain `pip install requests`, an address in an `echo`, a comment or a README, and arguments a run command passes to its package (`npx tool https://…`) are no install source. These are tripwires for crude attacks, not answer checking |
| Context | a request goes only to nodes whose announced context fits its estimated prompt plus `max_tokens`. The estimate is the gateway's own count of the rendered prompt plus 1% and 16 tokens (on 713 real requests the count was never under the node's and at most 47 over); without `tokenizer_file` it is a third of the rendered bytes, which is safe but runs up to 1.4 x real. Rendered means what the model sees: reasoning the template drops does not count; if no node fits that, prompt plus 4,096 tokens is enough (llama-server ends the answer at the context limit). If none fits even that: 400 `context_length_exceeded`. `/v1/models` advertises per model the smallest context among connected nodes (ignoring announcements below 8,192 when larger ones exist) |
| One model per session | nodes of different tiers serve the same roles (`deep`, `agent`) from different files under different model names (`qwen3.8-27b` on 24 GB cards, `qwen3.8-27b-q3` on 16 GB). A request that continues an answered conversation of the same requester (its rendered prompt is longer than and starts with all of that conversation, its answer included, byte for byte; secret placeholders compare without their per-request nonce; clients send no common session id, so the gateway recognises it from hashes, keeping no text) goes only to nodes serving the model that answered it, for 24 hours after the last answer. If none is free it waits like any request; if none is online after the queue time: 503 naming the model ("this conversation started on ..."), never a silent switch. A request that names a model is not held. Answers name the model that answered in `model`, streamed or not |

The account page shows each node as online, busy, offline, probation, paused (by the
volunteer in the local node UI) or held (by a guard), with a generic reason only.

The page has three tabs, each a page of its own that works without a script: **Contribute**
(`/account`, the default and what an unknown `tab` shows: a summary line, "Your nodes", "What your
nodes serve" and the BOINC card), **Use** (`/account?tab=use`: today's tokens, the chat, "Where your
requests run", API keys) and **Account** (`/account?tab=account`: username, email notices, sign-in
and linked accounts, sign out). Only the open tab is rendered, and a form's answer lands on its own
tab. "Your nodes" is one table for installer nodes and for the computers attached through a
connector such as BOINC, one row per node, with what else the page knows about it (node id, work and
speed; a computer's recent BOINC tasks) under its Details. Once a linked connector account has run a
first task, its card is one line ("BOINC is set up") with the attach command, password and key
behind a disclosure. A link to a part that moved to another tab (`/account#keys`, `#routing`,
`#use`, `#username-card`, `#contact`) shows a note on the default tab that leads to it.

"Your nodes" has two columns for what a node does now, for installer nodes and BOINC computers alike:
**Working on now** (a science task by its project and task label, linked to the project's page; people's
requests only as a count, "2 chat or API requests", never what was asked or answered, of which kind, or
by whom; "Nothing" when idle, a dash when not connected) and **Speed** (the node's average output
tokens per second over its last answers, at most 50, as the gateway timed them: an average, not a live
meter; for a BOINC computer, of its running task). The summary line adds up the speeds of the nodes
that are connected. `GET /account/nodes/live` answers the same for the signed-in account's own nodes,
as JSON: `summary`, `working`, `total`, `speed`, and per row in `nodes` its `key` (the node id, or
`<connector>:<host>`), `status`, `badge`, `note`, `connected`, `science` (`text`, `detail`, `href`),
`people` (the count in words) and `speed`. It takes the session cookie and only a request from the
page itself (401 signed out; 403 from another site, for a closed account, or for a waitlisted one
without a computer), is never cached and has no CORS header; it takes no parameters, so there is no
way to name another account's node. The Contribute tab with a table of nodes loads one script file of
the gateway (`/account/assets/account-live.<hash>.js`) that asks it every 15 seconds while the tab is
in view (4 requests a minute per open tab, each the reads of a page load without the page; it stops
while hidden, doubles its wait after an error up to 5 minutes, and stops when signed out) and
rewrites those cells as text. That tab's CSP names exactly that file and that request
(`script-src <public_url>/account/assets/account-live.<hash>.js; connect-src
<public_url>/account/nodes/live`); the Use and Account tabs load no script, and a page that shows a
secret once (a new API key or node token, a BOINC password) never loads this one. Without the script
the page is as it was loaded. The Use tab says what "my nodes" means for "Where your requests run":
installer nodes added with a token or confirmed after a link, never BOINC computers, and it warns an
account without such a node before it picks "Only my nodes".

Operator commands (the gateway applies them within seconds):

```bash
aisathome-gateway accounts nodes                  # node tokens, held nodes, settings
aisathome-gateway accounts nodes close|open       # stop or allow new node tokens
aisathome-gateway accounts nodes limit 25         # node tokens over all accounts (max_nodes, default 25)
aisathome-gateway accounts nodes per-account 10   # node tokens per account (max_nodes_per_account, default 10; "default" unsets it)
aisathome-gateway accounts nodes anon close|open  # stop or allow new nodes without an account (anon_closed)
aisathome-gateway accounts nodes anon limit 25    # the pool of nodes without an account (max_anon_nodes, default 25; "default" unsets it)
aisathome-gateway accounts node-revoke n-1a2b3c4d # delete one node token (a node without an account's too: a-…)
aisathome-gateway accounts node-clear n-1a2b3c4d  # let a held node serve again (a pilot: also lift the host hold it made)
aisathome-gateway accounts host-clear boinc host 11 # lift a connector's hold on a host (or "user 5")
aisathome-gateway accounts guard-log [n-1a2b3c4d] # recent stops, holds and flags with what matched (14 days)
aisathome-gateway accounts node-checks [7] [n-1a2b3c4d] # answer checks and signals per node over the last days
aisathome-gateway accounts host-classes [7] [-cells] [-hosts hosts.jsonl] # the same and the model check by host class (reported, never checked)
aisathome-gateway accounts node-failures [7] [n-1a2b3c4d] # how attempts ended per node and model (tier): cut, context exceeded, parse errors, failures, refusals
aisathome-gateway accounts rules [7] [-rates 150,200,250] # every check: mode, limits, what it flagged; the speed what-if; model check coverage
aisathome-gateway accounts routing own-only       # emergency: every request, waiting ones too, only to its sender's own nodes (no stranger's node serves anything, science neither); "any" to undo
aisathome-gateway accounts ban gh:12345           # also deletes the account's node tokens
aisathome-gateway accounts ban gh:12345 "the terms of use, 4.2: keeping prompts" # with the rule: its BOINC users get one email ("Ban emails")
```

**Evidence.** Every stop, hold and flag keeps what matched: a fragment of the **node's answer** (the tool call's decoded arguments with its name, the answer's text, or the stream chunk; never the request), at most 300 bytes around the match, with secrets in the formats the request redaction knows replaced by their kind (`ghp_[redacted]`, also one that only starts or ends inside the fragment), line breaks as spaces and control or format characters (escape sequences, bidirectional overrides, invalid UTF-8) as `\u` escapes; where it matched (`tool call <name>`, `answer text`, `stream`), the host of the address it names, the request id, the node and the time. A hold keeps it in its record in the accounts file (in `state_dir/unrecorded-holds.json` while that write fails); the last 200 events of every kind (`held`, `stopped` for an official installer, `flagged`) are kept in `state_dir/guard-log.json` (in memory without a `state_dir`). Both are **kept 14 days** (GDPR, data minimisation: long enough to look at a hold after a weekend): older log events are dropped on reading and saving, and a hold's evidence is removed from the accounts file (the hold stays until cleared) and never shown after that; a guard log that does not parse is deleted, not set aside. Admins only: the ops page's "Held nodes" card, `accounts nodes` and `accounts guard-log [node]` (as of the gateway's last save, every 5 s; needs `-config` with the `state_dir`, not the accounts file). The fragment can repeat what the node copied from the conversation into its answer.

A hold shows on `/account/ops` (card "Held nodes": node, rule and reason, what matched, since when, connected or not) and in `accounts nodes`, and raises a `node-held` health warning with its rule and time until it is cleared. An admin can clear it on the page too ("Clear hold": the same change as `node-clear`, a same-origin form post, and only the hold the page showed, so a newer one stays); the gateway logs that clear with node, rule and the admin's pseudonym. A guard's hold is written to the accounts file. If that write fails, the node stays held
and the gateway retries every few seconds, logging `HOLD NOT RECORDED` each minute
until it succeeds; `node-clear` works once the hold is in the file. Until then the hold is kept
in `state_dir/unrecorded-holds.json` (with its evidence for at most the same 14 days, and the
host and user holds a pilot's hold makes), so a restart holds the node still; the file is removed
once every hold is recorded, and one that cannot be read stops the start. Without a `state_dir`
a restart before then forgets the hold. More than 1024 unrecorded holds hold every node until a
restart.

Beyond `max_nodes` the page says "the network is full for now" (there is no waitlist for
nodes).

### Answer checks and node signals

The gateway pays per token only for tokens it can show came from the model (node verification). Every answer that can earn credit (`ok`, `cancelled`, `preempted`),
from every node, pilots alike, is checked against three rules no honest node
breaks, all from what the gateway itself counted and timed (`gateway/verify.go`):

| Rule | Fails when | Why no honest node fails it |
|---|---|---|
| `speed` | output tokens > `speed_burst` + `speed_rate` × the answer's duration (from sending the request to the node to its end) | Set both from your own nodes' measured speeds per speculative-decoding setting, with a margin for faster cards and speculation (the burst covers short answers the gateway counts in one go). A node that pads without running the model sends thousands of tokens a second. The defaults are deliberately generous; keep the values you deploy private, since an exact ceiling tells a cheater how fast it may pad |
| `reasoning-budget` | reasoning tokens > the budget + the message forced at it (+ 32 tokens and 2% for counting the text again) | The budget is the request's `thinking_budget_tokens` (or `reasoning_budget_tokens`), else the nodes' default (`node_reasoning_budget`, the installer's 8,192, with its message). llama-server stops thinking there itself |
| `max-tokens` | output tokens > the request's `max_tokens` (+ 32 tokens and 2%) | llama-server never writes past it. Output past it already earned nothing; now the whole answer is in question |

Without `tokenizer_file` only `speed` runs, on the node's clamped count. A failed answer's usage
record lists the rules (`checks`), the gateway logs a warning (`answer failed a check`, with node,
rules, tokens and duration, no content), and the operations page counts it per node. What happens
next is the switch `verify.mode`:

- `observe` (the default): nothing else; credit is unchanged. Run it on our own nodes first and
  read `accounts node-checks` before enforcing.
- `enforce`: the answer's credit is voided: it earns nothing, in the ledger and in a pilot's record,
  and the record's `voided` says what it would have earned.
- `off`: no checks.

```json
"verify": {"mode": "observe", "speed_rate": <tokens per second>, "speed_burst": <tokens>,
           "node_reasoning_budget": 8192, "node_budget_message": "(Thinking budget reached; answering now.)"}
```

All keys are optional (the reasoning values shown are the defaults, the installer's;
`node_reasoning_budget: -1` checks only budgets a request sets). The public wording is "spot-checked".

**Checks and rules** (`gateway/rules_ops.go`, `gateway/internal/rulestats`). To decide when and at
which limits to enforce, the operations page's card "Checks and rules" and `accounts rules [days]
[-rates 150,200,250]` show every answer check and the model check: its mode, its limits as the gateway
loaded them, what it would catch, and over a window (7 days on the page, from the hour 7 days back;
the command's days likewise) the answers checked (those that can earn credit) and flagged, with the
distinct nodes and accounts. An account is told by the node's id, as the gateway assigns them: an
account's node (`n-`) and a pilot (`p-`, whose account may be one a connector made for a user not linked
yet) count under their operator; a node without an account (`a-`, its operator a pseudonym) and a node
on a config token (any other id, its operator a label) count under none. For `speed` the flags are computed again at the
current limits from each record's tokens and time (the count recorded when checked is shown when it
differs); the other two rules' limits are each request's, so their flags are the recorded `checks`.
For `speed` it also shows a **what-if**: the answers, nodes and accounts that would fail at other rates
(default 150, 200 and 250 tok/s; `?rates=` on the page, `-rates` for the command) and at the current
one, at the current burst; the share of answers inside the burst (they can never fail); and the highest
rate an answer needed, `(output - speed_burst) / seconds`, its maximum and 99th percentile over all the
answers checked. The output is the record's `tokens.completion`, except for an answer cut at
`max_tokens`, whose count is capped there: then the least count that rounds to `signals.tps` over
`usage.duration_ms` (the check's own count to a tenth of a token per second), so the what-if never fails
an answer the check passed; a live answer uses the check's own count. The trade-off: after a restart
and in the command, such an answer that failed by less than that rounding (a tenth of a token per
second) can count as passing. So no field was added to the usage record. The record keeps no mode
either: a rule's answers are those it runs on under the config in force (none when `verify.mode` is
off, or for the two token rules without `tokenizer_file`). The reasoning-budget rule runs only on
answers with thinking on and a budget in force; the record keeps neither the budget nor thinking off, so
its answers are those with thinking on as the gateway saw them live, and from the usage log those with
reasoning tokens counted (`signals.reasoning` above 0: an answer that thought nothing at all is not
counted there), and with `node_reasoning_budget: -1` (only budgets a request sets) the card says it
cannot tell. The max-tokens rule's answers are those the gateway counted itself (`counted: "gateway"`):
a node's own count is clamped to `max_tokens` and can never fail it. The command reads the log as the
gateway's start does: a line that is not a record, or longer than 1 MiB, is skipped, and it says how
many it skipped. The what-if decides each rate as the check does, `output > speed_burst + rate x
seconds`, so the two agree at the exact limit; the needed rate is shown for reading. Nodes
without an account are held on a failed model check whatever `withhold` says (their admission). For the model check
it shows the **coverage**: of the nodes that answered in the window, were seen by the check in it or
are online (the page), how many have a check in it and which never had one, the checks in it that
passed, failed or could not be judged (of each node's latest 25), and the probe prompts never
answered, all time (the check keeps no times for them; a pilot that leaves or is preempted leaves its
probes unanswered). The page's window is filled from the usage log at start and from each answer
after, in memory, by the hour; per hour it keeps the 4,096 largest needed rates and 65,536 nodes and
accounts, beyond which the counts are lower bounds and say so. The card and the command change
nothing.

**Signals** (`gateway/signals.go`, `discard.go`): each usage record also carries `task` (the
`X-Aisathome-Task` a project's request named, a well-formed task name) and `signals`: `tps` (output tokens per second
of the gateway's time), `reasoning` (reasoning tokens), `finish` (the node's `finish_reason`; `length`
is an answer cut at `max_tokens`), `tool_calls` and `bad_calls` (no name, or arguments that are not a
JSON object), and for generated text of 400 bytes or more `text` (`gz`, compressed over raw size;
`rep`, the share of repeated word 6-grams; `odd`, the share of unusual characters) and `degenerate`
(beyond the tails of honest agent text measured on our own prove2me transcripts). A **discarded** answer, one
whose requester's next prompt starts with the prompt it answered but not with the answer (a retry or
regenerate), is named in the record of the request that discarded it: `discarded: [{"req_id", "node"}]`. These are numbers only,
computed in memory; no text is kept. None of them changes credit: they are compared per node with the rates
of the maintainer's own nodes, and decide what a person, and later the replay sampler, looks at. Honest rates of
discarded answers and `length` endings are still to be measured on our own nodes.

**Overlap with the prompt** (`signals.copy`, `gateway/internal/overlap`). Text the model predicts well passes
any check of its likelihood, and nothing predicts better than the prompt it was just given: an honest
answer padded with a copy of its prompt up to `max_tokens` would earn several times its credit. So each
answer that can earn credit also records `copy: {"words", "copied", "run"}`, defined so that a script
over stored transcripts computes the same numbers:

- *answer*: the generated text the gateway counts for credit: the reasoning, the end of thinking
  (`</think>`), the answer and its tool calls as the chat template renders them (one `<parameter=…>` per
  argument, string values as they are), without a continued assistant message the engine streamed back;
  for a cancelled answer, what reached the client. At most its first 256 KiB, cut on a character.
- *prompt*: the request as the chat template renders it (the `<|im_start|>` … `<|im_end|>` form the
  node's engine sees, with the tool definitions). A script that joins the messages' texts with
  newlines instead differs only where the template writes a marker onto a word (`<|im_end|>` after a
  message's last word).
- *words*: the maximal runs of characters that are not white space (Go's `unicode.IsSpace`, as
  `strings.Fields`; Python's `str.split()` also splits at U+001C–U+001F).
- an answer word is *copied* when it lies inside a run of 8 consecutive answer words that also occurs,
  word for word, somewhere in the prompt. `words` is the answer's word count, `copied` its copied
  words, `run` the longest stretch of consecutive copied words. Answers under 8 words have no `copy`.

The gateway hashes the 8-word runs (64-bit; a false match is negligible), so the memory is bounded by
the answer and a 180k-token prompt is read once, in about 5 ms. Honest answers copy little prose, but
tool calls that edit a file copy the text they replace, so `copy` has no honest tail yet and flags
nothing: it is collected to set one.

**Output length against other accounts** (`accounts node-checks` only, from the usage log). Each `ok`
answer's output tokens (`tokens.completion`, counted by the gateway: answers counted by the node,
`counted: "node"`, are left out) are compared with the other accounts'
`ok` answers on the same traffic: the same model, workload class and science project. An account is
the node's operator (the last one the span names); a node without one is an account of its own. A
node's `OUT VS OTHERS` is the median, over its `ok` answers, of the answer's output divided by the
median output of the other accounts' answers on that traffic (the mean of the middle two for an even
count), with the number of answers that had such a median; `OUT p50` is the node's own median output
(the lower middle). A node that pads every answer to `max_tokens` stands out by a factor; a node alone
on its traffic has no comparison.

The operations page (`/account/ops`, card "Answer checks") shows per node since the gateway started:
answers, failed checks by rule, credit voided, answers at `max_tokens`, bad tool calls, discarded and
degenerate answers. `accounts node-checks [days] [node]` gives the same from the usage log over days
(default 7), with credit and output tok/s (median, 99th percentile, max), `COPIED/RUN` (the share of
the measured answer words that are copied from their prompt, summed over the node's answers, and the
longest copied stretch of any one answer) and the output length against other accounts (`OUT p50`,
`OUT VS OTHERS`). Every signal is in the answer's usage record when the answer ends, so a node's
numbers include it at once.

**By host class** (`gateway/internal/hostclass`). Whether a kind of machine drifts from the model check's
reference (recorded on one CUDA card) or trips the answer checks is read per **host class**: the kind of node
(node, pilot, without an account), the model name and the file its tier pins (`node/setup/tiers.json`), the
backend, the OS family, the card's memory band, the card and the engine build (else a BOINC app version, else
the node software's version). The **cell** is the first five. Per class: hosts (a pilot's connector host, so
one machine's pilots count once), nodes, accounts (of account nodes and pilots, by an id in the form the gateway
issues; a node without an account or a config token has none, whatever its name), answers that could earn credit, failed checks by rule, the nodes' model-check verdicts
(pass, suspect, fail; unknown for a node with answers and no complete check), the checks in their windows with
the largest and median KL of those that measured one (a check whose answers had no usable logprobs failed
without a KL) and the confident flips, and the output tok/s of ok answers (median, 10th percentile, slowest).
The page keeps a node's counts for its latest four models.

Each row also shows the **ladder's inputs**, observe only. A check that compares a cell's accounts with each
other can lean on the cell only as far as it has independent accounts, so it would climb a ladder per cell, each
rung asking more of the cell's accounts; these are the numbers such a ladder reads. Nothing enforces a rung, and
no route, credit or hold reads them. Per row, over the accounts with answers in it (an anonymous node or a config
token is none, as for the account count): the largest single account's share of the row's answers (never which
account it is); the **established** accounts, whose first answer in the span read lies 30 days or more before
its end (not known over a span shorter than 31 days); the median over the accounts of the **duty cycle**, the
share of the span's hours in which the account answered at least once (an account's nodes in the row together);
the answers to prompts over 80,000 tokens (the gateway's count, else the node's); and whether **rung 1** is
ready, at two accounts with answers (`hostclass.Rung1Accounts`). The operations page reads them since the
gateway started, the duty cycle over at most the last 32 days (a bit per node, model and hour), and leaves the established
accounts out: its counts per node can be dropped as pilots come and go, so an account could show as new.
`accounts host-classes` reads them all from the usage log over its days (`accounts host-classes 31` or more for
the established accounts).

A class is **reported, never checked**, and is for reading only: it chooses no verifier, limit, route or
credit, and nothing may be built on it that does. The gateway knows only what nodes announce: the model name
and the node software's version (`hello`), and for a pilot its connector and host id, its tier and the node
software of its latest connection, and what its connector reported about the machine (`reported_host`,
below: the BOINC bridge sends it after the bind). From that report a pilot's class takes the OS, the
platform, the plan class, the app version and the card the plan class runs on (of its vendor, `amd_*`
AMD and `cuda_*` NVIDIA, the one with the most memory) with its memory. A node's OS, card and memory
(`/v1/node/link`'s `os`, `gpu`, `vram_mib`) are shown to the person approving a link and not kept, so the
operations page (card "By host class", since the gateway started, by cell, with each cell's cards and
engines) shows those as unknown, as it does a pilot's whose connector reported nothing. The offline command
can join them from a **host file** the operator writes, for example from the BOINC database (`host.os_name`,
the cards in `host.misc`, the result's plan class and app version), one JSON object a line:

```json
{"connector": "boinc", "host": "123", "os": "Microsoft Windows", "gpu": "NVIDIA GeForce RTX 4060 Ti", "vram_mib": 16380}
{"node": "p-0123456789ab", "plan_class": "cuda_std", "app_version": "113"}
```

A line with `node` (a pilot's id is its work unit's name) is about that node, one with `connector` and `host`
about every pilot on that host; a node's line wins over its host's, also where a class is derived (its plan
class over the host's backend, its platform over the host's OS, its app version over the host's engine build),
and neither replaces what the gateway knows. A pilot's connector report sits between the two: the node's line
wins over it, and it over the host's line, in the same way. The backend is the line's `backend`, else its plan class's (`amd_*`: Vulkan; others: CUDA), else the
one bundle its card's vendor gets. `accounts host-classes [days] [-cells] [-hosts FILE] [-science-db FILE]`
reads the usage log over the days (default 7), the model check's results (`state_dir/model-check.json`, each
node's latest checks) and the pilots' records from `state_dir/science.db` (or a daily copy), opened
read-only; it writes nothing, so it can be run against a live gateway's state. No prompt or answer text is
read.

**Failures per node and tier** (`gateway/failures.go`). The usage log holds only attempts that produced
output, and does not tell a cut at `max_tokens` from one at the end of the context, so it cannot say whether
a smaller model or context (a 16 GB node: `qwen3.8-27b-q3`, 81,920 tokens) makes requests fail. The gateway
also counts, per UTC day, node and model (with the context the node announced), how each attempt ended: an
answer (`ok`), cut by `finish_reason` `length` at `max_tokens` or before it (the node's context was full),
an engine error event in the stream (context exceeded, a tool call llama-server could not parse, other),
another failure by category (`context_length_exceeded` before generation, `engine returned 500`, `node
stalled`, ...), cancelled, preempted, blocked; answers with an unusable tool call; failed attempts the
gateway redid on another node (`redone`, above); and the requests refused
before any node (`too_long`, with the session's model when the request continues one: a session that began on
a 16 GB node stays on its model). Counts only, never text, error messages, users or operators; kept 35 days in
`state_dir/failures.json` (saved every 5 s and on close). `accounts node-failures [days] [node]` prints them
per node, per model and by category.

The card "Funnel" shows, for today and the 7 UTC days before it, totals only: from `site_stats_file`
(above) the site's visitors, views of the node pages and install starts (distinct clients fetching
`/node.sh`, and the curl and wget share of all its fetches); and the gateway's own daily counters: nodes
registered without an account, nodes added to an account (account page or link), of those by an approved
link, nodes without an account linked to an account, and distinct nodes connected for the first time. The
nodes of the admin accounts (`accounts.admins`) are shown apart as the project's own and left out of the
one-line summary (which puts the site's numbers and the gateway's side by side, with no rate between them:
first connections come from every install path, not only the install script); nodes without an account cannot be told apart, and nodes on the config's
`node_tokens` are not counted. The counters live in the accounts file (`funnel`: numbers per day, kept
400 days, never a node or account), each counted in the write that records its event; a node record
keeps one flag, `connected`, so a reconnect is not a first connection. First connections count only for
nodes created after the counters started (`funnel.since`, shown on the card). Downloads of the Windows
installer and the Linux bundle are counted by GitHub on the release page; the card links there.

## Chat rules: operator terms

On top of the rules above, a node serves people's requests (chat, agents, API calls)
only once its account has accepted the operator terms
(`gateway/chatrules.go`). Where a node runs makes no difference. Science (a
project's key) carries no personal data and is not affected. The requester's own nodes (not pilots)
are outside the rule.

- **Accepting** (2026-11-20: on by default, with an opt-out). **Creating a node** on the
  account page accepts the operator terms (section "Requests your node answers", approved on
  2026-11-19): the "Add a node" form says "By creating this node and running it you accept the
  operator terms (§6)" with a link, the new token's panel repeats it, and the creation records
  `operator_terms` with `via: "node-created"`. There is no pre-ticked box: the action is the
  acceptance. An account that switched to science only stays so when it adds a node. The account's
  button accepts too (`via: "account"`): accounts whose nodes came before 2026-11-20 get a banner,
  "Accept the operator terms to let your nodes answer chats", and their nodes stay science-only until
  they press it; nothing is accepted on their behalf. For a connector's user, the connector records
  it (`POST /v1/connectors/{id}/users/{user}/operator-terms`, below; BOINC: the ENROLL consent). A config node token counts as
  accepted if it names the version (`"operator_terms": "<version>"`). The version and
  time are recorded in the accounts file (`operator_terms`). Without an acceptance the node serves
  science only.
- **Versions.** The current version is `2026-11-19`. A new version needs a new acceptance. A version
  starting with `draft-` is accepted by nobody: while one is current, no node but the requester's
  own serves people's requests.
- **What your nodes serve** (2026-12-06): one setting per account for its nodes and its pilots
  alike (`serve` in the accounts file), "Science only" or "Science, chat and API". Its machines
  serve people's requests only with "Science, chat and API" **and** the current terms accepted
  (`servesChat`, the one rule every view and routing reads). Choosing chat and API on the account page
  accepts the terms (the form says so; `via: "account"`); "Science only" withdraws them, and chat
  stops within the call. Creating or linking a node chooses chat and API, under the line that says so,
  unless the account chose science only. A connector's record of the terms (BOINC's ENROLL consent)
  is an acceptance, not a choice: it never turns chat on. The withdrawal is recorded with its time; a
  connector's record of an acceptance from before it (or from before the account's own acceptance)
  changes nothing. Approving a node's link records the acceptance only once the link has the node's
  token: a link that expires during the approval leaves the account as it was. Science only holds
  with `chat_rules_off` too: a node of an account that has not chosen chat and API serves only its
  owner's requests, as its pilots do. With the rules off the forms show no terms: choosing chat, or
  creating or linking a node under the line "your machines serve science, chat and API", chooses chat
  and records no acceptance.
- **Migration** (accounts file `schema` 2): every account starts at science only, whatever its nodes,
  pilots or terms did before, and the account page asks it to choose ("Choose what your nodes serve.",
  with the setting at the top) until it does (`serve_ask`); its acceptance of the
  terms is kept. An account with an API key whose box "Run requests through nodes operated by other
  people" was unticked gets "only my nodes", and the page says why until it saves that setting
  (`pref_from_keys`).
  A form from a page opened before (the per-key box, the old node preference, the old "Accept the
  operator terms") changes nothing; the old "Science only on my nodes" still chooses science only.
  `chat_on_pilots: false` (or `serve: science`) through the API withdraws the terms as the page does;
  `chat_on_pilots: true`, which once meant the pilots only, is refused (409) unless the account chose
  chat already: send `serve: chat`.

When the rule leaves no node free, a request waits for one as any request does and is never sent
elsewhere; after the queue time it gets a 503 that says why (`operator_terms`, or `science_only`
when only nodes whose operators have not chosen chat and API serve the model). The account page
shows, per connected node, whether it serves chat and why not. The sign-in page states the age
limit (18+) and the rule for people who chat (no personal data in chats); the account page
repeats the rule.

| Field | Meaning |
|---|---|
| `chat_rules_off` | turns the rule off. On by default; off only for a gateway whose nodes are all the operator's own (as `examples/gateway.json`, one local node), and in tests |
| `trusted_proxies` | the reverse proxies whose `X-Forwarded-For` the gateway believes (addresses or prefixes), besides loopback, which it always believes. The client address counts for the per-address node limit, email sign-in's limits and connectors' `allow_from`; from any other peer the header is ignored (once, from a private address, with a warning in the log). Behind Caddy in a container network, list that network (`"10.89.0.0/24"`) |

## Connectors and pilots

A **connector** is an outside system that brings machines in bounded serving sessions, **pilots**.
The BOINC project's bridge (`aisathome-bridge`, `boinc/README.md`) is the first: a BOINC work unit is one pilot, a run of
`aisathome-node pilot` that serves for up to 4 hours (its work unit's runtime estimate is at most
that; `boinc/README.md`). The gateway is the source of truth: it mints
the pilot, decides what it may serve, meters it and decides its credit; the connector only creates
work items with the pilot's name, says who runs each, and reports when it is done. Nothing in the
gateway is BOINC-specific beyond the configuration.

```json
"connectors": [{
  "id": "boinc",
  "key_sha256": ["<64 hex characters>"],
  "allow_from": ["203.0.113.7"],
  "max_pilots": 10,
  "models": ["qwen3.8-27b", "deep", "agent"],
  "mint_per_hour": 120,
  "pilots_chat_enabled": false,
  "no_chat_users": ["<Science United's BOINC user id>"],
  "chat_headroom": 0,
  "sessions_per_slot": 2,
  "unsent_buffer": 2,
  "max_credit_per_pilot": 150000,
  "max_credit_per_account_day": 1800000,
  "hold_hours": 72,
  "hold_users": false,
  "pilot_tiers": [{"name": "standard", "ctx": 81920}, {"name": "big", "ctx": 196608}],
  "accounts": {
    "name": "BOINC",
    "attach_url": "https://boinc.aisathome.org/aisathome/",
    "attach_command": "boinccmd --project_attach {url} {key}",
    "key_url": "https://boinc.aisathome.org/aisathome/weak_auth.php",
    "terms_url": "https://boinc.aisathome.org/aisathome/info.php#terms-of-use",
    "address_domain": "nomail.aisathome.org"
  }
}]
```

| Field | What |
|---|---|
| `id` | Lower-case letters, digits and dashes: the `{id}` in its endpoints. |
| `key_sha256` | SHA-256 of its keys (make one with `aisathome-gateway project-key <file>`). A connector key opens only that connector's endpoints: no API, project or account call. It must differ from every project key. |
| `allow_from` | Optional: addresses or prefixes its calls must come from (behind a reverse proxy on loopback or in `trusted_proxies`, the last `X-Forwarded-For` hop). Others get 403. Also restrict the path at the reverse proxy. |
| `max_pilots` | Its pilots that have not ended, at most (0: none can be created). |
| `models` | Optional: the model names and roles its pilots serve (at most 64, each listed once). A request for one of them waits for capacity, up to the queue timeout (`queue_timeout_seconds`, a project's own for its science), as for a model a node offered in the last 24 hours, instead of failing at once with 404 "not served on this network": pilots come only when the demand asks for them, so without this the first request after a restart, or after a day with no such node online, could never wait for one. It counts only while `max_pilots` is above 0, and only for requests a pilot could serve: science, and people's requests while `pilots_chat_enabled` and some account with a user of the connector chose science, chat and API (and, under the chat rules, accepted the operator terms); never personal data, a request held to its sender's own nodes, a key held to one operator (`only_operator`: a pilot's operator is its account's pseudonym), or, with `pilot_tiers`, a project whose `min_node_ctx` no tier clears. The stock pilot (`aisathome-node pilot`) announces `qwen3.8-27b` with the roles `deep` and `agent` in the `big` tier, and `qwen3.8-27b-q3` with the same roles in the `standard` tier. A timeout then answers 503 "no node serving … is online". Anything else unknown still gets 404 at once. |
| `mint_per_hour` | Pilots created per hour, at most (default 120). |
| `max_deadline_hours` | A pilot's deadline at most this far ahead (default 336). |
| `pilots_chat_enabled` | Off by default: its pilots serve **science only**. On, the pilots of accounts that chose science, chat and API also serve people's requests. See below. |
| `no_chat_users` | Its users (connector ids) whose pilots serve science only, whatever else says, an account's setting too: Science United's account, whose hosts cannot reach a person's switch. |
| `chat_headroom` | Pilots to keep for people's requests, counted only while `pilots_chat_enabled` and at least one account chose science, chat and API (with the operator terms accepted, while the chat rules apply). They are **chat pilots**, each made for one host of such an account's connector user, which alone may take it ("Chat pilots" below), so the headroom never lands on a volunteer who chose science only. |
| `sessions_per_slot` | Science sessions one GPU slot keeps busy (default 2: a session alternates model calls with its own tools). In measured mode, the most the measured number may be. |
| `sessions_per_slot_mode` | `configured` (default): the demand and `reach` count `sessions_per_slot` as set. `measured`: they count the sessions per slot the gateway measures, times `target_utilisation` ("Sessions per slot, measured" below). The demand answer and the log have both modes' numbers either way. |
| `target_utilisation` | In measured mode, the share of the time a slot should be busy: pilots are asked for so that the slots run at it (0.5 to 1; default 0.85). |
| `unsent_buffer` | Created pilots no machine has taken yet, at most (default 2). |
| `max_credit_per_pilot`, `max_credit_per_account_day` | Credit caps (default 150,000 and 1,800,000; `-1`: none). See `docs/credit.md`. |
| `credit_hold_minutes` | How long after its last disconnect an ended pilot's credit becomes final (default 1440, a day; 10 to 20160). Until then a guard hold or the model check can still withhold it. A connector may set a shorter hold (the project's own BOINC connector uses 360, 6 hours), as long as it leaves the time for a guard hold or a model check that lands after a pilot ends; a staging gateway whose bridge grants BOINC credit 0 can go lower, so that a test sees the credit reach BOINC the same hour. |
| `hold_hours` | When one of its pilots is held (a guard stopped its answer, or the model check failed it while withholding), the connector host it ran on (BOINC's host id, from the bind) is held this long: a pilot bound to that host meanwhile is ended at its bind (`end_reason` `host held: <rule>`), its credential refused and its credit withheld, and the host's other open pilots end the same way when the hold starts. Unset: 72; `0`: until the operator clears it (`accounts host-clear`, or `node-clear` of the held pilot); at most 8760. See "Held hosts" below. |
| `hold_users` | Off by default. On, such a hold also holds the pilot's connector user, with all of that user's hosts. |
| `ban_notices` | Off by default. On, a ban the operator gives with the rule broken (`accounts ban <id> "<rule>"`) emails each of the account's users at this connector who has a real address, once: the rule and the appeal route. Needs `accounts.email` (the mail goes through its SMTP server) and `accounts` with `address_domain`. See "Ban emails" below. |
| `pilot_tiers` | Optional: the kinds of pilot it brings, by the context their model serves (the node's tiers: `standard`, 16 GB cards at 81,920 tokens; `big`, 24 GB cards at 196,608). Names 1-32 lower-case letters, digits, `_` or `-`; names and contexts distinct; at most 8. A pilot is created for one tier, and the demand says how many of each are wanted ("Pilots wanted"). The gateway routes a pilot by what it announces once connected; the tier only sizes the demand. None: one kind of pilot, as before tiers. |
| `accounts` | Optional: people link their account to the connector's users from the account page ("Linked accounts" below). `name` as people know the connector; `attach_url` (https) what machines attach to; `attach_command` the one-line attach, `{url}` and `{key}` replaced; `key_url` (https) where people find the account key to claim with (BOINC: `weak_auth.php`, which shows both keys); `terms_url` (https, optional) the connector's terms of use, which "Run on" then asks the person to accept ("Linked accounts" below); `address_domain` the domain of the pseudonymous addresses links from before 2026-12 have (mail to it should be dropped; new links get the person's own address, and an address there is refused). |

Connectors need accounts (a pilot serves as an account's node) and work best with a `state_dir`
(the records are in `state_dir/science.db`; without one they are in memory).

### The connector API

All with `Authorization: Bearer <connector key>`, JSON bodies (`application/json`, unknown fields
refused). The paths, bodies and answers are defined once in Go, in `protocol/connector.go`, which the
gateway and the BOINC bridge both use ([PROTOCOL.md](../protocol/PROTOCOL.md), "Connector API"):

| Call | What |
|---|---|
| `GET /v1/connectors/{id}/demand` | How many pilots to create now (`pilots_wanted`), how many unsent ones to cancel (`cancel_unsent`), the `unsent_buffer`, and the numbers behind them (below); with `pilot_tiers`, the same per tier in `tiers` |
| `POST /v1/connectors/{id}/pilots` `{"deadline": "<RFC 3339>", "tier": "<name>", "chat": false}` | Create a pilot: `{"pilot": {...}, "credential": "pc-…"}`, 201. The credential is shown only here; only its SHA-256 is stored. `tier` is one of `pilot_tiers` (none given: the largest, so a connector from before tiers keeps working; an unknown one, or any for a connector without tiers, 400); the record keeps it as `tier`. `"chat": true` makes a chat pilot, with the host it is for as `target_user` and `target_host` (409 when there is none; "Chat pilots" below), in that host's larger tier if it ran one; the connector makes it in the answer's `tier`. 409 at `max_pilots`, 429 over `mint_per_hour` |
| `GET /v1/connectors/{id}/pilots?state=&limit=` | Its pilots, newest first (`limit` 1-500, default 100) |
| `GET /v1/connectors/{id}/pilots/{pid}` | One pilot: `tier` (with `pilot_tiers`), state, deadline, user/host/team, `account` (`linked` or `unclaimed`, never which), times, `close_reason`, `end_reason`, `connections`, `served_seconds`, `requests` (answers that went to the client, whole or in part), `failed` (the others), `self_served`, `tokens`, `metered_credit`, `credit`, `withheld`, `agent`, and `reported_host` once its connector sent one (below; not in the list) |
| `POST /v1/connectors/{id}/pilots/{pid}/bind` `{"user", "host", "team"}` | Who runs it: the connector's own ids (1-64 letters, digits, `.`, `_`, `:` or `-`; never an address). Binding again with the same ids changes nothing; other ids, or an ended pilot, get 409. Answer: `{"pilot": {...}}`; when the host (or, with `hold_users`, the user) is held, the pilot is ended at once (`state` `ended`, `end_reason` `host held: <rule>`, `withheld` set): the bind still succeeds, since BOINC has already sent the work unit |
| `POST /v1/connectors/{id}/pilots/{pid}/reported-host` `{"plan_class", "app_version", "platform", "os", "os_version", "client_version", "gpus": [{"type", "model", "count", "vram_mib", "driver"}]}` | What the connector's records say about the machine that runs a bound pilot (an ended one too, if it was bound): its hardware class. Every field is optional (the BOINC bridge sends what BOINC has, once after the bind). **Reported by the connector, not checked**: the gateway keeps it cleaned on the record as `reported_host` (control and format characters dropped, each text cut to 128 bytes, at most 4 cards, a count or memory out of range left out; the body at most 16 KiB) and shows it, and nothing reads it to choose a pilot's verifiers, limits, routing or credit. The latest report stands; one that says nothing clears it. 204; a pilot never bound: 409; a gateway before it answers 404, and a connector goes on without it |
| `POST /v1/connectors/{id}/pilots/{pid}/reported` `{"outcome": "success\|error\|cancelled\|expired"}` | Its work item is done (or was cancelled): the pilot ends (`end_reason` `reported: <outcome>`) and its connection, if any, is closed. Idempotent |
| `POST /v1/connectors/{id}/users/{user}/operator-terms` `{"version", "accepted_at"}` | The connector's user accepted the operator terms (BOINC: the bridge, when BOINC records the user's ENROLL consent to `terms_of_use.txt`, which holds the operator terms). `version` the terms version accepted, `accepted_at` when (RFC 3339; stored as sent; at most a minute ahead of the gateway's clock, more is refused; a withdrawal is recorded after any acceptance it withdraws and never moves back, so a retried record never undoes it). An optional `country` is accepted and ignored. Recorded on the user's account, the linked one or a new unclaimed one; a record older than the account's acceptance or withdrawal changes nothing. Answer: `{"recorded", "current", "current_version", "account_kind"}`: `recorded` whether this call changed the record, `current` whether the account's acceptance is current now (its pilots serve chat only once it has also chosen science, chat and API, "What a pilot may serve"). The user's connected pilots follow within the call |
| `GET /v1/connectors/{id}/pilots/{pid}/credit` | `{"pilot", "state", "final", "final_at", "credit", "withheld"}`: `credit` only once `final`; until then `final_at` says when (null while the pilot has not ended). The gateway adds the same final credit once to its own ledger, leaderboard and `/stats/` ([credit.md](credit.md), "Pilots") |
| `GET /v1/connectors/{id}/requests` | People's pending requests, oldest first (at most 50): `{"requests": [{"id", "kind", "created_at", …}]}`, see "Linked accounts" |
| `POST /v1/connectors/{id}/requests/{rid}` | A request's result: `{"ok": true, "user", "key"}` (`create_link`: the user it made; `claim`: the user the account key belongs to; `key` its attach key, `<user>_<secret>`), `{"ok": true, "password"}` (`show_password`: the user's password, 8 to 128 printable ASCII characters; never stored or logged; a repeat is the same answer only within 15 minutes and before a restart, as only a digest of it is remembered), `{"ok": true}` (`set_email`) or `{"ok": false, "error": "<short reason>"}` (stored without anything that looks like an address or a key). The same answer again is accepted; another one after the first, also another key for the same user, is 409 |
| `GET /v1/connectors/{id}/ban-notices` | Users of accounts the operator banned with a rule who have not been told yet: `{"notices": [{"user", "banned_at"}]}`; only bans of the last 7 days, and none while the connector's `ban_notices` is off ("Ban emails") |
| `POST /v1/connectors/{id}/hosts` `{"window_minutes", "asked", "busy", "eligible_idle", "ineligible": {"<reason>": n}}` | Counts of the connector's machines that asked it for work in the last `window_minutes` (1 to 1440): running one of its pilots, idle that could run one, and the others by reason (at most 16, each 1-32 lower-case letters or `_`; the BOINC bridge's are `no_nvidia_gpu`, `integrated_gpu`, `gpu_memory`, `compute_capability`, `driver`, `platform`, `beta_only`); `asked` is their sum. Counts only, never a machine, user or address. 204; kept in memory, shown in `now.pilots.hosts` of `/v1/stats/pressure` for 15 minutes ("What limits science now") |
| `POST /v1/connectors/{id}/ban-notices/{user}` `{"email", "banned_at"}` | The user's address at the connector (`""` if it has none; the field is required) for the ban the list gave (`banned_at` as listed: a post for an earlier ban never settles a later one). The notice settles once, and only while the user is still linked to the banned account: a real address gets the email now (`{"sent": true}`); a pseudonymous one (at `address_domain` or below it), none, a broken one, or a send that fails settles it unsent (`{"sent": false, "reason": "pseudonymous\|none\|invalid\|failed"}`). No pending notice (settled before, or none): 404. The address is never stored or logged |

A pilot's **credential** is `pc-<12 hex>.<secret>`; its id is `p-` and the same 12 hex digits, and
the node agent takes its node id from the credential as it does from an account's node token. It
connects over the ordinary node WebSocket (`/v1/node/connect`, protocol 2) and works:

- only after the bind (before it, the connection is refused with 409 "pilot not bound yet" and
  the agent retries within seconds);
- for **one connection at a time** (a second one is closed: "this pilot is already connected");
- until the pilot ends or its deadline passes (then 401 "this pilot has ended");
- while its account may run pilots and is still linked to its user (a banned account's pilots,
  and those of a user unlinked or linked elsewhere, are refused and dropped).

**States**: `created`, `bound`, `connected`, `disconnected` (it may come back), `ended`. A pilot
ends when it closes with `pilot: time`, `pilot: idle` or `pilot: engine`, when the connector reports
it, or when its deadline passes (`end_reason` `deadline`). `pilot: sigterm` (BOINC suspended the
task) and a lost connection leave it `disconnected`; when the task resumes, the same credential
continues **the same record**: `connections`, `served_seconds`, requests, tokens and credit add up
over every run of the work unit. A gateway restart counts a connected pilot's serve time up to the
last minute it was seen (`close_reason` `gateway restart`). The record keeps only the pilot's own
close reasons (`pilot: time|idle|engine|sigterm`); any other text is stored as `closed`, and a
dropped connection as `connection lost`.

### Which account a pilot serves

At the bind the connector's user maps to an account: the one **linked** to that user, or, if none,
a new **unclaimed** account (`cx:<32 hex>`, not derived from the user id) linked to it. Every pilot
of that user lands there; its probation clock starts with its first pilot. An unclaimed account has
no sign-in, keys or node tokens and does not count against `max_active`. Its person claims it from
the account page ("Linked accounts" below); the operator can also link by hand:

```bash
aisathome-gateway accounts link gh:12345 boinc 678      # this account is BOINC user 678
aisathome-gateway accounts unlink gh:12345 boinc 678
aisathome-gateway accounts chat-on-pilots gh:12345 on   # this account's machines: science, chat and API
```

Pilots serve what the account chose under "What your nodes serve" (chat rules, above), the same
setting as its nodes. An account's own API key reads and sets it too: `GET` and `PATCH
/v1/account/settings` with `{"serve": "science" | "chat"}`; the answer has `serve` (the choice) and
`serves_chat` (whether its machines serve people's requests now: not without the current terms). The
name from before the merged setting, `{"chat_on_pilots": true | false}`, covered the pilots only:
`false` still chooses science only, `true` is refused (409) unless the account chose chat already, and
the answer's `chat_on_pilots` is `serves_chat`. It is **science only by
default**, for unclaimed accounts too: a BOINC volunteer attached a machine to compute science and has
not agreed to have strangers' prompts on it, so only the person can choose chat (an unclaimed
account's setting only the operator can change).

### Linked accounts

With `accounts` set on a connector, an active account's page offers, per connector:

- **Run on BOINC** (`create_link`): the connector makes a user for the person and the account is
  linked to it. The person gives the **email address** the BOINC user gets (the form says: "Our BOINC
  project will have this email. Use the same email as your other BOINC projects so your credit adds
  up": BOINC's cross-project id comes from the address, so stats sites and Gridcoin join our credit
  to the person's other projects only with the same one), a display name (default
  `aisathome-<6 hex>`: BOINC publishes names) and optionally a password (8+ characters, for BOINC
  Manager and BOINC's site; it changes the attach key, so it is chosen now). **Only an address the
  gateway knows is the account's goes to BOINC at once**, so nobody registers someone else's address
  on our project: the account's contact address (it comes only from a verified source: Google's
  verified address, GitHub's primary verified one, or an email sign-in's address), which the form
  starts with, or the address an email account signs in with (its keyed hash matches). Any other
  address gets a six-digit code mailed to it (when email sign-in is configured, under its send limits:
  per address, shared with sign-in, per account and per day); the form's values wait in memory, and
  the request is made only once the person types the code on the card (10 minutes, 5 tries; "Use
  another address" drops it; a mail the SMTP server refused is said on the card; a code taken when the
  request cannot be stored leaves the form confirmed). The address goes in lower case, as BOINC keeps
  it, so the code reaches the very address BOINC gets. Without email sign-in only a known address is taken, and a GitHub or
  Google account without a contact address is asked to turn it on first. An address at
  `address_domain` is refused. With `terms_url` set, the form has an unticked "I accept the BOINC project's
  terms of use" box linking to them, and the request is made only with it ticked; the request then
  carries `consent` to the connector, which passes it on (the BOINC bridge sends `create_account.php`
  `consent_flag=1` and `source=aisathome.org`, so BOINC records the consent to its terms, as a
  project with `account_creation_rpc_require_consent` asks of every new account). If the address has
  a BOINC user already, the connector says no with the reason `email_taken`; the card then says so and
  opens the claim with the address, to link that user with its password.
- **Claim a BOINC account** (`claim`), two ways. With the account's **email and BOINC password**: the
  gateway sends the address and BOINC's password hash (MD5 of the password and the lower-case
  address), never the password, and the connector looks the user up with them (BOINC:
  `lookup_account.php`); a wrong password and an unknown address get the same answer. The password
  proves the account is the person's, so the address needs no code. Or with the **full account key**
  (BOINC's authenticator, 32 hex digits, at the top of BOINC's "Account keys" page,
  `weak_auth.php`). Not the weak account key: BOINC means that one to be shared with whoever computes
  for the owner, so it proves nothing. The connector finds the user by the account key (BOINC:
  `am_get_info.php`). Either way it answers the user's id and attach (weak) key. Claiming a user
  linked to the same account again refreshes the stored attach key (BOINC changes the weak key with
  the password or the address).
- **Links from before real addresses** (made by "Run on BOINC" until 2026-12 with a **pseudonymous**
  address, `b<20 hex>@<address_domain>`, derived from the account with the session secret and never
  stored) still show, with that login and a hint: "This BOINC account uses a private address, so
  credit won't join your other BOINC projects", and the steps to change it: show the password (or
  use the one chosen then), sign in at the project, change the email in BOINC's account settings,
  then update the key here with the new email and the password (a claim of the same user, which also
  stops the hint). New links never get one. A claimed user's card says the person can log in there
  with their account key (stock BOINC accepts it in place of the password). (Stock BOINC's
  `am_set_info.php` is disabled, so the gateway has no `set_email` form and changes no address
  itself; the request kind stays in the schema, and one left from before is still listed to the
  connector.)
- The linked users with their **attach command** (`attach_command` with the stored key) and a Copy
  button, for a pseudonymous user made here the login, and, in the same card, the account's **pilots** (the newest 20:
  state, host, start, serve time, answers, credit and whether it is final). What pilots serve is the
  account's one setting, "What your nodes serve". "Run on BOINC" and "Already have a BOINC account?
  Claim it" show only while the account has no linked user of that connector; after that the same
  form is "Update the key".
- **Show my BOINC password**, for a user made here without a chosen password (the link records the
  `create_link` request and whether a password was chosen): a `show_password` request with the user's
  address, which the person types for a user with their own address (the form starts with the
  contact address; the gateway keeps none) and the gateway derives for a pseudonymous one; the
  connector derives the password it chose from that request's id, checks it with BOINC
  (`lookup_account.php` with the address and the password's hash, and that the key it returns is the
  user's) and answers it, or "not available" if the person changed it (or typed another address).
  With a real address BOINC's own password reset works too, and the card says so.
  The gateway keeps the answer in memory only, for at most 15 minutes or until a refusal or a new
  request for that connector, and the account page shows it once, with the login (the address the request named) and where to sign in to change the password or the address. Never written to
  the database or a log. At most 3 a day per account. Only the account page's own GET takes it (a
  HEAD, a form's answer or a new key's page do not). The bridge derives the password from its
  `password_secret_file` (boinc/README.md), or without one from the connector key, and the address
  depends on `session_secret`: after rotating whichever the password came from, or `session_secret`,
  passwords of users made before can no longer be shown ("not available"). Links from before this have no `create_request` and no button.

A request waits for the connector (`GET …/requests`), which carries it out and answers (`POST
…/requests/{rid}`). What the connector sees per kind: `create_link` the `email`, `user_name`,
`own_email`, `passwd_hash` (MD5 hex of the password followed by the lower-case address, BOINC's
form; none: pick a password) and `consent` (true: the person accepted `terms_url`); `claim` the `account_key` to check, or the `email` and `passwd_hash`; `show_password` the `user`, the
`email` and the `create_request`; `set_email` (no longer made) the `user` and `email`. Never which account asked. A no is
`{"ok": false, "error": "<text the person sees>"}`, with `"reason": "email_taken"` for a `create_link` whose
address has a user already (kept with the failed request, `reason`, migration 8; other reasons are
ignored). Migration 8 also fails pending `create_link` requests with the person's own address (and
`set_email` ones) from before the address check, so no unchecked address reaches the connector after
the upgrade; the person asks again. Upgrade the gateway first, then the bridge: an older gateway
refuses the `reason` field, an older bridge a claim by password. An account has one open request per connector and
at most 10 a day; a connector at most 200 pending. Unanswered requests fail after 24 hours;
finished ones are deleted after 30 days. The page says while a request waits and why one failed
(the connector's text).

When the connector says yes, the user is linked (`create_link` and `claim` alike):

- only to an **active or waitlisted** account (a banned one gets no link, also if it was banned while
  the request waited). A waitlisted account may claim, run on BOINC, see its
  pilots and choose science only, and its pilots serve under it as any account's do; the waitlist
  still keeps it from the chat, the API and keys until it is let in;
- a user linked to the same account keeps its link with the new key;
- a user held by an **unclaimed** account is **merged**: all its links move, the account's probation
  starts at the earlier first-node time, what its machines serve stays the claiming account's (an
  unclaimed account cannot opt in), its operator
  terms carry over (the newer acceptance and the later withdrawal, an acceptance older than a
  withdrawal dropped), the pilot
  records and their daily credit move to it, and the unclaimed account is deleted. That user's
  connected pilots are dropped and reconnect within seconds as the account's nodes (the same
  records continue). A bind that came before the answer (the user's first pilot) is merged the
  same way;
- a user linked to **any other account** is not taken: the request fails ("linked to another
  AIs@home account"); the operator unlinks first if that is wrong.

Linking spans the accounts file and the science database; a crash between the two finishes on
the next sweep (a minute). **Privacy:** the gateway never stores a connector user's address. A
person's own address, the password hash and the display name live only in the pending request (or, while a code to
confirm the address is out, in memory for at most 10 minutes) and are blanked once
the connector answers (or the request fails); the account key of a claim is replaced by the
answer's attach key then, which leaves the request when it is done or failed, and the link keeps
the attach key (it can attach machines to that user and do nothing else). After each such write the
WAL is checkpointed and truncated, so it keeps no older copy. The records are in `science.db` (`connector_requests`, migration 3), backed up with it; the
database overwrites blanked values (`secure_delete`), and its daily copies blank the values of
pending requests and mark them failed (a restored one could not be carried out); verified ones keep
their answer's attach key, so a restored copy still finishes them. A WAL truncation that a reader
blocks is retried at the next sweep. Hardened, not airtight: the data volume's snapshots can still hold a request
that was open at that moment. The pseudonymous login shown on the page is derived from the session
secret: rotating it changes what the page shows, not the login the connector holds.

### What a pilot may serve

A bound pilot is an **account node** under every rule in "Volunteer
nodes" above: no personal data, the share cap per operator (the account's
pseudonym), the guards and holds, requests with tools only with the requester's consent and past
the account's probation, except that a project with `pilot_probation_ok` may use pilots during
it. Unlike a standalone node, a pilot gets no "own node" exemption: the connector, not the person,
made the link, so the account's own personal data does not go to it, and its answers to the
account are guarded too (they still earn no credit). Past its deadline it gets nothing, before the
sweep drops it. On top of that it serves **science only** (requests with a project's key), not chat, agents or
API calls, **by default**, and whenever any of these holds:

| Rule | Why |
|---|---|
| its account has not chosen "Science, chat and API" (science only by default, also for unclaimed accounts) | the person's choice: attaching a machine to BOINC is consent to compute science, not to have strangers' prompts processed on it |
| its user is in `no_chat_users`, whatever its account chose | Science United's hosts: their owners cannot reach a switch |
| `pilots_chat_enabled` is false (the default) | **people's prompts reach strangers' machines only after anti-retention measures and the privacy notice and GDPR review are in place** (they are done before outside hosts join). Until the operator turns this on at launch, only science (which carries no user data) reaches pilots, the maintainer's own test pilots too (`trusted_users`, which let those serve chat, is gone) |

And it serves people's requests only under the chat rules above: its account accepted the operator
terms. Changes to the setting, `no_chat_users` or `pilots_chat_enabled` (on reload) reach connected pilots within
seconds, without a reconnect (from the account page or the API at once; from the command line at the next read of
the accounts file). While no account of a connector chose science, chat and API (with the operator terms accepted, while the chat
rules apply), a person's request for a model only its pilots
serve does not wait for one: it is answered as unknown at once, as while `pilots_chat_enabled` is off. Nothing here makes a pilot confidential: whoever runs the machine can read what it serves
("hardened, not confidential"). Public task views name a pilot's class as `pilot`.

### Held hosts

A pilot is one work unit, so a hold on the pilot alone (a guard stopped its answer, or the model
check failed it while withholding) would last only until BOINC sends the same machine its next work
unit. So the hold also holds the **connector host** the pilot ran on (BOINC's host id, from the bind)
and, with `hold_users`, its connector user, for the connector's `hold_hours` (default 72; 0: until
cleared). The holds are kept in the accounts file (`host_holds`), beside the node holds, so they
survive a restart (`gateway/hostholds.go`). They are written in the same change of the file as the
pilot's own hold, and retried with it while the file cannot be written (holding meanwhile from
memory), so a clear never meets half of a hold.

- **When it starts**, the host's other open pilots end at once (`end_reason` `host held: <rule>`),
  their credit withheld: they run on the same machine from the same model file. The connected ones are
  found from the gateway's memory, so they stop serving even when the records cannot be read just then;
  the others are refused when they connect. The held pilot itself
  stays held (it gets no requests, its credit withheld) until it leaves by its idle rule.
- **While it lasts**, a pilot bound to the host is ended at its bind, its credit withheld (`withheld`
  `host held: <rule>`, or `user held: <rule>`). The gateway cannot refuse the bind: BOINC has already
  sent the work unit, and the bind only tells the gateway where. It binds and ends the pilot in one
  write, so the credential is never usable, not even by a connect that races the bind; a pilot whose
  host is held after its bind is refused at its next connect and ended there. It never serves; it never counts as supply, so the demand makes a pilot for
  another machine instead of waiting on this one. The task on the held host cannot connect and ends
  idle; its result is then validated as invalid (`boinc/README.md`, "The validator"). The bridge does
  not cancel the work unit: a task the project aborts does not lower the host's quota in BOINC, and the
  host would only ask for its next one sooner. How many work units a held host takes is up to BOINC (its
  quota for the host); each costs the project nothing but a pilot record.
- **Where it shows**: `accounts nodes` ("Held connector hosts and users"), the ops page's card "Held
  connector hosts", and the account page of the account linked to the pilot's connector user, which
  says in plain words which host is held, until when, and whether one of its pilots failed a check of
  the model it runs or a safety check stopped an answer (no rule names, no numbers).
- **Credit fails closed**: ending a pilot and withholding its credit are one write. Should it fail,
  the credit endpoint, and the pass that adds final pilot credit to the ledger, still withhold the
  credit of a pilot that a host hold covers: one that held while the pilot ran. A hold never touches a pilot that ended before it began. A hold that ran out stays in
  the file for the longest credit hold and a day more, for that check.
- **Clearing**: `accounts node-clear <pilot>` (or "Clear hold" on the ops page) lifts the pilot's hold
  and the host and user holds it made; `accounts host-clear <connector> host|user <id>` lifts one. The
  gateway applies a change from the command line within seconds. A hold past its time is ignored and
  dropped at the next hold.

### Ban emails

A ban is a person's decision (the BOINC project's terms of use, §6): no guard, model check or held host
ever bans; they hold. When the operator bans an account **with the rule it broke**, each of its
connector users with a real address gets **one** email, where the connector's `ban_notices` is on (off by
default; it needs `accounts.email` and the connector's `accounts.address_domain`):

```
aisathome-gateway accounts ban gh:12345 "the terms of use, 4.2: keeping prompts"
```

- **What it says**, in one line: the account (BOINC user id) was banned on that day for breaking that
  rule; a person decided it; to appeal, write to contact@aisathome.org within 30 days (by the date),
  with the BOINC user id, the computer or task, and why the ban is wrong. Then the connector's
  `terms_url`, if set. Plain text, from the sign-in mail's sender, through its SMTP server.
- **Which address.** The gateway keeps none: the connector (the bridge, from BOINC's user table) posts
  each listed user's address, and the gateway sends at once and forgets it. A pseudonymous address (at
  `address_domain`, the users made for people before they gave their own) or none gets nothing.
- **Once per ban.** The ban records its rule and one notice per connector user it is linked to
  (`ban` in the account's record in the accounts file: `pending`, then `sending` and `sent` or
  `failed`, or `no_address`). A notice leaves `pending` for good before the mail goes out; a failed send
  is not tried again, nor one the gateway stopped during (it stays `sending`). Banning a banned account again is refused (a ban without a rule can get its rule once, later);
  an account let in again loses the record, and a later ban is a new one. Notices of bans older than 7
  days are no longer listed, so turning `ban_notices` on later does not mail old bans.
- **Logs** name the connector's user id and the outcome, never the address.
- An account linked to a connector's user can only be banned with the rule (`accounts ban <id>` alone is
  refused for it). The BOINC account itself is closed with BOINC's own tools; send the email first, as
  closing it may remove the address.

### Pilots wanted

`GET …/demand` computes:

```
science sessions = Σ over projects with agent_ok:
                   min(open tasks, runner workers active in the last 5 minutes)
                   (active: claimed, renewed a lease, or waits at its slot gate for a model slot)
sps              = sessions_per_slot, or in measured mode the one measured × target_utilisation
                   ("Sessions per slot, measured")
have             = sps × GPU slots online that those projects may use
                   (held and paused nodes and this connector's own pilots left out)
science pilots   = ceil(max(0, science sessions − have) / sps)
chat pilots      = chat_headroom while pilots_chat_enabled and some account chose chat and API
                   (and accepted the operator terms, under the chat rules), else 0
                   (min(science pilots + chat pilots, max_pilots, spend cap if set) is what may be
                   had: a cut takes the chat pilots first, then science's)
target           = the science pilots left
outstanding      = its pilots not ended (created, bound, connected, disconnected), but unconnected ones
unconnected      = bound 30 minutes ago or more and never connected
pilots_wanted    = min(max(0, target − outstanding), unsent_buffer − unsent, mint_per_hour left,
                       max_pilots − outstanding − unconnected)
cancel_unsent    = min(unsent, max(0, outstanding − target))
```

**An unconnected pilot is not supply.** A machine took it and it has not connected for half an hour
after its bind. The machine may have vanished, be switched off, or be holding the pilot behind
other work. A healthy pilot connects within minutes: about 5 after BOINC sent it on a host that
had to download the model first, seconds when the model is already there. So the connector makes
another pilot. One that was only slow counts again once it connects, and a surplus pilot ends by
itself when it is idle. An unconnected pilot still holds its credential, so it still counts
against `max_pilots`. Its connector ends it in its own time: the BOINC bridge cancels it two hours
after BOINC sent it (`unconnected_minutes`).

A project's `min_node_ctx` narrows `have` to the slots of nodes with that much context.

**Chat pilots.** The chat headroom is not asked for as pilots any machine may take: the BOINC
scheduler would send those to any host whose card fits, a science-only volunteer's too, where they
serve no chat and only take the GPU. Instead `POST …/pilots` with `"chat": true` makes a chat pilot:
the gateway picks a target host and records it as the pilot's `target_user` and `target_host`; the
connector hands the pilot to that host only (the BOINC bridge: `create_work --target_host`, BOINC's
assigned work). A target is a host that ran a pilot (one connected) in the last 30 days, whose
user's account may serve chat now, and that no hold covers: it has passed the pilot's own checks
once, which matters because BOINC's assigned work skips the scheduler's checks of RAM, disk and
deadline. An account that opted in but whose machines never ran a pilot gets science pilots first,
and those serve chat on its machines too. The pick spreads them: the host with the fewest open chat
pilots, then the one whose last chat pilot is oldest (none first), then the one seen last. With no
target, or `pilots_chat_enabled` off, the create is refused (409). The demand counts chat pilots
apart, in `chat`, and leaves them out of `target`, `pilots_wanted`, `cancel_unsent`,
`unsent_buffer` and the tiers:

```
chat.pilots        = chat pilots after the cut above (none without a target host)
chat.outstanding   = open chat pilots whose target may still have one, not unconnected; of those
                     unsent, the oldest beyond chat.pilots go to chat.cancel
chat.cancel        = also those unsent whose target may no longer have one, and those unsent for
                     90 minutes while another target host has none (its host is off or busy: the
                     next goes to the other host)
chat.pilots_wanted = min(max(0, chat.pilots − chat.outstanding), what mint_per_hour and max_pilots
                     leave after pilots_wanted)
chat.tier          = the tier to ask for them in: the smallest ("" without tiers)
```

A chat pilot gets the largest tier one of its target host's pilots connected with, when that is
larger than the one asked for (a pilot connects only after its own check of the card, so the card
runs that tier); the created pilot's `tier` says which, and the connector makes it in that tier.

`chat.cancel` lists pilot ids; `chat.hosts` counts the target hosts. Chat pilots count in `pilots`
and against `max_pilots` and `mint_per_hour` as any pilot does. None of this is a privacy
rule: a pilot serves chat only on a machine whose account opted in, whoever its connector sent it to
(a chat pilot bound to another user serves science only, and the gateway logs a chat pilot bound to
another host than its target).

**With `pilot_tiers`** the same numbers are worked out per tier, so the connector creates pilots
that can serve what is waiting:

- each project's sessions use the slots online first: the projects with the highest
  `min_node_ctx` first, each on the slots with the least context that clears its floor;
- the sessions left need pilots of the smallest tier whose context clears the project's floor (a
  floor no tier clears asks for none); per tier, ceil(sessions left / sps); chat
  pilots are outside these numbers;
- `max_pilots` and the spend cap cut the total target from the smallest tiers first: what only a
  larger tier can do keeps its pilots;
- the pilots a machine took (bound, connected, disconnected) cover their own tier's target, and a
  larger tier's surplus covers a smaller tier's need (the larger needs first, each from the closest
  larger tier; never the reverse);
- the need left is offered as unsent pilots, one per unit of need, in the need's tier or a larger
  one: a larger tier's pilot serves it too, but only a machine whose card has that tier can take it.
  The unsent pilots cover it first (a need from its own tier's, then the closest larger tier's, the
  larger needs first) and are kept whichever tier they are in. A tier with an unsent pilot left over
  from its own need that has waited 30 minutes (no card of that tier asks for work) covers no
  smaller need: its pilots left are cancelled and the smaller need is offered again. A tier's
  `cancel_unsent` is its unsent pilots that cover nothing;
- what is still needed is `pilots_wanted`, within the shared limits (`unsent_buffer − unsent`,
  `mint_per_hour` left, and `max_pilots − outstanding`), the largest tier's need first: each new
  pilot in the tier, of the need's own and the larger ones, with the fewest offers for that need (the
  smallest on a tie). A standard need of two is offered as one standard and one big pilot, and as
  machines take them the next keep the two even: a 24 GB card finds big pilots for work the
  standard tier can do, and a 16 GB card still finds standard ones. A unit of need is never offered
  in two tiers at once, where two machines could take both and one would sit idle.

The top-level `target`, `pilots_wanted` and `cancel_unsent` are the tiers' sums, and `tiers` has
each: `{"standard": {"ctx", "target", "pilots_wanted", "cancel_unsent", "outstanding", "unsent", "unconnected"},
"big": {…}}`. A pilot created without a tier, or with a tier the config no longer has, counts as
the largest. So a connector that names no tier gets the largest kind for the whole `pilots_wanted`
(they serve every tier's need), and its `cancel_unsent` is only surplus of that kind. A node's
slots count for a project with a floor only as far as its models with that much context have them.

Open tasks are queued or leased; a runner worker counts once it claims (a task or none), renews a
lease or says it waits at its slot gate, and the distinct workers holding leases count after a restart.

**A worker waiting for a model slot counts.** A runner's slot gate (the harness's `slotgate.py`) holds
a worker back while the project's leased model tasks fill `per_slot` × the GPU slots online, so that
worker claims nothing. Counted only by its claims, it would be invisible: the slots online would cap
the sessions that count at those they already serve (`have`), and no pilot could be asked for while
any GPU is online (seen on 2026-11-29: 46 open tasks, about 10 workers, 2 busy slots, no pilot
wanted). So the gate says it waits, at most once a minute, with a claim of `{"worker", "waiting":
true}`: it leases nothing (204) and counts the worker as active for 5 minutes, like a claim. It takes
the worker only (anything else with it: 400). `science.runner_workers_waiting` is how many of
`runner_workers` last said they wait and hold no lease. An older gateway refuses the field (400,
nothing claimed) and an older harness never sends it; either way the demand is as before. A waiting
worker asks for GPUs, never for runners: runner autoscaling sizes the pool by `/v1/stats/pressure`
(`reach`, "Science reach"), which counts no workers. The sessions need no
cap of their own by the tasks not yet leased: a leased task beyond the slots online waits for a slot
too, and the sessions the slots serve are taken off as `have`.

The answer shows each part
(`science` with `runner_workers_waiting`, `chat` with the chat pilots' numbers and `opt_ins`, the accounts with a user of the connector that chose science, chat and API and, under the chat rules, accepted the operator terms, `pilots` by state with `unconnected` apart from `bound`, `capped_by`). The spend cap is a hook for the monthly cap on
feeding pilots with science; none is set yet. The science part counts the same open
tasks and slots as runner autoscaling's `reach`, seen from the other side: here pilots are bounded
by runners, there runners by the GPU slots online and those pilots can still bring ("Science
reach"), so more open tasks bring more runners, whose waiting workers bring pilots.

### Email sign-in (one-time code and link)

An `email` section inside `accounts` adds "Email me a code" (no passwords). All fields are
required:

```json
"email": {
  "smtp_host": "email-smtp.eu-north-1.amazonaws.com",
  "smtp_port": 587,
  "smtp_user": "<SES SMTP user>",
  "smtp_password": "<SES SMTP password>",
  "from": "AIs@home <noreply@aisathome.org>",
  "email_keys": [{"id": "2026-10", "secret": "<32+ random characters>"}]
}
```

- **What is stored.** Never the address: an email account gets a random id (`em:<hex>`) and
  `email_macs`, the normalised address as HMAC-SHA256 under a key of `email_keys` (still
  personal data). Normalisation: trim, lowercase, and for gmail.com/googlemail.com without
  dots and `+tag`. Version 1 takes ASCII addresses only (no NFC/IDNA needed; a Unicode
  domain can be typed in its `xn--` form). Codes and link tokens live only in memory, as
  SHA-256 hashes; a restart drops pending sign-ins.
- **Key rotation.** Put a new key first in `email_keys` and keep the old ones after it. A
  sign-in found under an old key is rewritten under the current one; drop an old key once
  the accounts that matter have signed in again (accounts still under it can no longer sign
  in by email).
- **The flow.** `POST /account/email` always answers the same and sets a 10-minute `pending`
  cookie; the mail goes out from a queue afterwards (SMTP with STARTTLS required). It holds a
  6-digit code and a link `<public_url>/account/email#t=<token>` (token in the fragment, so
  it never reaches a server log). The code or link works only in the browser that asked
  (the pending cookie), once, for 10 minutes; mail scanners opening the link change nothing.
- **Limits** (in memory). Sends: per address 1/minute, 5/hour, 10/day; per client 10/hour,
  30/day (rightmost `X-Forwarded-For` when the connection comes from loopback or a
  `trusted_proxies` peer; IPv6 per /64); 300/day in all. Wrong codes: 5 end an attempt; 20 per
  address in 24 h pause email sign-in for that address for an hour (a new code does not
  reset the count). Requests over a limit, for throwaway domains, or during a pause get the
  same answer and no mail.
- **Throwaway domains.** `gateway/disposable_domains.txt` is the CC0 list from
  [disposable-email-domains](https://github.com/disposable-email-domains/disposable-email-domains),
  embedded at build time. Refresh it with
  `curl -fsSL https://raw.githubusercontent.com/disposable-email-domains/disposable-email-domains/main/disposable_email_blocklist.conf | grep -E '^[a-z0-9.-]+$'`,
  keeping the header comment (update its commit and date).
- **SES.** Verify the sending domain (DKIM), request production access, and keep
  account-level suppression on (the default): SES then keeps addresses that bounce or
  complain on its suppression list, in clear. The privacy page says so.

## Endpoints

Every route the gateway serves, with what a request needs before its handler runs: the policy it is
registered with in the route table (`gateway/internal/routes`). The gateway itself checks the two
form policies: the form, the session and that the request came from this site. A route that takes a
key has its handler check that key. "Needs" is what the policy asks first; a handler may ask more:

- The operations page and its form (`/account/ops`) are for admin accounts only.
- The account settings (`/v1/account/settings`) take only a key an account created, not a
  configured or project key.
- Of the project-key routes, the campaign and result reads are open to anyone for a project whose
  queue is public (`public_queue`), and the task and priority reads also take an admin's session.
- A node connects with its token or a pilot's credentials, asks about itself with its token, and polls
  a link with the code it was given; registering needs no credential.

Some routes exist only when their part is configured (accounts, GitHub or Google sign-in, email
sign-in); the table shows them all. The sections above describe what each endpoint does.

<!-- endpoints: generated by go generate ./gateway/internal/routedoc; do not edit by hand -->

| Method | Path | Needs |
|---|---|---|
| GET | `/account` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/account/assets/{name}` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/account/auth` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/account/callback` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/account/callback/google` | nothing before the handler (public, or the page checks the session itself) |
| POST | `/account/connectors/{id}/claim` | a form from this site's pages, signed in |
| POST | `/account/connectors/{id}/password` | a form from this site's pages, signed in |
| POST | `/account/connectors/{id}/run` | a form from this site's pages, signed in |
| POST | `/account/contact/connect` | a form from this site's pages, signed in |
| POST | `/account/contact/email` | a form from this site's pages, signed in |
| POST | `/account/contact/off` | a form from this site's pages, signed in |
| GET | `/account/email` | nothing before the handler (public, or the page checks the session itself) |
| POST | `/account/email` | a form from this site's pages |
| POST | `/account/email/verify` | a form from this site's pages |
| POST | `/account/keys` | a form from this site's pages, signed in |
| POST | `/account/keys/revoke` | a form from this site's pages, signed in |
| GET | `/account/login` | nothing before the handler (public, or the page checks the session itself) |
| POST | `/account/login` | a form from this site's pages |
| POST | `/account/logout` | a form from this site's pages |
| POST | `/account/nodes` | a form from this site's pages, signed in |
| POST | `/account/nodes/confirm` | a form from this site's pages, signed in |
| GET | `/account/nodes/live` | nothing before the handler (public, or the page checks the session itself) |
| POST | `/account/nodes/pref` | a form from this site's pages, signed in |
| POST | `/account/nodes/revoke` | a form from this site's pages, signed in |
| GET | `/account/notice/chat` | nothing before the handler (public, or the page checks the session itself) |
| POST | `/account/notice/dismiss` | a form from this site's pages |
| POST | `/account/operator` | a form from this site's pages, signed in |
| GET | `/account/ops` | nothing before the handler (public, or the page checks the session itself) |
| POST | `/account/ops/clear` | a form from this site's pages, signed in |
| POST | `/account/theme` | a form from this site's pages |
| POST | `/account/username` | a form from this site's pages, signed in |
| GET | `/healthz` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/link` | nothing before the handler (public, or the page checks the session itself) |
| POST | `/link` | a form from this site's pages, signed in |
| GET | `/stats/` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/stats/{file}` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/v1/account/settings` | an API key, checked by the handler |
| PATCH | `/v1/account/settings` | an API key, checked by the handler |
| POST | `/v1/chat/completions` | an API key, checked by the handler |
| GET | `/v1/connectors/{id}/ban-notices` | the connector's key, from its allowed addresses |
| POST | `/v1/connectors/{id}/ban-notices/{user}` | the connector's key, from its allowed addresses |
| GET | `/v1/connectors/{id}/demand` | the connector's key, from its allowed addresses |
| POST | `/v1/connectors/{id}/hosts` | the connector's key, from its allowed addresses |
| GET | `/v1/connectors/{id}/pilots` | the connector's key, from its allowed addresses |
| POST | `/v1/connectors/{id}/pilots` | the connector's key, from its allowed addresses |
| GET | `/v1/connectors/{id}/pilots/{pid}` | the connector's key, from its allowed addresses |
| POST | `/v1/connectors/{id}/pilots/{pid}/bind` | the connector's key, from its allowed addresses |
| GET | `/v1/connectors/{id}/pilots/{pid}/credit` | the connector's key, from its allowed addresses |
| POST | `/v1/connectors/{id}/pilots/{pid}/reported` | the connector's key, from its allowed addresses |
| POST | `/v1/connectors/{id}/pilots/{pid}/reported-host` | the connector's key, from its allowed addresses |
| GET | `/v1/connectors/{id}/requests` | the connector's key, from its allowed addresses |
| POST | `/v1/connectors/{id}/requests/{rid}` | the connector's key, from its allowed addresses |
| POST | `/v1/connectors/{id}/users/{user}/operator-terms` | the connector's key, from its allowed addresses |
| GET | `/v1/models` | an API key, checked by the handler |
| GET | `/v1/node/connect` | the node's own credentials, checked by the handler |
| POST | `/v1/node/link` | the node's own credentials, checked by the handler |
| POST | `/v1/node/link/poll` | the node's own credentials, checked by the handler |
| POST | `/v1/node/register` | the node's own credentials, checked by the handler |
| GET | `/v1/node/release` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/v1/node/self` | the node's own credentials, checked by the handler |
| GET | `/v1/projects/{id}/campaigns` | the project's key, checked by the handler |
| DELETE | `/v1/projects/{id}/campaigns/{campaign}` | the project's key, checked by the handler |
| GET | `/v1/projects/{id}/campaigns/{campaign}` | the project's key, checked by the handler |
| PATCH | `/v1/projects/{id}/campaigns/{campaign}` | the project's key, checked by the handler |
| PUT | `/v1/projects/{id}/campaigns/{campaign}` | the project's key, checked by the handler |
| DELETE | `/v1/projects/{id}/campaigns/{campaign}/priority` | the project's key, checked by the handler |
| GET | `/v1/projects/{id}/campaigns/{campaign}/priority` | the project's key, checked by the handler |
| PUT | `/v1/projects/{id}/campaigns/{campaign}/priority` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/heartbeat` | the project's key, checked by the handler |
| GET | `/v1/projects/{id}/priorities` | the project's key, checked by the handler |
| GET | `/v1/projects/{id}/queue` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/v1/projects/{id}/results` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/results` | the project's key, checked by the handler |
| DELETE | `/v1/projects/{id}/results/{result}` | the project's key, checked by the handler |
| PATCH | `/v1/projects/{id}/results/{result}` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/runner-metrics` | the project's key, checked by the handler |
| GET | `/v1/projects/{id}/status` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/status` | the project's key, checked by the handler |
| GET | `/v1/projects/{id}/tasks` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/tasks` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/tasks/claim` | the project's key, checked by the handler |
| GET | `/v1/projects/{id}/tasks/{task}` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/tasks/{task}/cancel` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/tasks/{task}/complete` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/tasks/{task}/exported` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/tasks/{task}/fail` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/tasks/{task}/heartbeat` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/tasks/{task}/max_tries` | the project's key, checked by the handler |
| POST | `/v1/projects/{id}/tasks/{task}/order` | the project's key, checked by the handler |
| GET | `/v1/stats` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/v1/stats/credit` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/v1/stats/history` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/v1/stats/pressure` | nothing before the handler (public, or the page checks the session itself) |
| GET | `/v1/tasks` | nothing before the handler (public, or the page checks the session itself) |

<!-- endpoints: end -->
