---
section: Added
---

- **A Windows node can roll back its last update.** The installer keeps a copy of itself and of
  the last installer before it that set the service up, in `installers\` in the program folder.
  `aisathome-node rollback`, run as administrator, runs that previous installer silently; it
  keeps the settings, token, password and model, and running it again goes forward. Nodes
  installed before this release have nothing to roll back to until their next update. (node)
