---
section: Added
---

- **`/v1/stats/pressure` says what limits science now.** `now.limit` names the limit that binds
  while science tasks wait: the runner pool, workers that get no task, the slot gate while the
  pilots' demand asks for none, `max_pilots`, the spend cap, the mint rate, pilots no machine takes
  (by tier), a connector that stopped asking, or none. `now.limit_reason` gives one line with the
  numbers. `now` also has the counts behind it: tasks queued and leased, runner workers active,
  waiting at their gate and idle, and the pilots' demand summed over the connectors (needed,
  target, wanted, unsent and stale, bound, open, per tier). Public-queue projects only, as before.
  The network page shows the limit in one line. (gateway) (site)
