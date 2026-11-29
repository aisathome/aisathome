---
section: Changed
---

- **BOINC pilots serve science only unless their volunteer opts in to chat and API.** A pilot no
  longer takes people's chats, agents or API requests by default, also once the connector's
  `pilots_chat_enabled` is on: its account opts in on the account page ("Also serve chat and API on
  my pilots", which says that prompts from chat and API users are then processed on the
  volunteer's GPU, that the credit per answer is the same, and that it can be turned off), or with
  `PATCH /v1/account/settings` `{"chat_on_pilots": true}`. Connected pilots follow at once, without
  a reconnect. Unclaimed accounts stay science only; `no_chat_users` still keeps a user's pilots on
  science whatever the account chose. The old opt-out (`pilot_chat_off` in the accounts file) is
  ignored, so every account starts science only. The demand keeps `chat_headroom` only while some
  account has opted in (with the operator terms accepted, under the chat rules), and shows how many
  have (`chat.opt_ins`). (gateway)
