---
section: Fixed
---

- **A BOINC pilot whose engine fails at start says why.** llama-server's output went only to
  `engine.log` in the task's folder, which BOINC deletes when the task ends, so a host whose
  engine ended at every start left nothing but `exit status 1` on the result page. Before the
  pilot connects, each engine exit now adds the engine's last lines to the task's log, with every
  path cut to its file name; after it connects, the engine's output stays out of it. (node)
