---
section: Fixed
---

- **The pilot demand counts runner workers that wait for a model slot.** A connector's science
  sessions are min(open tasks, runner workers active now), and a worker counted only when it
  claimed or renewed a lease. A runner's slot gate holds a worker back without a claim while the
  project's leased model tasks fill the GPU slots online, so those workers were invisible and no
  pilot was asked for while any GPU was online (46 open tasks, about 10 workers and 2 busy slots
  asked for none). A claim with `"waiting": true` (the worker only) now leases nothing, answers
  204 and counts the worker as active for 5 minutes; the harness's slot gate sends it at most once
  a minute while it waits for a slot (harness 0.4.2). The demand answer's
  `science.runner_workers_waiting` says how many of `runner_workers` wait. Runner autoscaling's
  `demand` in `/v1/stats/pressure` counts no workers and is unchanged. An older harness never
  sends the flag and gets the demand as before. (gateway)
