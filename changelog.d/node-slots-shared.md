---
section: Fixed
---

- **A node with two models counts its slots once.** Its models share the node's slots, but
  `/v1/stats` added them up, and the node's status on the account page could not say busy until
  that sum was reached. Both now take the largest model's count, as routing already did. (gateway)
