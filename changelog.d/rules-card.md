---
section: Added
---

- **Checks and rules on the operations page.** A card lists every answer check (speed,
  reasoning budget, max_tokens) and the model check with its mode, its limits as the gateway
  loaded them, what it would catch, and over the last 7 days the answers checked and flagged with
  their distinct nodes and accounts. For the speed rule it adds a what-if at other rates, the share
  of answers inside the burst and the highest rate an answer needed; for the model check, the nodes
  checked and never checked and the probes never answered. `aisathome-gateway accounts rules
  [days] [-rates 150,200,250]` prints the same. Nothing changes a mode or limit. (gateway)
