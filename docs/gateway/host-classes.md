# Host classes

Part of [Running a gateway](../gateway.md).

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
