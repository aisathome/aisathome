---
section: Fixed
---

- **A request that preempted science waits for the slot it freed.** A chat or agent request that
  stopped a science request now waits for that slot past its own queue timeout, until the node has
  let go of the science request (up to `cancel_ack_timeout_seconds`). Before, a node still in a long
  prompt's prefill freed the slot after the queue timeout, the person got 503 "all nodes serving
  ... are busy", and the slot went back to science. (gateway)
