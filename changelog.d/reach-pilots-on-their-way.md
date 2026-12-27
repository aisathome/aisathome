---
section: Changed
---

- **`now.reach` counts the pilots on their way and a headroom, no longer every pilot the limits
  allow.** A runner pool sized by `reach` grew to `max_pilots` as soon as tasks were open, whoever
  took pilots: runners waited for GPUs that did not come. `now.pilot_slots` of
  `GET /v1/stats/pressure` is now the pilots created, bound and not connected yet, or disconnected,
  plus a connector's new `reach_headroom` (default 7, at least `unsent_buffer`) less the unsent
  ones, within the old limits; `reach` follows, one slot per pilot a machine takes. Every pilot the
  limits still allow is the new `now.pilot_slots_max`. `pilot_slots` is still 0 exactly when no
  pilot can come, and the pilots' demand is unchanged. (gateway)
