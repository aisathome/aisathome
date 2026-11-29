---
section: Added
---

- **Replay checks of science answers.** With `model_check.replay` on, the gateway replays some of the
  science requests that already asked for probabilities as cover, to a trusted node of the same model
  (the operator's own, configured in `trusted_nodes` or `trusted_accounts`). The replay is greedy,
  32 tokens, with `n_probs` 20. The gateway compares the two answers by the model check's rules and
  feeds them into its verdict. The checked node gets no extra request.
  - People's chat and API requests are never replayed.
  - Requests are kept in memory only, bounded per node and in all, and never written.
  - Replays take only free slots and never cross tiers.
  - Each node's rate is weighted by risk.
  - `replay.cover_share` lets science ask for probabilities more often.
  - Results are on the ops page and in `accounts replay-check`, with what the replays cost.
  - The checks have their own KL limit and their own `withhold` switch (off; after 3 days of observing,
    a failing node is held).
  - A quorum of untrusted nodes as the reference is designed and its selection and judgement tested,
    but refused until replays to volunteers' nodes earn credit. (gateway)
