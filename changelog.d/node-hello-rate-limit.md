---
section: Added
---

- **A limit on how often one node token may connect.** Each node token, and each pilot's
  credential, gets a token bucket (`node_hellos_per_minute` and `node_hello_burst`, by default 8
  per connection the token may hold); a connection over it is answered 429 with `Retry-After`
  before the upgrade, so a node reconnecting in a tight loop costs the gateway little. The node
  agent's usual backoff handles it; the limit sits well above what honest nodes need. Refusals are
  logged once a minute per token, without the token, and counted on the operations page. (gateway)
