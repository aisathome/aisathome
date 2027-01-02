# Model-check references

For the maintainer. Operators read "Model check" on the site page "Day to day"
(`site/src/content/docs/node/operate.mdx`).

`aisathome-node modelcheck` (package `node/modelcheck`) compares a node's greedy answers to 100
fixed prompts with a **reference**: the same prompts answered on a known llama.cpp build, model
file and GPU. It measures KL(reference || node) over the top-20 logprobs at each position and
counts confident flips. A reference is only as useful as its match to what nodes run, so each
release that changes llama.cpp or a model file records a new one.

## What is compared

- **Request:** `/v1/chat/completions`, one user message, temperature 0, `max_tokens` 32,
  `logprobs` with `top_logprobs` 20, `chat_template_kwargs.enable_thinking` false, no system
  prompt. The reference stores its request; a run uses the reference's. A reference for the
  gateway's check may instead carry a **request shape** (format 2, "Request shapes" below): the
  prompt then goes into a request of that shape.
- **Positions:** while both greedy answers agree, plus the first position where they differ (its
  distribution still follows the same prefix). Tokens are keyed by their bytes. When one answer
  ends where the other goes on, they part there: a node that stops early is judged by the
  reference's margin at that position; one that goes on past the reference's end differs, but
  not confidently.
- **Validity:** a reference or run whose prompts have no answer, or whose logprobs are not
  log-probabilities (missing, null, above 0, or summing to more than 1), cannot be checked
  (exit 2) rather than passing.
- **KL per position:** over the union of both top-20 lists. A token missing from one list gets
  min(that list's smallest probability, its tail mass / (missing + 1)); the rest of the tail is
  one "other" bucket. Duplicate entries with the same bytes are merged.
- **Check statistic:** KL summed over the aligned positions of 4 consecutive prompts (in the
  reference's order; a remainder joins the last group), divided by their number. The largest
  group counts.
- **Confident flip:** the answers differ at a position where the reference's top-1 led its
  top-2 by more than 0.5 nats.
- **Verdict:** pass when the largest group is at most `max_check_kl` (0.0085) and there are at
  most 2 confident flips; fail otherwise; "could not check" (exit 2) when prompts got no answer,
  the request settings differ, or fewer than 4 prompts were compared.

The limits (`modelcheck.DefaultThresholds`) come from our measurements of honest nodes (RTX 30,
40 and 50 cards, several llama.cpp builds, with and without speculative decoding) against the
big tier's reference: 0.0085 is twice the 99.9th percentile of their 4-prompt checks. Change
them only with new measurements, in the same commit as the docs and the site page. A different
quant of the same model fails most checks; close quants are not reliably told apart, which is
why a tier never mixes model files.

The prompt set (`node/modelcheck/prompts.json`) is public. It checks an operator's own setup and
the release; it must never be the prompt set of a check the network runs on nodes. The gateway's
check (below) uses a secret set.

## The gateway's check (`model_check`)

The gateway checks every node and pilot itself (`gateway/modelcheck.go`): it sends
**secret** probe prompts at random times and compares the answers with a reference by the method
above (KL per group of 4 prompts, confident flips, the same limits).

- **What a node sees.** A `request` like any other: a fresh request id, streamed, nothing in the
  protocol that marks it. With a reference in a request shape ("Request shapes" below), it is the
  request the shape was taken from (a science request: its tools, system prompt, sampling,
  `max_tokens` and template switches), with the secret prompt as its last user message and the top
  20 probabilities asked for with `n_probs`. With a format-1 reference, it is the gateway's default
  `max_tokens`, one user message, temperature 0, `logprobs` with `top_logprobs` 20,
  `enable_thinking` false, no tools. The answer runs to its end or to a bound drawn at random
  between 2,048 and 4,096 tokens, where it is stopped; its first positions are compared (as many as
  the reference has, plus one to see whether it went on). A share of the streamed requests of the
  probes' kind (with the shape's tools, or without tools for a format-1 reference; `cover_share`,
  default 0.2) to nodes that have passed a check (so their engine is known to answer with
  probabilities) asks for the same probabilities, which the gateway removes before the client sees
  them. Asking for them marks a probe less, but still marks it unless `cover_share` is 1: a node
  that serves every request asking for probabilities with the right model and the rest with another
  passes every probe. On a rented RTX 4090 (2026-11-20,
  b12342, UD-IQ4_XS) the probe's shape gave exactly the reference's numbers: 20 of 20 public
  prompts the same 32 tokens streamed with `max_tokens` 16384 as non-streamed with 32, largest
  logprob difference 0; the full public set on that card against the published b12342 reference
  (recorded on another 4090): KL 0.0000, no flip. `node/modelcheck/testdata/stream-b12342-rtx4090.sse`
  is that card's stream of the first prompt, which the parser's test reads.
- **When.** Per node, one prompt at a time, exponential waits: a mean of `recheck_seconds` (300)
  until its first check of 4 prompts is complete and after a failed check, `interval_seconds`
  (1800, a check about every 2 hours) otherwise. A probe takes only a free slot that no request
  waiting for this node could use (a request for another model, or one the node may not serve, does
  not hold it back), and any request that then waits for the node (a person's or science) stops it.
  A node gets no prompt twice until it has had the whole pool; among those it has not had, the
  ones sent least often over all nodes come first.
- **Pilots.** A pilot lives one work unit, often shorter than a check's 4 prompts at those waits, and
  on a busy gateway its slot is never free. So a pilot is checked per BOINC host: a pilot bound to a
  host (its connector's host id, from its bind) shares one record with the host's other pilots
  (`host:<connector>/<host>` in the results), which continue the host's unfinished check, keep its
  schedule and inherit its window and result; what a host's pilot left waits a day for the next.
  A pilot's prompt that is due but finds no slot it may take (its slots busy, or a request waiting
  that could use it) *stays* once the pilot has finished a number of requests drawn at random from 0
  to 4 since, or once it has waited 30 minutes: it takes the next slot one of the pilot's requests
  frees, and a request that waits meanwhile waits for it, as for the capacity probe (a person's
  request still stops it, and a slot freed for a person stays theirs), for at most 240 seconds:
  stopped then, it is judged on what came if that covers the reference, else it has no answer. Until
  then it takes only a free slot, as above. A host has one prompt in flight at a time, so a host
  never has more than one that stays; the count is one pilot's, and passes to another of the host's
  pilots when that one leaves or after the 30 minutes. A paused pilot gets none. When a prompt is due for the host as a pilot connects (the
  host's first, one that fell due while the host had no pilot, or the first after a restart), the
  same draw decides: at 0 it takes the pilot's first slot once the pilot is routable, so a pilot's
  first request is a probe one time in 5; otherwise it waits its count as above. A prompt the
  scheduler found no slot for stays due for the host's next pilot; an idle pilot gets none. A pilot
  whose prompt is not due then gets its first at the first free slot while its record has no check,
  and the others at their times. A host's pilot serving another model (another tier) starts the window afresh.
  Nodes that are no pilot, and pilots without a host, keep a record of their own. The pilots' holds
  are their host's: a host's record held for one of its pilots stays held while the host is held,
  and starts afresh when that hold is over.
- **Pilots without work.** A pilot (a BOINC task, say) leaves after 30 minutes without a request
  and cannot tell a probe from one, so probes alone would keep it on a volunteer's GPU with no
  work and no credit. The gateway therefore sends a pilot no probe once it has had no request but
  probes for `pilot_idle_seconds` (600): none in flight, and the last one ended (or, before any,
  it first connected) that long ago, by the gateway's own record of what it relayed, kept per
  pilot across a lost link (a reconnect opens no new window; forgotten a day after its last
  request). Its next prompt is
  drawn afresh at the time one falls due, so probes resume at a random time once requests come
  again, never at a set delay after the first. A pilot needs no passed check before it gets
  requests, so a new pilot is probed only in its first `pilot_idle_seconds` until work comes. It
  leaves at most `pilot_idle_seconds` (plus one probe's answer) later than 30 minutes after its last
  request; a pilot serving work is probed as any node, and nodes that are no pilot are not affected.
  The cost: the first request after such a spell is never a probe, so a modified pilot could answer
  that one from another model, which the replay checks are there to catch ("Replay checks" below).
- **Result.** Each check is pass or fail; an answer without logprobs (a proxy, or an engine that
  is not llama-server) or an error in answer to a probe fails it. A probe that is stopped (it left, stalled,
  a request took the slot, or its deadline passed) is judged on what came when that covers the
  reference, and otherwise counts as "no answer", not as a failed check; the gateway logs each
  no-answer with its reason. A no-answer is the **node's doing** when it `stalled` (no chunk within
  the stall timeout), the `node left` (its connection closed, also when its own new connection
  replaced it), the request could not be sent to it (`send: ...`), it sent a frame that does not
  decode (`given up: frame`), or the probe ran `past its deadline`; it is the **gateway's** when `a
  waiting request wants the slot`, `a person's request took the slot`, the `gateway stopping`, the
  `pilot ended at its deadline` (the gateway closes a pilot when its credential ends), or the
  gateway's queues were full (`given up: ...` with another budget), and any reason not in the first
  list counts as the gateway's. A node's result is
  judged on its last 25 checks: **fail** with
  two failed checks, or more than 2 confident flips over them (the published 100-prompt limit);
  **suspect** with one (its re-check comes within minutes); **pass** otherwise; **unknown**
  before its first check. It is **fail** as well ("no answers") when none of its last 25 attempts (its
  checks and its no-answers by the node, by time) is a passed check and at least `no_answer_fail`
  (default 3) of them are no-answers by the node: a node that recognises probes and stalls or leaves on
  each would otherwise stay unknown for ever. A record with a passed check among those attempts is
  never failed this way, and the gateway's no-answers never count. Such a fail is held like any other
  when `withhold` is on (below), and a pilot's no-answers go to its host's record, as its checks do.
  Results are on `/account/ops` (admins) and `aisathome-gateway accounts
  model-check [node]`, with all no-answers and those by the node in the window beside them, saved in
  `state_dir/model-check.json` (prompt ids, never their text; a node
  not seen for 30 days is dropped). Probes earn no credit and are in no usage record, budget or
  statistic.
- **Observe-only, then withholding.** `withhold` is off. When it is on, a node whose result is
  fail is held like a guard hit (rule `model-check`; a pilot's credit is withheld), and
  `accounts node-clear` lets it serve again with a fresh window. For a pilot the hold reaches BOINC
  and outlasts the work unit: the BOINC host it ran on is held for the connector's `hold_hours`
  (default 72; with `hold_users`, its BOINC user too), so a pilot BOINC sends that host meanwhile is
  ended at its bind and serves nothing, and its other running pilots end (docs/gateway/connectors.md, "Held
  hosts"); once the withheld credit is final, the bridge writes "withheld" for the validator, which
  marks the BOINC result invalid rather than valid with 0 credit, so BOINC counts it against the
  host (docs/credit.md). `node-clear` of the pilot lifts the host's hold too. It takes effect only once the
  check has observed for 3 days (`observing_since` in the results file survives restarts; after
  more than a day without the check running, observing starts again; with `withhold` on, a results
  file that cannot be read stops the gateway at start rather than observing again unseen: repair
  it, or delete it to observe for 3 days again), so
  the limits are first seen to hold on our own honest nodes, which it checks as any other
  (`include_trusted`, which once opted them in, is ignored since 2026-11-20). Turn it on only
  after a clean observe-only period on 3090, 4090 and 5090 nodes.
- **Admission of nodes without an account** (`gateway/anon.go`). For them the check is a gate, whatever
  `withhold` says: probes only (every `admit_seconds`, default 20, on average) until 3 checks passed,
  then science; one failed check before that holds the node, and a fail result after it does too.
  Their admission probes come from a separate **admission set** (`admit_references`, one per model),
  never from the secret set: anyone can register and read what an unadmitted node is sent, so those
  prompts are as good as public and the set is rotated (record a new pool, replace the file and its
  pin). Recording one is cheap: 100 prompts of 32 tokens take a few minutes. Once admitted, a node gets
  the secret set at random like any node. A node without an account whose model has no admission set is
  never admitted. The gateway logs a warning when an admission set shares prompts with the ongoing set
  (only a test setup, such as staging's public references, should).

Config (`model_check` in the gateway config; the reference files are secrets, kept with the
gateway's secrets and pinned):

```json
"model_check": {
  "enabled": true,
  "references": [{"model": "qwen3.8-27b", "file": "/etc/aisathome/gateway/modelcheck-iq4xs.json.gz", "sha256": "<64 hex>"},
                 {"model": "qwen3.8-27b", "file": "/etc/aisathome/gateway/modelcheck-iq4xs-shaped.json.gz", "sha256": "<64 hex>", "project": "prove2me"}],
  "admit_references": [{"model": "qwen3.8-27b", "file": "/etc/aisathome/gateway/modelcheck-admit-iq4xs.json.gz", "sha256": "<64 hex>"}],
  "interval_seconds": 1800, "recheck_seconds": 300, "admit_seconds": 20, "pilot_idle_seconds": 600,
  "withhold": false, "cover_share": 0.2,
  "capacity": {"enabled": true, "fill": 0.9, "answer_tokens": 32, "deadline_seconds": 240, "min_prefill_tps": 200, "withhold": false}
}
```

`capacity` is the capacity probe ("Capacity probe" below); without it, or with `enabled` false, there is none.

`project` only for a reference in a request shape (the project it was taken from); such a reference
comes in addition to the model's format-1 one, never instead. One format-1 reference per model name
nodes announce (the big tier's `qwen3.8-27b`; the standard tier's
`qwen3.8-27b-q3` needs its own). The gateway refuses to start with a missing file, a wrong pin, a
reference recorded with thinking or other logprobs, or a pool under 16 prompts.

**Recording the secret reference.** Generate a few hundred fresh prompts (real-user-shaped requests
from many templates with random content, each asking for several sentences so the greedy answer
runs past 32 tokens) into a JSON list of `{"id", "text"}`. Take the request shape of the traffic the
nodes serve ("Request shapes" below), then, on a maintainer's own card of the reference class with
the release's engine, exactly as for a published reference:

```bash
aisathome-node modelcheck record -prompts pool.json -out modelcheck-iq4xs.json.gz \
  -name qwen3.8-27b-iq4xs-b12774-rtx4090-secret -note "Gateway model check, secret pool."
aisathome-node modelcheck record -prompts pool-shaped.json -shape shape.json -out modelcheck-iq4xs-shaped.json.gz \
  -name qwen3.8-27b-iq4xs-b12774-rtx4090-secret-shaped -note "Gateway model check, secret pool, request shape."
```

The first is the format-1 set every node may get; the second, in the shape, goes to the nodes the
shape's project uses. Two pools keep a prompt from being seen in both kinds of request.

In a shape whose requests think (science's do), the compared positions are the start of the
thinking, and the prompts need no longer answers. Without `-shape` the reference is format 1 and its
probes have the old, fixed request.

The file is written readable by its owner only (0600); a pool has at most 2,000 prompts. Never
record it on a rented machine (its host can read the disk) or commit the pool, its generator or
the reference to any repository. Re-record at every release that changes llama.cpp
or a tier's model file, as for the published references, and replace the pool when it may have
leaked or nodes have seen most of it (each node sees a check about every 2 hours: a pool of 700
prompts lasts a node about two weeks before it repeats).

**What it catches and what not.** It catches a wrong model file (another quant: Q3 and below fail
clearly; neighbouring 4-bit files often pass), another model, and a proxy without logprobs. It is
not built to catch a node agent modified to recognise probes and route them to the real model. With
a format-1 reference that is easy: a probe is greedy, asks for top-20 logprobs and has no tools,
which science never does, so on a science-only pilot every request without tools is a probe. A
reference in a request shape removes the request's fields as a sign (see "Request shapes" for what
remains). The check proves that the right model was reachable when probed, not that it wrote the
other answers: that is the job of the replay checks ("Replay checks" below).

### Capacity probe (`model_check.capacity`)

The probes above compare the first positions of short answers, and close quants pass them. A smaller
model file on a card under the tier's size has a second limit: the card holds the file only with a cut
context. The capacity probe makes each node show, once, that its engine takes a prompt of its tier's full
context and reads across it.

- **The request.** One `request` like any other (a fresh id, streamed, nothing in the protocol marks it):
  one user message, temperature 0, `enable_thinking` false, no tools, `max_tokens` `answer_tokens` (32).
  The message is notes of random sentences of common English words, drawn afresh for every probe from the
  system's random source, up to `fill` (0.9) of the context. Among them stand five to nine labelled
  values, each a code of 8 random characters (upper or lower case, its halves joined by a dash, a space or
  nothing) under a label of its own ("the harbour locker number", "batch id 42", ...), in a sentence drawn
  from many templates. The last sentence, from several templates too, names one label and asks for its
  value. That value, the code, stands at a random place between 5% and 25% of the notes; all but two of
  the others stand in that band as well, so its place does not single it out, and two anywhere. No fixed text marks the code: finding it takes
  the question's label matched to the sentence that gives it, so it cannot be read out with a pattern.
  Nothing in the prompt comes from a file or a set, so it cannot be cached, precomputed or looked up.
  Early, so that an engine that keeps only the end of a prompt too long for it loses the code; not at the
  very start, which a cut that keeps both ends would keep.
- **The size.** The context is the tier's whose `alias` is the model's name (`node/setup/tiers.json`:
  `qwen3.8-27b-q3` 81,920, `qwen3.8-27b` 196,608), or the entry for the model in `models` (0: not
  probed). Nothing the node announces but its model's name chooses it: the context it announces is
  recorded (`node_ctx`) and never used. The prompt is counted with the gateway's tokenizer
  (`tokenizer_file`), chat template included, to `fill` times the context and never more than the context
  less `answer_tokens` and 64. Without a tokenizer it is sized at 3.5 characters a token, which errs
  towards a smaller prompt, and the record says `counted` false.
- **When.** At a node's connection: just after it is registered and, for a pilot, before it is routable,
  the probe takes the node's first slot, so it is a pilot's first request. Once per key: a node's id and
  model; for a pilot its connector host (the BOINC host from its bind), its agent version (from its hello,
  the gateway's stand-in for the BOINC app version, which it does not know; empty for an agent that sends
  none) and model, so a host's later pilots are not probed again until its agent or model changes. A key
  is probed at each connection until a probe passes or two were judged; a probe without an answer (the
  node left or paused, a person's request took the slot) is tried at the next connection, at most 10
  times. One probe per key at a time. The ordinary probes above wait for a free slot that no request
  waiting for the node could use, which a pilot in its short life rarely has; this one does not, nor a
  pilot's ordinary probe that stays ("Pilots" above). With one slot, the capacity probe takes it
  and the ordinary probe waits for a free one.
- **Waiting requests.** A request that waits for the node does not stop the probe: it waits for it, at
  most `deadline_seconds` (240), so a science project's `queue_timeout_seconds` must be longer (a node
  that does not end the stopped probe keeps its slot up to `cancel_ack_timeout_seconds` more). A person's
  request still stops it (preemption, as for science). It runs in a pilot's first minutes, while the
  pilot's own idle clock counts it as work, so the pilot-idle rule above is not touched.
- **Judging.** **pass**: the engine took the prompt and the answer gives the code back (letters and
  digits, case ignored). **fail**: the engine refused the prompt for its length (`context_length_exceeded`),
  answered with another error, or the answer lacks the code or gives another label's code (beside it
  too, so that an answer listing every code fails). **slow**: no text within `deadline_seconds`,
  or the node's engine timed out before its first token: neither a pass nor a fail. Each judged probe
  records the prompt's tokens (the gateway's count), the node's own count (from its `done`), where the
  code stood, and the prefill: the gateway's time from sending to the first text (network and node agent
  included) and the prompt tokens a second over it. An answered probe below `min_prefill_tps` (200; 0:
  off) is marked `slow_mark`; the mark changes no verdict. A key's result is pass if a probe passed, else
  the latest verdict, and open until it is decided.
- **Time to a verdict.** Within `deadline_seconds` of the probe's start, which is the node's connection: a
  pilot's verdict comes while it runs, well inside its connector's credit hold.
- **Results.** In `state_dir/model-check.json`: `capacity`, the records by key (`host`, `agent`,
  `model`, `ctx`, `node_ctx`, `attempts` with `verdict`, `reason`, `prompt_tokens`, `counted`,
  `node_prompt_tokens`, `needle_depth`, `prefill_ms`, `prefill_tps`, `slow_mark`; `dropped`,
  `last_drop`), and each node's record names its key (`capacity`). They are on the "Capacity probe" card
  of `/account/ops` and in `aisathome-gateway accounts model-check [node]`. A key not seen for 30 days is
  dropped, and probed again when it comes back. No prompt or answer text is kept.
- **Observe-only.** `withhold` (under `capacity`) is off. With it on, and `model_check.withhold` in
  effect, a key's final fail (two judged fails) holds the node as a failed model check does (rule
  `model-check`; a pilot's credit withheld, its BOINC host held). A key that failed while the probe only
  observed holds the next of its nodes that connects once withholding is in effect. `accounts node-clear`
  of the node a key's fail held lets the key be probed afresh at the next connection of any of its nodes
  (a host's next pilot). **slow** never counts, not even beside a fail. Credit is never touched otherwise.
- **Cost.** One cold prefill of `fill` times the tier's context per key, about 74,000 tokens on the
  standard tier and 177,000 on the big one, on the node's GPU, without credit: about one to four minutes
  at the prefill speeds of 16 and 24 GB cards, once per node and model, or per BOINC host, agent version
  and model. The first science request a pilot gets waits that long. The request is about 0.4 MB (standard)
  to 1 MB (big) on the node's connection.
- **What it catches and what not.** It catches stock software on a card that cannot hold the tier: an
  engine started with a smaller context refuses the prompt or cuts it and loses the code, and one that
  keeps part of its cache in system memory shows in the prefill. It is not built against a node agent
  modified to recognise it, and it is easy to recognise: the first request on a new key, one long user
  message with no system prompt or tools, ending in a question about a code. Such an agent can send it to
  the right model on other hardware, or find the code with a pattern. From the timing alone a pilot can
  infer that its first request on a new BOINC host, or after an agent update, may be the probe, and that
  later pilots of that host get none: a host that passed once with the right setup is not probed again
  when it changes card or file. The ordinary probes and the replay checks are what look at the work after.
- **Calibrate first.** Before `withhold`, read the results of honest nodes: the share of passes per tier,
  the prefill speeds, and whether honest 24 GB cards answer the big tier within the deadline (the node
  agent stops a request after 300 seconds without a first token). If they come back slow, lower `fill`
  or raise `deadline_seconds` (at most 600, and below `first_chunk_timeout_seconds`).

### Request shapes (format 2)

A reference may carry a **request shape**: every field of a request a node sees but the prompt (its
system prompt and other messages before the prompt, tools, `tool_choice`, sampling, `max_tokens`,
`reasoning_effort`, `chat_template_kwargs`), taken from a real request of the traffic the nodes
serve. Each probe is then that request with the secret prompt as its last user message. The
gateway adds `model`, `stream` and `stream_options` as it does to every request, and its default
`max_tokens` when the shape has none. A test (`e2e/modelcheck_shape_test.go`) checks that a probe
and the science request its shape came from are the same request in every field a node sees but the
prompt text.

- **Recording.** `modelcheck record -shape` sends each prompt in the shape, streamed as the probe is
  (a stream cut before its end records nothing), with `max_tokens` 32 or the shape's own when lower,
  but greedy: the shape's sampling (temperature, top-p, top-k, min-p, penalties, seed) is left out
  and the temperature is 0. llama-server reports each position's top probabilities from the model's
  logits before sampling, so a probe that samples gets numbers comparable with the greedy
  recording; it only leaves the greedy answer sooner. The thinking switch, `reasoning_effort`, the
  tools and the system prompt change the prompt the model reads, so they stay in the recording as
  in the probe.
- **Probabilities.** llama-server refuses `logprobs` on a streamed request with tools ("logprobs is
  not supported with tools + stream", b12342 and b12774), so a shaped probe asks with `n_probs` (20),
  llama-server's own field, which puts the same entries in the same place of each chunk. The cover
  share then goes on requests of the shape's kind (with tools, if it has them) and adds `n_probs`.
- **Sampled probes.** A probe whose shape samples (a temperature above 0, or none, which leaves the
  engine's default) is compared up to the first position where its answer leaves the reference's,
  as before. A difference there counts as a confident flip only when the reference gave the node's
  token less than 0.1% (or, for an answer that stopped, left the end less than that), instead of the
  greedy margin of 0.5 nats. The KL statistic is the same (per position, averaged over a group).
  These limits have not been measured on honest nodes in a sampled shape yet: before `withhold` or
  a shaped admission set relies on them, run `aisathome-node modelcheck -ref <the shaped reference>`
  (it samples as the probes do) on the recording card and on other honest cards, and watch the
  observe-only results of our own nodes.
- **When the traffic changes.** A shape is a snapshot. When opencode, a project's prompt or its
  sampling changes, probes stand out again. The gateway counts the requests of the shape's kind to
  checked nodes and, once a day, logs a warning ("no request of the last day had the probes'
  request shape") when 20 or more came and none had the shape's fields (all but the messages, and
  the check's own). Then take a new shape and record the reference again.
- **Taking a shape.** `aisathome-node modelcheck shape -listen 127.0.0.1:8999 -out shape.json` waits
  for one chat request (answered with an error) and writes its shape. Point a project's agent at
  `http://127.0.0.1:8999/v1` for one step, with the configuration and opencode release the runners
  use. Or pass a request body as a node got it with `-from body.json`. Either way only the leading
  system messages are kept, not the task or the conversation. The shape holds the project's system
  prompt: it is written readable by its owner only, and a reference recorded with it too; keep both
  with the gateway's secrets.
- **Where shaped probes go.** A probe in a shape carries a project's system prompt and tools, so the
  reference's config entry names that project (`"project"`; the gateway refuses a shaped reference
  without one), and its probes go only to nodes a request of that project could reach: the
  project's `agent_ok`, account probation (or `pilot_probation_ok` for pilots), `min_node_ctx`, the
  emergency own-only switch. Every other node serving the model (an account's node in probation
  serving chat, say) gets probes from the model's format-1 ongoing reference, as before, and its
  cover follows that kind. A model with a shaped reference therefore needs a format-1 one beside it:
  the gateway refuses to start without, so that no node goes unchecked.
- **What a shape may hold.** The gateway refuses to start with a shape that holds what it keeps from
  nodes: a field, message field or template switch a node never sees, a credential its redaction
  would replace, or personal data. A shape taken with `-listen` comes from the client's request,
  before those filters: check the gateway's log when it starts with a new one.
- **Admission sets** take no shape (the gateway refuses one): a node without an account gets nothing
  but probes until it is admitted, so its probes have nothing to stand apart from. Keep them format
  1, under the measured greedy limits. The ongoing (secret) set is the one to record in the shape of
  the traffic.
- **What remains.** A shape removes the request's fields as a sign. It does not remove:
  - the prompt's content and the conversation's depth: a probe is a first turn (system prompt and
    one user message) whose user message is not a task the node has seen, while most science
    requests continue a conversation the node holds in its cache;
  - the shape's dynamic parts (a date or a working directory in an agent's system prompt) once they
    move on, until the shape is taken again;
  - the request for probabilities, unless `cover_share` is 1 (each covered request costs the node
    some throughput and the gateway some bandwidth);
  - timing: the probes' arrival is random and they take only a free slot, but a node that sees a
    request when no runner of a project it serves is active can guess; and a pilot's first request is
    a probe whenever one is due for its host (always before the host's first check is complete);
  - public statistics: task pages count a project's requests in flight; probes are in no statistic,
    so a node that watches them while it serves can correlate.

  Neither the X-Aisathome-Task header nor the key or account of a request reaches a node, and the
  operator's page shows a probe with tools as the node's last science request, so those are no
  sign.


## Replay checks (`model_check.replay`)

The probes show that the right model was reachable when probed, not that it wrote the other answers.
A replay check takes a science request a node really served and sends it again to other volunteers'
nodes serving the same model, then compares the answers (`gateway/replay.go`).

- **What is replayed.** Only science requests (a project's key), and only those that already asked for
  the top 20 probabilities as cover, so the gateway has the node's own probabilities for the first
  positions of its real answer. That cover is the probes' (`cover_share`), or, with the replay checks
  on, a share of science requests of their own (`replay.cover_share`, default the model check's
  `cover_share`) to nodes that have passed a model check. Raise it for science (up to 1) so that enough
  requests qualify. People's chat, agent and API requests are **never** replayed: their prompts must not
  reach a second machine. The checked node gets **no extra request**, and its credit is as for any
  answer: a replay changes it only through `withhold` (below).
- **What is kept, and for how long.** The request as the node got it, after the gateway's filters, with
  the answer's first 33 positions. It is kept in memory only: at most 4 per node and 64 MiB in all
  (requests and positions together), for at most 10 minutes. It is never written to disk or logged. A prompt over `max_context_tokens` (default
  32,768; the gateway's own count, else the body's size over 3) is not kept. An answer that asked for
  probabilities and gave none it can use is counted and not judged; the probes judge answers without
  probabilities: one answer without them is counted, and every third of a node's is filed as a failed
  replay, since an honest engine gives them whenever asked. A request that ends with an assistant
  message the engine continues is not kept.
- **The positions are the answer the client got.** Before a request is kept, the tokens of its
  positions, joined in order (a character may span tokens), must spell the text the node streamed to the
  client (its content and reasoning; white space and the thinking tags aside, which a reasoning parser
  trims), and account for all of it up to where the comparison stops: the end of the window of 33
  positions, or else the answer's end or its first tool call. A node that sends the
  probabilities of one answer and the text of another fails there, as a failed replay, without a
  reference. Positions after the answer's first tool call are not compared, since the engine streams a
  tool call as parsed arguments rather than as its tokens, and neither are the few positions just
  before it that the engine's parser holds back. An answer that begins with a tool call is counted and
  not judged.
- **How often.** Each node falls due at random (exponential) intervals. The mean rate is
  `checks_per_node_hour` (default 2), weighted by risk:
  - times 3 in a node's first 6 hours;
  - times 3 when its replay or model-check result is suspect or fail;
  - half after 100 clean replays;
  - never more than 60 an hour.

  A pilot is a new node every work unit, so a pilot is weighted by its BOINC host's record (connector
  and host id, from the bind; `hosts` in the results file) instead of its own. It counts as new only
  while the host is, and as clean after 100 replays of the host's pilots. It counts as failed while
  any pilot of the host had a suspect or failing result (replay or model check) in the last 30 days,
  so a host whose pilot failed stays at times 3 across its pilots.

  A due replay takes one of the node's kept requests at random.
- **The reference.** A quorum: `quorum_k` other volunteers' nodes, paid credit for each replay as for
  an answer ("A quorum of volunteers' nodes" below). The emergency own-only switch stops replays as it
  stops science on strangers' nodes, checked for each replay as its slot is taken. A reference must
  serve the same model name, which means the same tier: a reference never crosses tiers, and a model
  without enough references is never replayed. A replay takes a free slot that no waiting request
  could use, and then yields to any request that waits for it. When too few references are free (on a
  busy network, the usual case), the rest wait for the next slot their node frees, ahead of the requests
  waiting for a node, 5 minutes at most, and keep that slot when a request then waits (a person's
  request still takes it), as a model-check probe that stays does. One check waits on a node at a time.
  A reference that gets no slot in time counts as unanswered. Each replay has a 2-minute deadline, and
  a kept request is dropped when not even enough nodes of the model are there within 10 minutes.
  The replay is the kept request, greedy (temperature 0, no other sampler settings), with `max_tokens`
  32 and `n_probs` 20, streamed. Its repetition, presence and frequency penalties stay as the request had
  them, since they change which token wins even when greedy. The conversation, tools, system prompt and
  template switches are as the node got them.
- **Comparison.** The answers are compared as a probe is ("What is compared", "Sampled probes"), up to
  their first difference, over the positions both can speak for:
  - 32 when the reference was cut at its `max_tokens`;
  - its length plus one when the reference ended by itself;
  - only as far as the node's answer goes when that answer was cut by its own `max_tokens` or by a length
    limit (`finish_reason` `length`), or stopped at a tool call.

  A difference is a confident flip by the sampled rule (the reference gave the node's token less than
  0.1%) when the request sampled, by the greedy margin when it did not.
- **Verdict.** Replays are judged in groups of 4, as probes are: the KL statistic of a group against
  `replay.max_check_kl` (default the model check's 0.0085), confident flips against 2. A window of 25
  groups gives pass, suspect or fail with the model check's rules. When `max_check_kl` changes, the
  window's groups are judged again by the new limit at the next start; a group that failed for answers
  whose positions did not spell their text stays failed.
- **Results.** Saved in `state_dir/replay-check.json`: request ids and numbers, never text. A node not
  seen for 30 days is dropped. They show on the "Replay checks" card of `/account/ops` and in
  `aisathome-gateway accounts replay-check [node]`. Per model, both show the cost and what the replays
  find:
  - requests kept, and those not kept (over the context cap, memory full, no usable probabilities);
  - replays sent, compared, unanswered (a reference that did not answer, or got no slot in time), and
    kept requests dropped unreplayed;
  - positions compared and the per-replay KL (median, 90%, 99%, largest);
  - flips and failed groups;
  - the time reference nodes spent, and the credit their replays earned (before a pilot's caps).
- **Observe-only, then withholding.** `replay.withhold` is off. When it is on, and once the replay
  checks have observed for 3 days, a node whose replay result is fail is held as a model-check failure
  is (rule `replay-check`; a pilot's credit is withheld with `withheld: "replay check"`). `accounts
  node-clear` lets it serve again with a fresh window.
- **Calibrate first.** The KL limit is the model check's, which was measured on short public prompts.
  Real science requests have long contexts and may differ more between cards and builds. Leave
  `withhold` off until the observe-only numbers of honest nodes (our own, and nodes that pass) show
  where `max_check_kl` belongs, then set it from them.
- **Cost.** Each replay is one prefill of the whole request (up to `max_context_tokens`) plus 32 tokens
  on a reference node, in its free time; a quorum takes `quorum_k` of them. The total is about the
  number of nodes times the rate times `quorum_k` prefills. The reference time and the credit on the
  card are what it costs.
- **What it catches and what not.** It catches a node that passes the probes but serves real science
  from another model or file. It sees only requests that asked for probabilities: a node modified to
  serve every request that asks for them with the right model passes, unless `replay.cover_share` is 1
  for science (at a cost in throughput and bandwidth). It compares only the first 32 tokens.

```json
"model_check": {
  "enabled": true, "references": [...],
  "replay": {
    "enabled": true, "source": "quorum", "quorum_k": 2,
    "checks_per_node_hour": 2, "cover_share": 0.5, "max_context_tokens": 32768,
    "withhold": false
  }
}
```

`source` is `quorum`, the default and the only source, for all models or per model in `models`. The
removed trusted-node source (`"source": "trusted"`, also per model, `trusted_nodes` and
`trusted_accounts`) is accepted and ignored, named once in the log like the other fields removed with
trusted nodes. While `"source": "trusted"` is set, the replay checks stay off with a warning: they
move to volunteers' nodes only when the operator sets the source to `quorum`.

### A quorum of volunteers' nodes (`quorum`)

The reference is a **quorum** of other nodes: `"source": "quorum"`, with `quorum_k` replays
(2 to 6, default 2: three opinions with the served answer). Selection and judgement are in
`gateway/replay_source.go`, the credit in `gateway/replay.go`.

- **Selection.** `quorum_k` nodes chosen at random among those serving the same model, each of another
  account (or config-token operator), connector user (a pilot's BOINC user) and network (IPv4 /24,
  IPv6 /48) than the checked node and each other, and only a node the replayed request itself could
  have gone to (its route: a node without an account only once admitted, a node in probation only as
  the project allows for requests with tools, the operator's and the requester's limits), checked again
  as each replay goes out, and again when a waiting reference gets its slot. Each replay takes a slot
  as above; the `quorum_k` replays go out together, each when its slot comes.
- **Judgement.** Every answer is compared with every other: the served answer by the sampled rule, two
  replays (both greedy) by the margin rule, both ways, since the KL and the margin are directional and
  the order the references were drawn in must not matter. A pair agrees with no confident flip and a
  mean KL within `max_check_kl`. The largest set of answers that all agree decides when it is a strict majority: its
  members pass, and a node whose answer disagrees with every member is flagged. The replaying nodes are
  checked too. With no majority there is no verdict.
- **Credit.** Volunteers are paid for check work. A replay to a volunteer's node is metered and granted
  as any answer it serves, through the same code (docs/credit.md, "Replay checks"): the gateway's own
  count of the replay's prompt (new and cached, by the gateway's cache decision) and of the output it
  received, at the same rates; the answer checks, with `verify.mode` `enforce`, void it as an answer's;
  for an account's node into the ledger, for a pilot into its record, with its caps. Nothing for a
  node without an account, or for a node of the account that sent the request (self-served). It counts
  against no project's or person's budget and in no statistic. Its usage record has `replay_of`, the
  request it replayed. The replay is not remembered as the node having served the conversation, so it
  changes neither later requests' cache credit nor their routing. Credit does not depend on the
  verdict: replays stay observe-only unless `withhold` is on.
- **Known limits.**
  - One operator with many accounts and networks can still collude: two of their nodes in one quorum
    can outvote an honest one.
  - Each replay costs k extra prefills of a long context on volunteers' GPUs.
  - Mitigations: random selection across accounts, users and networks; the per-node rate; and pilot
    credit held after the pilot ends (a day by default, 6 hours on the project's BOINC connector), so
    a verdict lands before the credit is final.

## File format

`aisathome-modelcheck/1`: one JSON object, gzipped for the built-ins. `aisathome-modelcheck/2` is the
same with a request shape in `request.shape`; programs before this format refuse it, and a format-1
file is read and written as before (no `shape` key), so the published references and format-1
secret sets keep working. The built-in references stay format 1: an operator's check of their own
engine has no traffic to look like, and `TestBuiltins` requires the published request.

| Field | Content |
|---|---|
| `format`, `kind` | the format version; `reference` (recorded to publish) or `run` (a node's `-out`) |
| `name`, `created`, `note` | e.g. `qwen3.8-27b-iq4xs-b12342-rtx4090`, the UTC date, a note shown to operators |
| `engine` | `name` (llama.cpp), `build` (the release tag, `b12342`), `commit`, `build_info` as `/props` reported it |
| `model` | `file` (name only, never a path), `sha256`, `ftype` (llama.cpp's file type) |
| `gpu` | `name` (nvidia-smi's) and `cap` (compute capability) |
| `server` | `tier`, `ctx`, `slots`, `kv`, `speculation` |
| `request` | `max_tokens`, `top_logprobs`, `thinking`, and in format 2 `shape` (the request shape, an object) |
| `results` | per prompt: `id`, `text`, `tokens`: per position `k` (the chosen token's bytes in hex) and `top` (`[hex bytes, logprob]` pairs) |

A run saved with `-out` has the same format, so `modelcheck compare -ref A -run B` compares any
two files offline.

## Built-in references

Shipped in `node/modelcheck/references/` and listed in `modelcheck.Builtins` with their SHA-256;
the program checks the pin when it loads one. `TestBuiltins` fails when a file has no entry, a
pin is wrong, or a reference's model file, SHA-256 or KV type is not a tier's (`node/setup`).
Without `-ref`, the check picks the built-in for the model file the engine serves, on the same
llama.cpp build if there is one, else on the nearest build (the newer on a tie; the newest when
the engine's build is unknown); the report says when the build differs. So a release's
reference is the default for its build and newer ones, and an older engine without a reference
of its own keeps the one nearest its build.

| Reference | Recorded on | Status |
|---|---|---|
| `muse-glimmer-1.5-30b-int4-q4k-b13681-rtx4090` | Muse 24 GB (muse-big) tier file (INT4-Q4_K), llama.cpp b13681 (`1d113fe`; the release build's bundle, its own llama-server), RTX 4090, 1 x 196608, q8_0 KV, speculation off, 2027-01-02 | the default for Muse 24 GB (muse-big) engines on b13681 and newer. On the recording machine a second plain run matched it exactly (KL 0.0000) |
| `muse-glimmer-1.5-30b-iq3m-b13681-rtx4090` | Muse 16 GB (muse-std) tier file (UD-IQ3_M), llama.cpp b13681 (`1d113fe`; the release build's bundle, its own llama-server), RTX 4090, 1 x 81920, q8_0 KV, speculation off, 2027-01-02 | the default for Muse 16 GB (muse-std) engines on b13681 and newer. On the recording machine a second plain run matched it exactly (KL 0.0000) |
| `muse-glimmer-1.5-30b-iq2xxs-b13681-rtx4090` | Muse 12 GB (muse-small) tier file (IQ2_XXS), llama.cpp b13681 (`1d113fe`; the release build's bundle, its own llama-server), RTX 4090, 1 x 81920, q8_0 KV, speculation off, 2027-01-02 | the default for Muse 12 GB (muse-small) engines on b13681 and newer. On the recording machine a second plain run matched it exactly (KL 0.0000) |
| `qwen3.8-27b-iq4xs-b12774-rtx4090` | big tier file, llama.cpp b12774 (`1715275`, upstream's v1.1.0; the release dry run's bundle, its own llama-server), RTX 4090 (rented, 300 W limit), 1 x 196608, q4_0 KV, speculation off, 2026-11-29 | the default for b12774 and newer engines. On the recording machine a second plain run matched it exactly (largest group 0.0000), a run with MTP passed it (largest group 0.0009, no confident flip), and the same b12774 engine passed the b12342 reference (largest group 0.0017, 1 confident flip; the limits are 0.0085 and 2) |
| `qwen3.8-27b-iq4xs-b12342-rtx4090` | big tier file, llama.cpp b12342 (`0fb8f15`, the node v0.6 engine, the node's own build), RTX 4090, 1 x 196608, q4_0 KV, speculation off, 2026-11-15 | the default for b12342 and older engines, and staging's public stand-in for the big tier's secret and admission sets. On the recording machine a second plain run matched it exactly and a run with MTP passed it (largest group 0.0009, no confident flip) |
| `qwen3.8-27b-q3kxl-b12774-rtx4090` | standard tier file, llama.cpp b12774 (`1715275`; the release dry run's bundle, its own llama-server), RTX 4090 (rented, 300 W limit), 1 x 81920, q4_0 KV, speculation off, 2026-11-29 | the default for standard-tier engines from b12774 on. Recorded on a 4090, not on a 16 GB card (the tier's class), because a built-in needs the release's bundle: an RTX 5070 Ti's b12774 run passes it (largest group 0.0023, no confident flip), but that run used the bench's local build of the same tag, not the release bundle. A 16 GB card's recording with a release bundle can replace it at a later release. On the recording machine a second plain run matched it exactly (0.0000), and the same engine passed the b12323 reference (largest group 0.0065, 1 confident flip) |
| `qwen3.8-27b-q3kxl-b12323-rtx4060ti` | standard tier file, llama.cpp b12323 (`93cf736`, the node v0.5.0 bundle's own llama-server), RTX 4060 Ti 16 GB (rented), 1 x 81920, q4_0 KV, speculation off, 2026-11-22 | the default for standard-tier engines on b12323 and b12342; staging's public stand-in for the standard tier's secret and admission sets |

A new llama.cpp build moves the logprobs about as much as another GPU type does, and the two
add up, so **record a reference on the release's build**.

Not checked yet: upstream's official b12342 Linux CUDA build (it needs glibc 2.38, newer than
the Ubuntu 22.04 image used for the recording), and the upstream Windows build the Windows node
ships. Run `modelcheck` on a Windows node before relying on it there.

## Recording a reference at a release

When `LLAMA_TAG` or a tier's model file changes (`docs/RELEASING.md`):

1. Take the release's bundle (the dry run's `dist` artifact) to a GPU of the reference class
   (an RTX 4090 for the big tier so far; a 16 GB card for the standard tier) and install it as
   usual (`install.sh` with the tier's pinned model; `--speculation off`). Pause the node (local
   UI) or run it without a token, so nothing else uses the engine.
2. Record:

   ```bash
   aisathome-node modelcheck record -out qwen3.8-27b-iq4xs-b12342-rtx4090.json.gz \
     -note "Big tier (UD-IQ4_XS, q4_0 KV) on llama.cpp b12342, the engine of node v0.6."
   ```

   It reads the build from `/props` (`-engine-build bNNNN` when it says `b1`, as bundles before
   v0.6.0 do), hashes the model file the engine loaded (`-model PATH` or `-model-sha256` when
   it cannot read it), takes the GPU from nvidia-smi (`-gpu` with several cards) and the tier
   from the model file. It refuses to write a file when any prompt fails, and prints the SHA-256
   and the `Builtins` entry to paste. Name the file `.json.gz`: the built-ins are the gzipped
   files, pinned by the SHA-256 of the `.gz` bytes (a `.json` output is plain JSON; gzip it
   and pin the new hash).
3. Sanity checks on the same machine: `aisathome-node modelcheck -ref <file>` passes (a
   second run of the same engine), `modelcheck -ref <the previous reference>` passes, and, for
   the big tier, the same with `--speculation mtp`.
4. Commit the file to `node/modelcheck/references/` with its `Builtins` entry; mention it in the
   CHANGELOG. Keep the older references while nodes may still run their builds; remove one only
   with the release that stops supporting its build.

Keep references small (about 0.8 MB gzipped for 100 prompts) and never add machine details beyond
the GPU model: no host names, paths or serial numbers.
