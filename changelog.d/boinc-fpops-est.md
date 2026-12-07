---
section: Fixed
---

- **A BOINC pilot's runtime estimate is hours, not 526 days.** The work unit's `rsc_fpops_est`
  goes from 5e17 to 1.4e14, so the client estimates at most the pilot's 4 hours (3.5 hours on a
  host without a CPU benchmark, less on most) instead of months on a 2-day deadline. The pilot no
  longer pushes the client into running it ahead of the volunteer's other projects' GPU work or
  skews their work fetch, and hosts with other GPU work queued can now get a pilot.
  `rsc_fpops_bound` goes from 1e19 to 1e22 so the client's time limit stays far above a pilot's run.
  (bridge)
