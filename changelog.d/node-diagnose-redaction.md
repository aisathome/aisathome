---
section: Security
---

- **The diagnostics bundle redacts every credential the gateway issues.** `aisathome-node diagnose`
  used to hide only an account node's token; now a token of a node without an account, a pilot's
  credential, an API key and a config node token are redacted too, by the gateway's own grammar,
  and so is a token kept in `token.env` beside `node.json`, in any form. (node)
