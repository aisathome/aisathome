---
section: Security
---

- **A BOINC pilot checks its model file's SHA-256 before anything of the engine runs.** BOINC
  checks the model, a sticky file, only against the MD5 in the work unit, which comes from the
  project's server rather than the signed app; the pilot matched only the file's size to a tier.
  It now checks the file against the tier's SHA-256 in `node/setup/tiers.json`, as the Linux
  installer does, before it runs even `llama-server --list-devices`; a mismatch, or a file that
  changes while it is hashed, ends the task with the reason `engine`. The first task on a machine
  (and the first after the file changes) spends about half a minute hashing the 13-14 GB file, a
  few times that from a hard disk; the log says when it starts and how long it took. A match is
  remembered in `model-checks.json` in the engine folder for that file (its size, modification
  time, inode and inode change time), so later tasks on the same file start without it, and a file
  written in place with its modification time set back is hashed again. (node)
- **A work unit can no longer point the pilot at another engine or model.** The wrapper appends
  the work unit's arguments, which come from the project's server, to the signed `job.xml`'s
  command line, and the pilot took the last value of any option. `job.xml` now ends with
  `--work-unit`, and after it the pilot accepts only `--tier` and `--cache-ram`; any other option,
  such as `--gateway` (the gateway is now `job.xml`'s too, below), `--llama-server`,
  `--engine-archive`, `--model` or `--engine-log`, makes it exit 2 before it starts anything. Needs
  a new app version (`job.xml` changed). (node, boinc)
