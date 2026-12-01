---
section: Added
---

- **A BOINC pilot whose engine finds no GPU in its sandbox ends at once.** The pilot lists the card
  again in the engine's sandbox; when CUDA does not start there, the task ends within a minute
  with the reason `no_gpu` in its log and summary (when the listing cannot run there at all,
  `sandbox`), instead of running the engine on the CPU and failing the speed test an hour later.
  (node)
