---
section: Added
---

- **A node built from source can serve a second model family, Muse-Glimmer-1.5-30B.** node.json's
  `engine.model_family: "muse"` picks one of three Muse tiers (12, 16 and 24 GB cards; the 24 GB
  tier always drafts with its own DFlash file), announces only the role `agent-muse` and needs
  llama.cpp b13681 or newer, which `fetch-llama -build muse-linux-cuda` fetches;
  `aisathome-node fetch-model` downloads and checks a tier's files. Qwen stays the default, and
  installed nodes, the Windows app and BOINC pilots are unchanged. See
  `docs/node-model-families.md`. (node)
