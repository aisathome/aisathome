# AIs@home gateway ↔ node protocol, version 2

SPDX-License-Identifier: Apache-2.0

A **node** runs next to a local OpenAI-compatible inference engine (llama-server) and
opens **one outbound WebSocket** to a **gateway** (an AIs@home project server). Nodes never
accept inbound connections, so they work behind NAT and home routers. A node may connect
to several gateways (one connection each, chosen by the volunteer). Gateways never share
users, keys or billing.

## Connection

- `GET wss://<gateway>/v1/node/connect`
- Header: `Authorization: Bearer <node token>`: a token from the gateway's account page
  (`nt-<node id>.<secret>`; `node_id` in hello must be that id) or one issued by the gateway
  operator.
- A gateway may limit how often one token connects: over its limit it answers HTTP **429** with
  `Retry-After` (seconds) instead of upgrading. A node treats that as a lost connection and tries
  again with backoff (the reference node: 1 s doubling to 15 s, without reading `Retry-After`).
- Every frame is one UTF-8 JSON object with a `type` field. Unknown fields must be ignored.

### Credentials

The credentials the gateway issues (Go: `credentials.go`, the one definition the gateway and the node use).
A secret is 32 random bytes in unpadded base64url (RFC 4648 §5), 43 characters; hex is lower case.

| credential | form | node id it carries |
|---|---|---|
| node token, an account's node | `nt-n-<8 hex>.<secret>` | `n-<8 hex>` |
| node token, a node without an account | `nt-a-<8 hex>.<secret>` | `a-<8 hex>` |
| pilot credential (a connector's bounded session) | `pc-<12 hex>.<secret>` | `p-<12 hex>` |
| API key (for clients, never sent to a node) | `ak-<secret>` | none |

A node token from the gateway operator's config has a free-form id and secret.

## Protocol versions

The protocol version is a small integer; it goes up by one when the messages change in a way
the other side must know about. The node says which version it speaks in `hello`
(`protocol_version`); a `hello` without it comes from a node released before versions existed
and speaks **version 1**. The gateway accepts a range of versions (config `node_protocol_min`,
`node_protocol_max`; by default its own version and the one before it, so the current and the
previous node release both work) and answers with `welcome`, which names the version it speaks
with this node and the range. A version outside the range is refused: instead of `welcome` the
gateway closes the connection with code **4001** and a reason for the volunteer (at most 123
bytes), e.g. `node protocol version 1 not supported (gateway supports 2-3): update the node
agent`. The reference node logs the reason, shows it in its local UI and `aisathome-node
status`, and tries again only after 10 minutes. Old versions are retired on a published
schedule, by raising `node_protocol_min`. An optional addition that the other side may ignore is a
feature instead, with no new version ("Features and error codes", below): a feature may be ignored, a
version bump must be understood.

The `protocol` field (`"0.1"`) is frozen: gateways before versions refuse a node whose
`protocol` does not start with `0.`, so nodes keep sending it; gateways keep sending it in
`welcome`, and compare versions only by `protocol_version`.

| version | nodes | what changed |
|---|---|---|
| 1 | v0.1.0 to v0.3.0 (no `protocol_version`) | the messages below, without the version fields |
| 2 | v0.4.0 and later | `hello.protocol_version`; `welcome.protocol_version`, `protocol_min`, `protocol_max`; refusal with close code 4001 |

## Messages

| type | direction | fields | meaning |
|---|---|---|---|
| `hello` | node → gw | `node_id`, `protocol`, `protocol_version`, `agent`, `models[]`, `features[]` | first frame. `models[]` = `{name, roles[], slots, ctx}`; `protocol_version` absent = 1; `features[]` (optional) below |
| `welcome` | gw → node | `gateway_id`, `protocol`, `protocol_version`, `protocol_min`, `protocol_max`, `features[]` | accepted, speaking `protocol_version` (the node's). An unsupported version is closed with code 4001 instead (see above) |
| `heartbeat` | node → gw | `active`, `paused` | every ~10 s, and at once when `paused` changes. Gateways drop nodes silent for more than 45 s. `paused` (optional, default `false`): send no new requests; requests in flight finish |
| `request` | gw → node | `req_id`, `body` | an OpenAI `/v1/chat/completions` body; `model` is a model name from `hello`, and `stream` is always `true` |
| `cancel` | gw → node | `req_id` | the gateway gave up on the request (client gone, stall, too much output, guard); stop work, then end the request with `error` (or `done` if it had finished) once the engine has let go of it |
| `chunk` | node → gw | `req_id`, `data` | one OpenAI `chat.completion.chunk`, passed through unchanged |
| `done` | node → gw | `req_id`, `usage` | finished. `usage` = `{prompt_tokens, completion_tokens, cached_tokens, duration_ms}` |
| `error` | node → gw | `req_id`, `error`, `code`, `status` | failed. Before any `chunk`, the gateway may retry on another node. `code` and `status` (optional) below |

### Features and error codes

A **feature** is an optional addition that the other side may ignore; a change the other side must
understand raises the protocol version instead. Each side lists the features it supports in `features[]`
(`hello` for the node, `welcome` for the gateway); a feature it does not know, it ignores, and no list
means none. A side never has to wait for the other's list: a field a feature adds is ignored by a side
that does not know it (unknown fields must be ignored).

| feature | what it adds |
|---|---|
| `error_codes` | `error.code`: why the request failed, as one of the codes below; `error.status`: with `engine_status`, the engine's HTTP status |

With a `code`, the gateway goes by the code and does not read `error`; without one (a node before
`error_codes`) it reads `error` as before. A code the gateway does not know counts as a node error. Either
way the text of `error` is the node's own and untrusted: the gateway never logs it or passes it on, only the
category. The reference node keeps its texts as they were, for gateways before codes.

| code | meaning | gateway category |
|---|---|---|
| `context_length_exceeded` | the request does not fit the engine's context | `context_length_exceeded`: the client gets OpenAI's context error, no retry |
| `engine_unreachable` | the node could not reach its engine | `engine unreachable` |
| `engine_stalled` | the engine sent nothing within the node's timeout | `engine stalled` |
| `engine_stream_ended` | the engine's stream ended before the answer was complete | `engine stream ended early` |
| `engine_status` | the engine answered with an HTTP error, `status` (100 to 999) | `engine returned <status>` |
| `paused` | the volunteer paused the node | `node paused` |
| `cancelled` | the gateway cancelled the request | node error |
| `internal` | anything else | node error |


## Linking a node to an account

Before a node has a token it can get one through a person's browser (a device code flow in the style
of RFC 8628; Go types in `link.go`). Both calls are HTTPS `POST` with JSON on the gateway's address
(the connect URL's host), without authentication:

| call | body | answer |
|---|---|---|
| `/v1/node/link` | `name`, `gpu`, `vram_mib`, `os`, `agent` (all optional: what the node reports about itself; shown to the person, not checked) | `device_code` (the node's secret), `user_code` (e.g. `KXQT-4821`), `verification_uri`, `verification_uri_complete` (with the code), `expires_in` (s), `interval` (s) |
| `/v1/node/link/poll` | `device_code` | `status`: `pending` or `slow_down` (wait `interval` s, then poll again), `approved` (`token`, `node_id`: given once), `denied`, or `expired` (unknown, expired or used: ask for a new code) |

The node shows the person `user_code` and `verification_uri_complete`, keeps `device_code` to itself,
and polls every `interval` seconds until the answer is not `pending` or `slow_down`. A gateway that
refuses to hand out a code answers HTTP 429 with an `error.message` (too many codes from the address
or the network). The token is then used as any node token (above).

A node without an account (below) sends its own token with `/v1/node/link` (`Authorization: Bearer
<token>`): approving then also deletes its identity without an account once the node has picked up its
new token. Any other token there is refused (HTTP 401), and so is a held node (HTTP 403).

## A node without an account

A machine can start without an account (Go types in `register.go`). It serves science only, gets work
only once the gateway's model check has admitted it, and earns no credit until it is linked to an
account (above).

| call | auth | body | answer |
|---|---|---|---|
| `POST /v1/node/register` | none | `accept_terms` (required `true`: the person was told they must be 18 or older and that running the node accepts the terms), `agent` | `token` (`nt-a-<8 hex>.<secret>`, given once), `node_id` (`a-<8 hex>`) |
| `GET /v1/node/self` | `Bearer <node token>` | none | `node_id`, `anonymous`, `science_only`, `state` (`checking`, `admitted`, `held`, `offline`, `no_check`, or `serving` for an account's node), `checks_passed`, `checks_needed`, `message` |

`register` answers HTTP 429 when the address or the network registered too many nodes, and 503 when the
pool for nodes without an account is full, closed, or the gateway has no model check to admit them.

## Connector API

A **connector** (the BOINC bridge is the first) brings machines to the network in bounded serving sessions,
**pilots**, each of which connects as a node with a pilot credential (above). It talks to the gateway over
HTTPS on `/v1/connectors/<connector id>` with its own key (`Authorization: Bearer <key>`); a body is JSON of at
most 4 KiB, and an answer other than 2xx is `{"error": {"message", "type"}}`. Go types in `connector.go`, the
one definition the gateway and the bridge use; what each call does is in `docs/gateway/connector-api.md`, "Connectors and
pilots".

| call | body | answer |
|---|---|---|
| `GET /demand` | none | `Demand`: pilots to create and unsent ones to cancel, per tier and for chat pilots |
| `POST /pilots` | `deadline`, `tier`, `chat` | `NewPilot` (201): `pilot` and its `credential`, given once; 409 at `max_pilots`, 429 over `mint_per_hour` |
| `GET /pilots?state=&limit=` | none | `PilotList`, newest first, `limit` 1 to 500 (default 100) |
| `GET /pilots/<pid>` | none | `PilotAnswer` |
| `POST /pilots/<pid>/bind` | `user`, `host`, `team` (the connector's ids) | `PilotAnswer`; `ended` at once (`end_reason` `host held: <rule>`) for a held host or user |
| `POST /pilots/<pid>/reported` | `outcome`: `success`, `error`, `cancelled` or `expired` | `PilotAnswer`: the pilot has ended |
| `GET /pilots/<pid>/credit` | none | `PilotCredit`: `final`, `final_at`, `credit` (once final), `withheld` |
| `POST /pilots/<pid>/reported-host` | `ReportedHost`: `plan_class`, `app_version`, `platform`, `os`, `os_version`, `client_version`, `gpus` (`type`, `model`, `count`, `vram_mib`, `driver`), all optional; at most 16 KiB | 204; 409 for a pilot never bound; a gateway before it: 404. Kept cleaned as the pilot's `reported_host` (in `PilotAnswer`, not in `PilotList`): reported by the connector, not checked, display only |
| `GET /requests` | none | `RequestList`: people's pending requests (`create_link`, `claim`, `show_password`, `set_email`), at most 50 |
| `POST /requests/<rid>` | `RequestAnswer`: `ok` and `user`, `key`, `password`, or `error` and `reason` (`email_taken`) | `RequestResult` |
| `GET /ban-notices` | none | `BanNoticeList` |
| `POST /ban-notices/<user>` | `banned_at`, `email` | `BanNoticeResult`: `sent`, or `reason` |
| `POST /hosts` | `window_minutes`, `asked`, `busy`, `eligible_idle`, `ineligible` (`HostReport`) | 204 (a gateway before it: 404) |

A pilot's states are `created`, `bound`, `connected`, `disconnected` and `ended`. A pilot that ends closes its
connection with the reason `pilot: ` and why: `time`, `idle`, `engine` (these end the pilot for good) or
`sigterm`; the gateway keeps no other close text. A pilot id is `p-<12 hex>`, a
request id `r-<16 hex>`. `testdata/connector/` holds one of each body and answer as it goes over the wire:
the gateway's tests write the answers from its handlers, and the bridge's tests check that it sends exactly
the bodies and decodes the answers.

## Gateway behaviour (reference implementation)

- **Routing:** users may name a node model or a **role** (`fast`, `deep`, `agent`). The
  gateway picks a node with a free slot, round-robin, and retries once on another node if
  the first fails before streaming any output. Among the nodes a request may use, a free node
  that recently served a long prefix of the same conversation for the same requester comes
  first (its engine has that prefix cached); a busy one is not waited for.
- **Slots:** a node's slot is busy from `request` until the node's `done` or `error`. After a
  `cancel` it stays busy until that `error` (or `done`) arrives, because the engine may still
  be working on the request (llama-server notices a closed connection within about a second
  and stops at the end of its current batch); at most 120 s
  (`cancel_ack_timeout_seconds`), after which the gateway frees it anyway and logs a warning.
  The reference node waits for its engine's `/slots` to show no more busy slots than it still
  has requests open, at most 90 s; with an engine without `/slots` it ends the request as
  soon as its HTTP request to the engine has ended. Nodes released before this rule (v0.1.0)
  send the `error` at once; they stay compatible.
- **Limits:** a node announces 1 to 8 `slots` per model. A frame may be at most 68 KiB (a
  `chunk`'s `data` at most 64 KiB), an `error` 16 KiB (only the first 2 KiB of its text are
  kept), the `hello` 32 KiB, and any other frame 4 KiB; a larger frame closes the connection. A
  frame that is not valid JSON or does not decode fails the request it names, or every request in
  flight on the node if it names none (the node gets a `cancel`); more than 10 in a row close the
  connection. A request whose messages wait unread at the gateway beyond its budget, and do not
  drain (the client does not keep up), is cancelled, and so is one whose answer exceeds the bytes
  its `max_tokens` allows. In an
  answer the gateway checks (from any node but the requester's own), a chunk it cannot read as one
  plain JSON object of the stream's shape (for example one that names a key twice) ends the answer.
- **Pause:** a node whose last heartbeat said `paused: true` gets no new requests until a
  heartbeat says otherwise. A paused node answers any request that still reaches it (sent
  before the heartbeat arrived, or by a gateway that predates `paused`) with an `error`
  `node paused` (code `paused`) before any `chunk`, so the gateway retries it on another node.
- **Metering:** one usage record per completed request (user, node, operator, model,
  tokens, duration), with tokens as reported by the node. Verification of reported usage
  comes later.
- **Model check:** the gateway sends some requests of its own (probes: greedy, with `logprobs`),
  as ordinary `request` messages; a node answers them as any other. A request may also ask for
  `logprobs` although its client did not; the gateway removes them from the answer. Nodes need not
  know either (`docs/modelcheck.md`, "The gateway's check").
- Users get OpenAI-compatible streaming (SSE) or non-streaming responses. A request with
  `"logprobs": true` (and `top_logprobs`) gets the node's logprobs: in each streamed chunk as
  the node sent it, or joined into `choices[0].logprobs.content` of a non-streaming answer.
  Without it, logprobs a node sends anyway are removed.

## Not yet (planned)

- Sampled verification of node output (the replay of answers; the model check above checks the model, not each answer).
- Honeytokens.
- Reputation.
- Signed node identity (gateway key pinning).
- Batch jobs.
- BOINC-format stats export.
- Per-gateway resource shares on nodes.
