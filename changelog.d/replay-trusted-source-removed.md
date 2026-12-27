---
section: Removed
---

- **The replay checks' trusted source is gone.** Their reference answers came from nodes the
  operator listed as trusted (`model_check.replay.trusted_nodes`, `trusted_accounts`), the last use
  of trusted nodes. The one source left is the quorum of other volunteers' nodes. `trusted_nodes`,
  `trusted_accounts` and `"source": "trusted"` (also per model) are accepted, ignored and named once
  in the log. `"source": "trusted"` turns the replay checks off, with a warning, until the source is
  set to `quorum`: replays never move to volunteers' nodes without that choice. (gateway)
