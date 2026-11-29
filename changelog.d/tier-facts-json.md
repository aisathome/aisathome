---
section: Added
---

- **The node's tiers as data: `node/setup/tiers.json`.** Each tier's card size, model file (URL,
  SHA-256, size, and the MD5 a BOINC project needs for its remote files), context, KV type and model
  name, in one versioned file. The node embeds it, the Linux installer's tier table is checked
  against it in CI, and a deployment can read it at the code commit it deploys instead of keeping
  its own copy. Nodes serve the same models with the same settings. (node)
