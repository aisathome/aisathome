---
section: Changed
---

- **A node that never answers model-check probes fails the check.** A probe the node stalls on,
  leaves or lets run past its deadline now counts against it: with no passed check among its last
  25 attempts and at least `model_check.no_answer_fail` (default 3) such no-answers, its result is
  fail instead of unknown, held like any other fail when `withhold` is on. No-answers the gateway
  caused (a request that wanted the slot) never count. The model-check views show the node's
  no-answers beside the total. (gateway)
