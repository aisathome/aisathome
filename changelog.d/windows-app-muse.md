---
section: Added
---

- **Muse in the Windows app.** The setup page can set up the Muse family instead of Qwen (Qwen stays
  the default): the card's Muse tier (12, 16 or 24 GB cards), its model and, for `muse-big`, the
  drafter, each checked by SHA-256 and kept beside Qwen's model under its own name, then the speed
  test on the Muse engine. The installer ships llama.cpp b13681 for Muse in `engine-muse\` beside
  Qwen's engine, so an update keeps a Muse node's engine current. NVIDIA (CUDA) only. (node)
