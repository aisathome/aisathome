---
section: Changed
---

- **The account page is simpler: two settings instead of four, in three sections.** "You" (username,
  email), "Use AIs@home" (chat, today's tokens, API keys, where your requests run) and "Contribute"
  (what your machines serve, your nodes, BOINC with its pilots). **What your machines serve**,
  "Science only" or "Science, chat and API", is one setting for nodes and BOINC pilots alike;
  choosing chat and API accepts the operator terms, as before. It replaces the operator terms card
  and the pilots' own switch, which could contradict each other. **Where your requests run**, "Any
  node", "My nodes first" or "Only my nodes", is one account setting that every API key follows,
  requests with tools included; the per-key box "Run requests through nodes operated by other
  people" is gone. Every existing account starts at "Science only" and the page asks it to choose once;
  an account with a key whose box was unticked gets "Only my nodes", and the page says why.
  `PATCH /v1/account/settings` takes `{"serve": "science" | "chat"}` and answers whether the machines
  serve chat now (`serves_chat`); `chat_on_pilots: false` still chooses science only, but
  `chat_on_pilots: true`, which covered the pilots only, is refused unless chat is chosen already. Nodes are deleted with "Delete" (and a confirmation), their ids
  moved to a details line; numbers have thousands separators; "Claim" shows only before a BOINC
  account is linked, "Update the key" after. (gateway)
