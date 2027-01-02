# Connectors and pilots

Part of [Running a gateway](../gateway.md).

A **connector** is an outside system that brings machines in bounded serving sessions, **pilots**.
The BOINC project's bridge (`aisathome-bridge`, `boinc/docs/bridge.md`) is the first: a BOINC work unit is one pilot, a run of
`aisathome-node pilot` that serves for up to 4 hours (its work unit's runtime estimate is at most
that; `boinc/docs/files.md`). The gateway is the source of truth: it mints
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
  "reach_headroom": 7,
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
| `reach_headroom` | The pilot slots a runner pool is sized for beyond the pilots machines have taken (default 7; counted as at least `unsent_buffer`): `now.reach` of `GET /v1/stats/pressure` counts the pilots on their way and this many of those that can still come, the unsent ones included ("Science reach" in [statistics.md](statistics.md#science-reach)). About one runner's workers: that many machines can take a pilot at once and find a runner worker waiting. |
| `max_credit_per_pilot`, `max_credit_per_account_day` | Credit caps (default 150,000 and 1,800,000; `-1`: none). See `docs/credit.md`. |
| `credit_hold_minutes` | How long after its last disconnect an ended pilot's credit becomes final (default 1440, a day; 10 to 20160). Until then a guard hold or the model check can still withhold it. A connector may set a shorter hold (the project's own BOINC connector uses 360, 6 hours), as long as it leaves the time for a guard hold or a model check that lands after a pilot ends; a staging gateway whose bridge grants BOINC credit 0 can go lower, so that a test sees the credit reach BOINC the same hour. |
| `hold_hours` | When one of its pilots is held (a guard stopped its answer with `guard_hold` `"hold"`, or the model check failed it while withholding), the connector host it ran on (BOINC's host id, from the bind) is held this long: a pilot bound to that host meanwhile is ended at its bind (`end_reason` `host held: <rule>`), its credential refused and its credit withheld, and the host's other open pilots end the same way when the hold starts. Unset: 72; `0`: until the operator clears it (`accounts host-clear`, or `node-clear` of the held pilot); at most 8760. See "Held hosts" below. |
| `hold_users` | Off by default. On, such a hold also holds the pilot's connector user, with all of that user's hosts. |
| `ban_notices` | Off by default. On, a ban the operator gives with the rule broken (`accounts ban <id> "<rule>"`) emails each of the account's users at this connector who has a real address, once: the rule and the appeal route. Needs `accounts.email` (the mail goes through its SMTP server) and `accounts` with `address_domain`. See "Ban emails" below. |
| `pilot_tiers` | Optional: the kinds of pilot it brings, by the context their model serves (the node's tiers: `standard`, 16 GB cards at 81,920 tokens; `big`, 24 GB cards at 196,608). Names 1-32 lower-case letters, digits, `_` or `-`; names distinct; at most 8. A pilot is created for one tier, and the demand says how many of each are wanted ("Pilots wanted"). The gateway routes a pilot by what it announces once connected; the tier only sizes the demand. None: one kind of pilot, as before tiers. A tier of a second model family (for example Muse tiers beside Qwen's, offered to test hosts only) adds: `family`, the model family it runs (the first tier's family is the first family; tiers that name no family keep distinct contexts, while a named family's tiers may share a context with each other and with other families'); `roles`, the roles its pilots announce that a task may ask for with its label `model` (`agent-muse`; a role belongs to one family, and a task labelled with a role no family lists is the first family's); and `unlabelled_weight`, 0 to 1000, its share of the tasks with no `model` label against the other families' tiers of the same context (unset: 1 for the first family's tiers, 0 for the others', so all unlabelled work stays with the first family; a positive weight also lets that family's nodes online serve unlabelled work in the demand, so set one only once runners run unlabelled tasks on either model). With one family these change nothing ("With model families" in pilots-wanted.md). `node_tier`: the node's tier (`node/setup/tiers.json`) its pilots run when the bridge's tier names another (the bridge's `node_tier`); unset, the tier's name. A pilot of a tier that is a node tier must announce that node tier's model name alone, or it is refused at connect (`docs/credit.md`, "Its tier's model"). |
| `accounts` | Optional: people link their account to the connector's users from the account page ("Linked accounts" below). `name` as people know the connector; `attach_url` (https) what machines attach to; `attach_command` the one-line attach, `{url}` and `{key}` replaced; `key_url` (https) where people find the account key to claim with (BOINC: `weak_auth.php`, which shows both keys); `terms_url` (https, optional) the connector's terms of use, which "Run on" then asks the person to accept ("Linked accounts" below); `address_domain` the domain of the pseudonymous addresses links from before 2026-12 have (mail to it should be dropped; new links get the person's own address, and an address there is refused). |

Connectors need accounts (a pilot serves as an account's node) and work best with a `state_dir`
(the records are in `state_dir/science.db`; without one they are in memory).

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

A pilot is one work unit, so a hold on the pilot alone (a guard stopped its answer with `guard_hold` `"hold"`, or the model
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
  idle; its result is then validated as invalid (`boinc/docs/validator.md`, "The validator"). The bridge does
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
