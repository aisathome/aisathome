# Config, keys and requests

Part of [Running a gateway](../gateway.md).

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
| `max_node_credit_per_account_day` | The most credit the installed nodes of one account (or of one config-token operator) are granted per UTC day; pilots have their own cap per connector. Default 1,800,000, as a connector's `max_credit_per_account_day`; `-1`: no cap. The gateway refuses to start on another negative value. See [credit.md](../credit.md). Read at start. |
| `node_hellos_per_minute`, `node_hello_burst` | How often one node token may connect: a token bucket per token (a config token, an account's node token, a node without an account's token and each pilot's credential, each its own), refilled at `node_hellos_per_minute` and holding at most `node_hello_burst`. A connection over it is answered `429 Too Many Requests` with `Retry-After`, before the WebSocket upgrade (and, once a token's bucket is empty, before the token is even authenticated; only authenticated attempts make or use a bucket); the node agent tries again with its usual backoff (1 s doubling to 15 s). Defaults: 8 per connection the token may hold (8 × `max_nodes_per_token`, so 64 and 64; a `max_nodes_per_token` below 0 counts as 8 here), above what even that many nodes on one token, all reconnecting in a loop, need; a tight reconnect loop is cut to about one a second. `-1` in either turns the limit off. A refusal is logged at most once a minute per token, by its node id, operator and a short prefix of the token's hash, never the token; the count since start is in the nodes card on `/account/ops`. |
| `default_max_tokens`, `max_max_tokens` | `default_max_tokens` (16384) becomes the `max_tokens` of a request that sets neither `max_tokens` nor `max_completion_tokens`, so one request cannot generate, or think, until a volunteer's context is full; `-1` turns it off. `max_max_tokens` (32768) is the most a client may ask for: a higher `max_tokens` or `max_completion_tokens` is lowered to it. |
| `first_chunk_timeout_seconds`, `idle_timeout_seconds` | How long a node may stay silent before an answer's first chunk (330) and between two chunks (150) before the gateway ends the request there; before any output the request is retried on another node ("When a node fails in the middle of an answer" below). Keep them slightly longer than the node agent's own engine timeouts. |
| `state_dir` | Directory for state that survives restarts (daily token budgets, the credit ledger `credit.json` and the daily history `history.json`, saved every 5 s and on shutdown; the guard log `guard-log.json`, below, saved likewise; the task queues; the science database `science.db`, below). Without it a restart gives every key a fresh day and forgets credit, and the science records live in memory. A corrupt budgets file is logged and ignored; a corrupt ledger is set aside as `credit.json.bad`. |
| `site_stats_file` | The site statistics file `tools/sitestats` writes on the same host (daily aggregates only), read for the funnel card on `/account/ops`: visitors, views of the node pages (`/node/`, `/node/windows/`, `/node/install/`, `/node/binaries/`) and install starts (fetches of `/node.sh`). Read-only, reread when it changes. Absent or unreadable: the card shows the gateway's own counts and says why the site's are missing. |
| `node_release_url` | GitHub's API address of the node's latest release, `https://api.github.com/repos/aisathome/aisathome/releases/latest`, served at `GET /v1/node/release` for the website's Windows download ("The latest node release" below). Unauthenticated: no token. Absent: off, and that endpoint answers 503 (the site shows the release it was built with). Read at start. |
| `tokenizer_file`, `tokenizer_sha256` | The model's `tokenizer.json`, so the gateway counts tokens for credit itself (see [credit.md](../credit.md)); the gateway refuses to start if the file does not match the SHA-256. |
| `models` | Counting and credit per model, by the name nodes announce (exact, case included): `{"<model>": {"credit_factor": 1.25, "count": "node"}}`. `credit_factor` multiplies the credit of the model's answers, pilots' answers and replays (default 1; above 0 and at most 2). `count` is who counts its tokens: `"gateway"` (default: the gateway's tokenizer, when `tokenizer_file` is set) or `"node"` (the node's reported counts, clamped, also with a tokenizer: for a model the tokenizer and chat template do not fit). A model not named is counted and credited as without the block. The gateway refuses to start on a factor or count outside those values. See [credit.md](../credit.md). Read at start. |
| `model_check` | The gateway's model check of every node and pilot: secret probe prompts at random times, in the request shape of the traffic nodes serve when the reference has one, their logprobs compared with a secret reference ([modelcheck.md](../modelcheck.md), "The gateway's check" and "Request shapes"). `enabled`, `references` (`model`, `file`, `sha256`, and for a reference in a request shape the `project` it was taken from, whose nodes alone get its probes, besides the model's format-1 reference, which every other node gets; the gateway refuses to start if a file is missing or does not match, or a shape holds what it keeps from nodes), `interval_seconds` (1800), `recheck_seconds` (300), `pilot_idle_seconds` (600: a pilot that has had no request but probes for this long gets no probe until one comes, so it can leave by its 30-minute idle rule; at least 60), `withhold` (false: observe-only; when true, a failing node is held, and only after 3 days of observing), `cover_share` (0.2: the share of the requests of the probes' kind that ask for the same probabilities; only 1 removes that sign), `no_answer_fail` (3: a record with no passed check among its last 25 attempts and at least this many probe prompts the node left unanswered by its own doing, stalled, left or past the deadline, is fail; 1 to 25; [modelcheck.md](../modelcheck.md), "Result"). Results in `state_dir/model-check.json`, on `/account/ops` and `aisathome-gateway accounts model-check`. Read at start. |
| `node_protocol_min`, `node_protocol_max` | The node protocol versions the gateway accepts (`protocol/PROTOCOL.md`, "Protocol versions"). Default: the gateway's own version and the one before it, so nodes of the current and the previous release connect. A node outside the range is refused with close code 4001 and a reason its volunteer sees, logged as `msg="node refused: unsupported protocol version"`. Every connect logs `protocol=<version>`; the account page shows it next to the node's software version. Max cannot exceed the gateway's own version; raise min only on a published retirement date. |
| `guard_known_addresses` | Web addresses the guards count as known (not flagged) in tool calls from nodes even when the request does not name them (see "Guards" below): `"host"` (with its subdomains) or `"host/path"` (that host, the path and below, segment by segment), lower case, no scheme. Absent: the built-in list of Lean and Mathlib sources (`github.com/leanprover-community`, `github.com/leanprover`, `leanprover-community.github.io`, `lean-lang.org`, `cache.mathlib.org`, `lakecache.blob.core.windows.net`); `[]` turns it off; a list replaces it. Read at start. |
| `guard_official_installers` | Install scripts whose download piped into a shell (`curl … \| sh`, `sh -c "$(curl …)"`) stops a node's answer as any other but does **not hold the node** (see "Guards" below): `"host"` (with its subdomains) or `"host/path"` (that path and below), https only, written as `guard_known_addresses`. Absent: the built-in list, from each project's own install page: `sh.rustup.rs`, `astral.sh/uv`, `astral.sh/ruff`, `raw.githubusercontent.com/nvm-sh/nvm`, `deno.land/install.sh`, `deno.land/install.ps1`, `bun.sh/install`, `bun.sh/install.ps1`, `raw.githubusercontent.com/homebrew/install`, `elan.lean-lang.org`, `raw.githubusercontent.com/leanprover/elan`, `install.python-poetry.org`; `[]` turns it off (every such answer then holds its node, when `guard_hold` is `"hold"`); a list replaces it. Read at start. |
| `guard_hold` | What a guard stop does to the node (see "Guards" below): `"observe"` (the default, also when absent, empty or null) stops the answer only: the node is not held, a pilot keeps its credit and its connector host or user is not held, and the guard log records the stop as `observed` (the ops page lists it under "Stopped answers" and raises a warning card for the node for 7 days). `"hold"` also holds the node until cleared, withholds its pilot's credit and holds the pilot's connector host (or user). An official installer never holds. Any other value stops the gateway at start. Read at start. |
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
opencode `--auto`. The guards stop (and, with `guard_hold` `"hold"`, hold) for it on every node, an account's too (see "Guards"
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
