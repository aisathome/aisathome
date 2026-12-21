---
section: Added
---

- **The model check can probe a node's full context once.** With `model_check.capacity`, a node's
  first request after it connects (on BOINC: once per host, agent version and model) is a prompt that
  fills its tier's context, with a random code early in it that the answer must give back. It shows
  that the card serves the tier's context, which a smaller model file on a smaller card cannot. The
  result, the prompt's size and the prefill time are on the operations page and in `accounts
  model-check`; it observes only, and `capacity.withhold` (off) would let a fail count towards the
  model check's withholding. (gateway)
