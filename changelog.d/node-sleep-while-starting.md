---
section: Fixed
---

- **A node suspended while it starts runs again after resume.** The suspend hook only counted
  the node as running when llama-server was fully up, so a suspend while it was still starting
  (for example soon after a previous resume) stopped it and left it down after the next resume.
  Now the node starts again after resume when either of its services was up, starting,
  reloading or restarting; a node you stopped yourself still stays stopped. Updating the node
  installs the new hook. (node)
