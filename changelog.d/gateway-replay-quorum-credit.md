---
section: Changed
---

- **Replay checks can use other volunteers' nodes as the reference, and pay them for it.** With
  `model_check.replay.source` `quorum`, now the default and no longer refused, a science request a
  node served is sent again, at once, to `quorum_k` (2 to 6, default 2) nodes of other accounts,
  connector users and networks that the request itself could have gone to. Each replay earns its
  node credit exactly as an answer does: the gateway's own count of its prompt and output at the
  usual rates, the answer checks, nothing for a node without an account or of the requesting
  account, into the ledger or, for a pilot, its record with its caps. It is charged to no budget
  and counted in no statistic; its usage record has `replay_of`, and the operations page and
  `accounts replay-check` show the credit replays earned. Two replays agree only when they agree
  both ways. The checked node's credit is unchanged, and replays stay observe-only unless
  `withhold` is on. A config that relied on the old default, `trusted`, now gets `quorum`: set
  `"source": "trusted"` to keep it. Replays stay off unless `model_check.replay` is enabled.
  (gateway)
