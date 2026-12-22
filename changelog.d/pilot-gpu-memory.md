---
section: Fixed
---

- **A card that runs out of memory while the model loads says so.** When other programs held the
  card's memory, the engine failed to load the model three times and the task ended with "the engine
  kept failing before the pilot could serve (last: exit status 1)". The pilot now stops at the first
  such failure (CUDA or Vulkan), says how much of the card's memory other programs hold, and asks
  BOINC to postpone the task for an hour instead of ending it as an error. A slow card's message
  now reads the same way: what happened, what other programs hold, and what became of the task.
  (node)
