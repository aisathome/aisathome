---
section: Fixed
---

- **Science capacity can grow past the GPUs online.** `GET /v1/stats/pressure` gains `now.reach`
  and `now.pilot_slots`. `reach` is the science sessions the open tasks could keep busy on the
  slots online plus the pilots the connectors can still bring: what is left under `max_pilots`,
  `mint_per_hour` and the spend cap, and pilots already on their way. A runner pool sized by
  `demand` (min(open tasks, slots online)) never grew beyond the GPUs online. Pilots were asked for
  only for the workers beyond those GPUs, so tasks waited while no pilot was wanted. A runner pool
  sized by `reach` grows until pilots are asked for. A connector brings no pilots in that count
  while it has not asked for its demand for 10 minutes. It also brings none for 3 hours after one
  of its pilots was left unsent for 30 minutes, unless a machine takes a pilot meanwhile. `demand`
  is unchanged. (gateway)
