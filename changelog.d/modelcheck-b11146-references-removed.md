---
section: Removed
---

- **`aisathome-node modelcheck` no longer ships the two references recorded on llama.cpp b11146**
  (`qwen3.8-27b-iq4xs-b11146-rtx4090`, `qwen3.8-27b-q3kxl-b11146-rtx4090`), about 1.6 MB of the
  program. The node has bundled a newer engine since v0.5.0; an engine that old is checked against
  the nearest build's reference, b12342's for the big tier and b12323's for the standard tier. (node)
