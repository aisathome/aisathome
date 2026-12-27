# Answer checks and node signals

Part of [Running a gateway](../gateway.md).

The gateway pays per token only for tokens it can show came from the model (node verification). Every answer that can earn credit (`ok`, `cancelled`, `preempted`),
from every node, pilots alike, is checked against three rules no honest node
breaks, all from what the gateway itself counted and timed (`gateway/verify.go`):

| Rule | Fails when | Why no honest node fails it |
|---|---|---|
| `speed` | output tokens > `speed_burst` + `speed_rate` × the answer's duration (from sending the request to the node to its end) | Set both from your own nodes' measured speeds per speculative-decoding setting, with a margin for faster cards and speculation (the burst covers short answers the gateway counts in one go). A node that pads without running the model sends thousands of tokens a second. The defaults are deliberately generous; keep the values you deploy private, since an exact ceiling tells a cheater how fast it may pad |
| `reasoning-budget` | reasoning tokens > the budget + the message forced at it (+ 32 tokens and 2% for counting the text again) | The budget is the request's `thinking_budget_tokens` (or `reasoning_budget_tokens`), else the nodes' default (`node_reasoning_budget`, the installer's 8,192, with its message). llama-server stops thinking there itself |
| `max-tokens` | output tokens > the request's `max_tokens` (+ 32 tokens and 2%) | llama-server never writes past it. Output past it already earned nothing; now the whole answer is in question |

Without `tokenizer_file`, and for a model counted by its nodes (`models`, `count: "node"`), only
`speed` runs, on the node's clamped count. A failed answer's usage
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

The operations page (`/account/ops`, Nodes and checks tab, card "Answer checks") shows per node since the gateway started:
answers, failed checks by rule, credit voided, answers at `max_tokens`, bad tool calls, discarded and
degenerate answers. `accounts node-checks [days] [node]` gives the same from the usage log over days
(default 7), with credit and output tok/s (median, 99th percentile, max), `COPIED/RUN` (the share of
the measured answer words that are copied from their prompt, summed over the node's answers, and the
longest copied stretch of any one answer) and the output length against other accounts (`OUT p50`,
`OUT VS OTHERS`). Every signal is in the answer's usage record when the answer ends, so a node's
numbers include it at once.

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
