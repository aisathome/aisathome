# Volunteer nodes (self-registered)

Part of [Running a gateway](../gateway.md).

**Every node is untrusted**: a volunteer's, a pilot and a config token's alike,
the maintainer's included; whoever controls a machine can read what it serves. The one exception
is no trust: a requester's **own nodes** (standalone nodes registered to the requesting account,
not its pilots) may get what that requester sends, its personal data included, since that is its
own data on its own machine. Nothing here is confidential; the measures below make keeping or
misusing data harder and more visible ("hardened, not confidential"). Until 2026-11-20 config
tokens could be marked `"trust": "trusted"`; that and the other trust fields (`min_trust` on keys,
accounts and projects, a connector's `trusted_users`, `model_check.include_trusted`, and the replay
checks' `trusted_nodes`, `trusted_accounts` and `"source": "trusted"`) are now
accepted and ignored, each named once in the log at start (`removed config field ignored`). A
key, account or project that had `min_trust: "trusted"` is served by every node now; `only_operator`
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

**Evidence.** Every stop, hold and flag keeps what matched: a fragment of the **node's answer** (the tool call's decoded arguments with its name, the answer's text, or the stream chunk; never the request), at most 300 bytes around the match, with secrets in the formats the request redaction knows replaced by their kind (`ghp_[redacted]`, also one that only starts or ends inside the fragment), line breaks as spaces and control or format characters (escape sequences, bidirectional overrides, invalid UTF-8) as `\u` escapes; where it matched (`tool call <name>`, `answer text`, `stream`), the host of the address it names, the request id, the node and the time. A hold keeps it in its record in the accounts file (in `state_dir/unrecorded-holds.json` while that write fails); the last 200 events of every kind (`held`, `stopped` for an official installer, `observed` for a stop that held no node because `guard_hold` is `"observe"`, `flagged`) are kept in `state_dir/guard-log.json` (in memory without a `state_dir`). Both are **kept 14 days** (GDPR, data minimisation: long enough to look at a hold after a weekend): older log events are dropped on reading and saving, and a hold's evidence is removed from the accounts file (the hold stays until cleared) and never shown after that; a guard log that does not parse is deleted, not set aside. Admins only: the ops page's "Held nodes" and "Stopped answers" cards, `accounts nodes` and `accounts guard-log [node]` (as of the gateway's last save, every 5 s; needs `-config` with the `state_dir`, not the accounts file). The fragment can repeat what the node copied from the conversation into its answer.

The Nodes and checks tab also says whether guard holds are on (`guard_hold`). A hold shows on `/account/ops` (first on the Now tab, under "Needs you", and on the Nodes and checks tab in the card "Held nodes": node, rule and reason, what matched, since when, connected or not) and in `accounts nodes`, and raises a `node-held` health warning with its rule and time until it is cleared. An admin can clear it on the page too ("Clear hold": the same change as `node-clear`, a same-origin form post, and only the hold the page showed, so a newer one stays); the gateway logs that clear with node, rule and the admin's pseudonym. A guard's hold is written to the accounts file. If that write fails, the node stays held
and the gateway retries every few seconds, logging `HOLD NOT RECORDED` each minute
until it succeeds; `node-clear` works once the hold is in the file. Until then the hold is kept
in `state_dir/unrecorded-holds.json` (with its evidence for at most the same 14 days, and the
host and user holds a pilot's hold makes), so a restart holds the node still; the file is removed
once every hold is recorded, and one that cannot be read stops the start. Without a `state_dir`
a restart before then forgets the hold. More than 1024 unrecorded holds hold every node until a
restart.

Beyond `max_nodes` the page says "the network is full for now" (there is no waitlist for
nodes).
