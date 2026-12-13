---
section: Security
---

- **Public task text refuses a node token without an account also when it is glued to a word.**
  The check matched an account node's token (`nt-n-…`) right after a letter or digit, but a token
  of a node without an account (`nt-a-…`) only after a word boundary. (gateway)
