---
section: Added
---

- **Roll a Linux node back to the release before.** Each install now keeps its programs in a folder
  of their own under `/opt/aisathome-node/releases/`, and keeps the release that ran before it.
  `sudo aisathome-node-rollback` installs that one again with its own installer, keeping the node's
  token and settings. An existing node moves to this layout at its next update. (node)
