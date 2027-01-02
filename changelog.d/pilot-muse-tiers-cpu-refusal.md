---
section: Added
---

- **A BOINC task can serve the Muse tiers, and never serves from the CPU.** The pilot takes any
  tier of `tiers.json` by its name or its file, with that tier's model name, role and context; a
  tier with its own drafter takes it from `--drafter`, checked against its pinned SHA-256 like the
  model. A Muse tier on an engine bundle older than the family's llama.cpp release is refused. At
  every start of the engine the pilot reads where it put the model: an engine that runs on the
  processor (CUDA did not start, or too few layers on the card) serves nothing. Before the task
  served it is postponed for an hour, with the reason; while it serves, a restart that lands on
  the processor pauses it at once and ends the task, for the credit of what it served. (node)
