---
section: Added
---

- **Nodes update themselves.** A node installed with the Linux or the Windows installer now
  installs new releases on its own: a service of its own checks every few hours, installs only a
  release whose manifest is signed by the project's release key, waits a random time of up to four
  hours, lets the requests in flight finish, and runs the release's own installer. If the new
  release fails its speed test or does not connect within 30 minutes, the node rolls back to the
  release before and does not try that one again. Releases that change the model are left for an
  update by hand. `aisathome-node updater off` turns it off (`status` and `now` too); the local page
  shows what it did. BOINC tasks and containers are not updated this way. (node)
