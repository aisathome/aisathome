---
section: Added
---

- **`/v1/stats` counts slots per role.** `model_slots` gives, for each role the nodes online announce,
  the slots and busy of the nodes that serve it, so a queue worker whose tasks ask for a second model
  can see that model's free node while the default model's slots are full. Counts only; every
  existing field is unchanged. (gateway)
