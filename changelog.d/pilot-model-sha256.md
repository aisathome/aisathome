---
section: Security
---

- **A BOINC pilot checks its model file's SHA-256 before it starts the engine.** BOINC checks the
  model, a sticky file, only against the MD5 in the work unit, which comes from the project's
  server rather than the signed app; the pilot matched only the file's size to a tier. It now checks
  the file against the tier's SHA-256 in `node/setup/tiers.json`, as the Linux installer does, and a
  mismatch ends the task with the reason `engine` without starting the engine. The first task on a
  machine (and the first after the file changes) spends about half a minute hashing the 13-14 GB
  file, a few times that from a hard disk; the log says when it starts and how long it took. A
  match is remembered in `model-checks.json` in the engine folder, so later tasks on the same file
  start without it. (node)
