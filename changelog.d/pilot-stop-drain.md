---
section: Changed
---

- **A BOINC pilot lets answers in flight finish when BOINC pauses it.** On SIGTERM (the client
  suspends, preempts or quits the task) the pilot still pauses at once, so the gateway sends it
  nothing new, and now lets requests in flight run for 5.5 s of its 8 s stop instead of 3 s,
  inside the stock wrapper's 10 s before it kills the task. `--stop-budget` gives them more with a
  wrapper that waits longer. A pilot whose wrapper is gone stops at once. (node)
