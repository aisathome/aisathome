---
section: Fixed
---

- **An unreadable model-check results file no longer switches withholding off for 3 days.** The
  gateway started afresh, which restarted the days of observing before `model_check.withhold` takes
  effect, so failing nodes were not held. With `withhold` on, it now stops at start and names the
  file; with it off it still starts afresh. (gateway)
