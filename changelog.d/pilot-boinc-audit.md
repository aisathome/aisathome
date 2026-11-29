---
section: Security
---

- **A BOINC pilot serves the gateway its signed app version names, never the work unit's.**
  `job.xml` names the production gateway and the new `job-staging.xml` the staging one
  (`boinc/app-version.sh --staging`); the bridge no longer puts `--gateway` on a work unit's
  command line, and the pilot refuses a work unit's `--gateway` unless it repeats the job file's
  own. Staging needs apps of its own. Needs a new app version. (node, boinc)
- **A BOINC pilot reads its credential only from the project folder, and sends only a pilot
  credential.** A soft link or symlink to the credential is followed only to a file inside
  `$PROJECT_DIR` (`job.xml`'s new `--project-dir`), with symlinks resolved; the file must hold
  exactly a credential in the gateway's pilot form (`pc-<12 hex digits>.<43 characters>`) or the
  task ends with `engine` before it dials. A hand-made test work unit needs a pilot credential.
  (node, boinc)
- **A BOINC pilot's engine answers only its own pilot.** The pilot starts llama-server with a new
  random API key for each run (`--api-key-file`, a file in the task's folder only its owner can
  read, removed at the end) and sends it on every request; other programs on the machine now get
  401 from everything but `/health`, including `/slots` and `/metrics`. (node)
