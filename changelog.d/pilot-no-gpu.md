---
section: Added
---

- **A BOINC pilot whose engine finds no GPU in its sandbox ends at once.** The pilot lists the card
  again in the engine's sandbox; when CUDA does not start there, the task ends within a minute
  with the reason `no_gpu` and exit code 3, instead of running the engine on the CPU and failing
  the speed test an hour later. (node)
