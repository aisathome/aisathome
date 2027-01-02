# Credit

Volunteers earn credit for the GPU time their nodes give others. It is recognition in
BOINC's unit, never money, and it is anchored to BOINC's
cobblestone for decode: one output token of a 27B model is about 2 × 27e9 FLOPs, and
4.32e11 FLOPs make one credit.

| Per token | Credit |
|---|---:|
| output (generated: text, reasoning, tool calls, end of turn) | 0.125 |
| new prompt token | 0.0125 |
| cached prompt token | 0.00125 |

- **Counted by the gateway** (Qwen models). It renders the forwarded request with Qwen3.8's chat template
  (`gateway/internal/count`) and counts it with its own byte-level BPE tokenizer
  (`gateway/internal/tokenizer`); the output from the text and tool calls it relayed. For these models
  the node-reported counts are kept in the usage log (`usage`) but not used: each line has `counted`
  (`"gateway"`, or `"node"` without a tokenizer or for a model counted by its nodes, below, when
  the node's counts are used, clamped as for budgets), `tokens` and `credit`.
- **Models the tokenizer does not fit are counted by their nodes.** The gateway's tokenizer and
  chat template are Qwen3.8's. A model of another family (another vocabulary, another template) is
  listed in the gateway's `models` block with `count: "node"`: its answers are metered from the
  node's reported counts, clamped as for budgets, and their usage records say `counted: "node"`.
  With a tokenizer loaded, each count is also bounded by the gateway's own count of the same text:
  at most one and a half times it, plus 256 tokens for the prompt (the other template's own tokens)
  and 32 for the output (`clamped` in the record when it was cut), so a node cannot inflate its
  credit by overstating its counts. The rules for what earns credit are the same (nothing
  if nothing reached the client; a cancelled answer's output is the node's count, at most one token
  per chunk written to the client). Cached prompt tokens stay the gateway's decision: the node's
  prompt count is cached in the share of the rendered prompt's bytes that the cache matched (the
  node's own cache claim is still ignored). That share is measured on the prompt as Qwen3.8's
  template renders it, which may keep or drop earlier reasoning differently from the model's own. Of the answer checks only `speed` runs, on the node's
  count; the reasoning-budget rule needs the gateway's count of the reasoning and is skipped, and
  the node's count is already clamped to `max_tokens`, so `max-tokens` cannot fail.
- **A factor per model.** The `models` block may give a model a `credit_factor` (above 0, at most
  2; 1 when absent): the credit of each of its answers, computed as above, is multiplied by it
  before rounding to a millionth. It is applied in the one place credit is computed, so it covers
  answers, pilots' answers and replay checks alike, and before the caps and checks that follow. A
  usage record whose model has a factor other than 1 says so (`credit_factor`); `credit` is after
  the factor. A model the block does not name is counted and credited as it always was. So a
  network's live rate for a model is the base rate in the table times the model's factor. A changed
  factor applies to answers from then on; credit already granted stays as it is. The public network
  credits at twice the base: factor 2 for the Qwen models; the Muse models have base factors of their
  own (0.97 for the 24 GB and 16 GB tiers, 0.58 for the 12 GB tier), so 1.94, 1.94 and 1.16.
- **As the engine renders it.** Prompts are counted as the installed llama-server renders
  them (`--no-reasoning-preserve`): earlier turns' reasoning counts only when the request sets
  `chat_template_kwargs.preserve_thinking: true` (or llama.cpp's `preserve_reasoning`).
- **A continued message is not output.** A request whose last message is the assistant's has
  llama-server continue that message (`prefill_assistant`). llama.cpp b11146 streams the message
  back first; the output count leaves it out (and the end of thinking the prompt holds), so only
  what the engine generated after it counts. The prompt still renders that message as a closed
  turn, a few tokens more than the engine reads.
- **Cache decided by the gateway.** A prompt counts as cached up to the longest prefix the
  same node served the same requester (account, chat user or key) within 10 minutes. Only
  chained hashes of 256-byte blocks are kept, bounded per node (32 conversations of up to
  128k tokens) and in all (256 nodes). The node's cache claim is ignored.
- **No credit if no value is delivered**. Credit is for what reached the
  client:
  - `ok` (the client got the whole answer, end included): the prompt, all output and the
    end-of-turn token.
  - `cancelled` (the client left, was too slow, or a write to it failed): the prompt and the
    output that was written to the client, as the node sent it (`tokens.completion` counts
    only that part; no end-of-turn token, and no end of thinking if the answer broke off in
    its reasoning). Text the secret restorer still holds back (it could be the start of a
    placeholder) has not been written, and counts as the node wrote it once it is, never as
    the restored secret. An answer whose end (held tool calls, `[DONE]`) never reached the
    client is cancelled too, and its undelivered tool calls earn nothing; so is one whose
    client's request ended while the end went out, even if the writes still succeeded (a
    closed connection takes them for a while).
  - **Nothing at all**, not even for the prompt, when no generated text reached the client:
    a cancel before the first relayed token, or a non-streamed answer whose write failed or
    whose client left before it was sent.
  - Without a tokenizer, or for a model counted by its nodes (`counted: "node"`), a cancelled
    answer's output is the node's count, at most one token per chunk written to the client.
- **No credit** for self-served answers (an account's own node), failed or blocked answers.
  They are metered in full (`tokens`) for the usage log and statistics.
- **No credit for answers that fail a check** (with `verify.mode` `enforce`; `docs/gateway/node-checks.md` "Answer
  checks and node signals"): an answer faster than any GPU writes, with reasoning past its budget,
  or with output past `max_tokens` earns nothing; the usage record keeps the failed rules (`checks`)
  and the credit it would have earned (`voided`). In the default mode, `observe`, the checks are
  recorded and counted and credit is unchanged.
- **No credit for test nodes.** The project's own test and development nodes earn nothing, whatever
  build they run (a node's reported version is not used: "dev" is also a volunteer's own build).
  The operator marks an account's node with `aisathome-gateway accounts node-test <node> on
  [--reason "<text>"]` (`off` clears it; `accounts nodes` lists the marks), kept with the node in
  the accounts file (`test`: when and why). Its answers are routed, metered and checked as any
  node's (answer checks, model check, replay checks), and recorded with no `credit` and with
  `test_node`, so nothing reaches the ledger, the leaderboard, the totals or the BOINC exports. Its row on the
  account page says "Test node: earns no credit". A marked node cannot be deleted (`node-revoke`,
  the account page) until the mark is cleared, so none of its answers still in flight is credited.
- **Ledger** per account, per node and per config-token operator (the maintainer's nodes,
  kept apart from accounts): today (UTC), total and BOINC's `expavg_credit`
  (`update_average` from `lib/util.cpp`, 7-day half-life; the first grant is spread over the
  time since the account or node was created, at least a day).
- **Daily cap for installed nodes.** The nodes of one account that connect to the gateway themselves
  (not BOINC pilots) are granted at most `max_node_credit_per_account_day` credit together per UTC
  day (default 1,800,000; `-1`: no cap; [gateway/config.md](gateway/config.md)); nodes of a config
  token are capped the same way per operator name. Credit above the cap is not granted: the usage
  record then has `metered_credit` (the formula) next to `credit` (what was granted; absent when
  nothing was), and the gateway logs it once a day per account. The count is the nodes' credit today
  in `credit.json`, so it survives a restart. It is apart from the pilots' cap per account and day
  (Pilots, below).
- **Corrections, not rewrites.** Credit granted or withheld by mistake (a counting bug) is
  corrected with a signed entry: `aisathome-gateway accounts credit-adjust <node> <credit>
  "<reason>"` writes a request to `credit-corrections.json` in the state dir; the gateway applies
  it once, within seconds or at its next start, to the node and its owner (account or operator),
  keeps it in `credit.json` (`corrections`) and lists it in `/v1/stats/credit` (`corrections`:
  time, credit, reason; never whose) and on the network page. It changes totals, not today's
  credit or the recent average, and never takes anyone below zero. `accounts credit-adjust`
  alone lists applied and pending corrections.
- **Usernames.** An account may set a username on its account page (3–32 letters, digits,
  spaces, `- _ . '`; unique ignoring case; no web addresses). Setting it is the consent to
  appear publicly; without one an account counts in totals only. `aisathome-gateway accounts
  username-clear <id>` removes an offensive one; `accounts list` shows them.
- **Public statistics** (no authentication): `GET /v1/stats/credit` (leaderboard: top 100
  named volunteers, anonymous and maintainer totals; rebuilt at most every minute), and
  `/stats/tables.xml`, `user.gz`, `host.gz`, `team.gz` in BOINC's `db_dump` format, named
  accounts only, rebuilt at most hourly, with an ETag (Gridcoin's scraper needs one). Node
  ids, labels, account ids and pseudonyms never appear; hosts have numeric ids. No CPIDs yet.
  Final BOINC pilot credit is included (Pilots, below).
  The reverse proxy must route `/stats/*` to the gateway (like `/account*` and `/v1/*`).

**Pilots** (connector pilots such as BOINC work units, `docs/gateway/connectors.md` "Connectors and pilots"):

- **Same formula, its own record first.** Each answer a pilot serves is metered exactly as above
  (counted by the gateway, or from the node's clamped counts for a model counted by its nodes, cache decided by it, nothing for self-served, failed, blocked or
  undelivered answers, nor in enforce mode for answers that fail a check) into **the pilot's record**
  in `state_dir/science.db`, never answer by answer into the ledger behind `/v1/stats/credit` and
  `/stats/`. The record keeps `metered_credit` (the formula) and `credit` (after the caps), with the
  requests, failed and self-served answers and tokens, over every run of the work unit.
- **Into the ledger once, when final** (`gateway/pilot_ledger.go`). Within a minute of a pilot's
  credit becoming final (below), the gateway adds that final credit, the number the connector is
  told, once to the ledger: to the account the pilot served (its linked account, or the unclaimed
  account its BOINC user's pilots made, which counts as anonymous) as credit granted then: it counts
  in the credit of the UTC day it became final (also when the pass that adds it runs just after
  midnight, unless the account's day has already moved on: then in the new day) and in the recent
  average from then on, as BOINC grants credit when it
  validates a result. The ledger (`credit.json`) records the pilot with the credit it adds and is
  saved; only then is the pilot's record marked (`ledger_at`), which takes it out of later passes.
  A crash before the save loses both and the next pass adds the pilot; one after it only marks it.
  The ledger (saved with `fsync` of the file and its directory; a failed sync is a failed save) remembers its pilots for 30 days, and at least back to the oldest
  copy of the science database in the state directory, so restoring that copy adds none twice; a
  copy kept elsewhere and older than that could. Withheld credit (final 0) adds nothing. A hold the pilot's record does not have yet (its write
  failed) is written to the record before that 0 is final, for the connector and the ledger alike,
  so neither changes once the hold is lifted; while that write fails, or while the gateway holds every
  node because its unrecorded holds overflowed, the credit is not final yet. A connector removed
  from the config waits the longest hold allowed (14 days) before its pilots go in. The
  leaderboard shows it within a minute or two, `/stats/` at its next hourly rebuild. The same consent applies as for nodes: on the leaderboard and in `/stats/` only with
  a username. The site counts the gateway's final number; BOINC grants it for a result that came
  back, and, with the bridge's `grant_unreported`, for one its host never reported (it timed out or
  the client detached) or reported as failed (the task crashed or was aborted after it served):
  `boinc/docs/bridge.md`, "The bridge". A task that served nothing, or whose credit the gateway
  withheld, gets nothing there, whatever its outcome.
- **BOINC hosts.** Each connector host (BOINC host id) an account's pilots ran on is one host of the
  account in the ledger (`pilot_hosts` in `credit.json`, keyed `<connector>:<host id>:<account>`)
  and in `host.gz`, with the ledger's own number like a node, never BOINC's host id.
  Two pilots on one BOINC host add up on that host; a host whose BOINC user is linked to another
  account later starts a new host there.
- **A claim moves it.** When a person claims a BOINC user whose unclaimed account has credit in the
  ledger, the entry merges into the person's (totals add up, today's credit on the same UTC day,
  recent averages decayed to the same time), and its hosts move with it.
- **Caps.** Per pilot `max_credit_per_pilot` (default 150,000) and per account and UTC day
  `max_credit_per_account_day` (default 1,800,000, over all its pilots), set per connector; `-1`
  turns one off. The defaults were sized for the base rates above (factor 1): about 1.3 times what
  a pilot busy for its whole 4 hours, and two such GPUs all day, earn at one early measurement on a
  3090. A network whose models have a factor above 1 sets its own in its connector config; the
  public network's BOINC connector uses 600,000 per pilot and 10,000,000 per account and day. A
  per-pilot cap above the BOINC validator's `--max_granted_credit` (the bridge's
  `max_granted_credit`; 150,000 in the example in [boinc/docs/validator.md](../boinc/docs/validator.md))
  needs that raised with it: the bridge keeps a result above its own cap pending and retries it,
  and grants only the cap to one that is still above it, failed or unreported on the last day of
  its retry window. The public network's bridge uses 600,000.
  When a cap first keeps credit from one of a pilot's answers, the gateway logs it once for that
  connection (`pilot credit capped`: the pilot, which cap, the cap and the credit dropped); the pilot's
  record keeps the whole of it (`metered` against `credit`).
- **Its tier's model.** An answer is priced by the model name its node announced, so a pilot must
  announce its tier's model (`alias` in `node/setup/tiers.json`; the connector tier's `node_tier`
  when it names another) and nothing else: a pilot of the
  `muse-small` tier announcing `muse-glimmer-1.5-30b-iq3` is refused at connect (`pilot refused:
  announced model is not its tier's` in the log). The pilot announces exactly that. A pilot of no tier,
  or of a tier `tiers.json` does not name, is not checked.
- **Final after a hold.** A pilot's credit becomes final a day after its last disconnect, once
  it has ended (`GET /v1/connectors/{id}/pilots/{pid}/credit` says `final` and `final_at`; the
  connector passes the final number on). Until then it can still be withheld. A connector's
  `credit_hold_minutes` changes the day ([gateway/connectors.md](gateway/connectors.md)); the project's own BOINC
  connector uses 6 hours. A shorter hold must stay long enough for a guard hold or a model check
  that lands after a pilot ends.
- **Withheld.** If a guard holds the pilot, its credit is withheld (`withheld: "guard: <rule>"`)
  and its final credit is 0. The gateway's model check withholds it the same way (`withheld: "model
  check"`) once its `withhold` switch is on (off: observe-only; [modelcheck.md](modelcheck.md)). Its
  probe prompts earn nothing. Such a hold also holds the BOINC host the pilot ran on for the
  connector's `hold_hours` (default 72): a pilot that BOINC sends that host meanwhile, and the
  host's other running pilots, are ended with their credit withheld (`withheld: "host held: <rule>"`;
  [gateway/connectors.md](gateway/connectors.md), "Held hosts").
- **Withheld is invalid in BOINC.** For withheld credit the bridge writes `withheld <reason>` into
  the credit file instead of a number, and the validator marks the result **invalid**, with nothing
  granted and no canonical result, instead of valid with 0 credit. An invalid result counts against
  the host in BOINC: it ends the host's run of valid results (`consecutive_valid`, which BOINC uses
  to call a host reliable) and takes back a job a day that valid results had added above the
  project's `daily_result_quota`, and the project's pages list it as invalid. (BOINC cuts a host's
  quota hard only for results that fail on the host; an invalid one counts less, so the gateway's
  hold on the host is what stops its next pilots.) A pilot that earned nothing without being withheld
  (idle) stays valid with 0. The cap per result (the bridge's `max_granted_credit`, above) and the grant-once claim apply as before
  ([boinc/docs/validator.md](../boinc/docs/validator.md), "The validator").
- **Idle earns nothing**: credit comes only from metered answers.
- **Replay checks** ([modelcheck.md](modelcheck.md), "Replay checks"). The checked node's original
  answer earns its credit as usual; withholding (off by default) withholds it with `withheld: "replay
  check"`. A science request is sent again to a quorum of other volunteers' nodes, and each replay earns its node credit exactly as an answer does: metered by the
  same code (the gateway's count of the replay's prompt, new and cached, and of the output that came,
  at the rates above; `cancelled` when the gateway stopped it, nothing when nothing came), voided by a
  failed answer check in enforce mode, and nothing for a node without an account or one of the
  requesting account (self-served). An account's node gets it in the ledger, a pilot in its record,
  with the caps above. It is charged to no one's budget, counts in no statistic, and its usage record
  has `replay_of`, the id of the request it replayed.

**The tokenizer file.** Qwen3.8's `tokenizer.json` (12.8 MB, not in the repo):

```bash
curl -fLo tokenizer.json \
  https://huggingface.co/Qwen/Qwen3.8-27B/resolve/1d4bf0f2ff6012fd82039f2fa52739d0dd7c60c0/tokenizer.json
sha256sum tokenizer.json   # 0997f410c57a1f4e53b09e4be8f4a172d90edd9564368fb0847030937229b9f3
```

Set `"tokenizer_file"` to its absolute path and `"tokenizer_sha256"` to that hash. It uses
about 30 MB of memory and counts roughly 2 million tokens a second. Only the Qwen3.5+
pre-tokenizer is supported (the gateway checks the regex when it loads the file). Like
llama.cpp, the gateway skips the file's NFC normalizer, so text that is not in NFC can count
a token or two differently than Hugging Face does. The tests check the tokenizer against
Hugging Face `tokenizers` (`scripts/tokenizer-fixture.py`) and the template against jinja2
(`scripts/template-fixture.py`); CI uses a cut-down copy of the file
(`gateway/testdata/qwen38-mini-tokenizer.json`), and `AISATHOME_TOKENIZER=/path/to/tokenizer.json
go test ./gateway/internal/tokenizer -run TestTokenizerFullFile` checks the full one.
