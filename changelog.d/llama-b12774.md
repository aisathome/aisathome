---
section: Changed
---

- **llama.cpp b12774 (upstream's v1.1.0), up from b12342, on Linux and Windows.** It brings
  upstream's prompt-cache restore fixes for hybrid models like ours, the fix to the few-row
  matrix kernels that speculative decoding's check step uses, GGUF and grammar hardening, and
  about 290 MiB less GPU memory with MTP. On an RTX 3090 against b12342: MTP acceptance, tool
  calls, prompt-cache reuse and decode speed the same; prefill the same (upstream's prefill gain
  did not show with the node's q4_0 KV cache). The model files are unchanged. (node)
- **`--speculation dflash2` runs with llama.cpp's own type for it, `draft-dflash2`**, which came
  with b12377; on an older llama-server the node runs without it and says why. (node)
- **An update removes llama.cpp's libraries from the earlier build.** b12774's libraries end in
  `.so.1` instead of `.so.0`, and the old ones (about 0.5 GB) stayed in `/opt/aisathome-node/lib`.
  (node)
- **`aisathome-node modelcheck` ships references recorded on b12774 for both tiers**,
  `qwen3.8-27b-iq4xs-b12774-rtx4090` and `qwen3.8-27b-q3kxl-b12774-rtx4090`, the defaults for
  b12774 and newer engines. The older references stay. An engine without a reference of its own
  build is now checked against the nearest build's, not the newest's, so a b12323 or b12342
  engine keeps the reference it had. The standard tier's was recorded on an RTX 4090; an RTX
  5070 Ti on b12774 passes it. (node)
