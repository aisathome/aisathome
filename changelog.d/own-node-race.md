---
section: Fixed
---

- **Whether a node's answer is guarded is decided under the routing lock.** The check that the
  answering node is the requester's own (whose answers are not guarded) read the node's routing
  state without the lock that the periodic sweep writes it under; it could race with a linked node
  being confirmed. (gateway)
