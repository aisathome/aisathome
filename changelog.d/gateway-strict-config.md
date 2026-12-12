---
section: Changed
---

- **A config key the gateway does not know stops it instead of becoming a default.** A misspelt
  setting (`state_dri`, `accounts.emial`) used to be ignored without a word; now the gateway does
  not
  start, a reload keeps the config in use, and the operator commands (`accounts`, `keys`) stop, each
  naming every such key by its path, never an API key or node token. `aisathome-gateway -config
  gateway.json -check` reads the file the same way and exits: run a new release with it against the
  config in use before replacing the running gateway. Removed fields that were accepted before
  (`min_trust`, `trust`, ...) still are. (gateway)
- **Every config key is in the docs.** `docs/gateway.md` now describes `gateway_id`,
  `max_nodes_per_token`, `default_max_tokens`, `max_max_tokens`, `first_chunk_timeout_seconds`,
  `idle_timeout_seconds`, a key's `tokens_per_day` and `user_limits`, and the accounts' `limits`,
  `cookie_domain` and `chat_url`; a test fails when a key is added without being named there. (docs)
