---
section: Changed
---

- **The operations page says its serve counts are nodes.** The line above the table of nodes now
  reads "Nodes allowed to serve: chats and API requests 4 · agents (tools) 4 ·
  science 10. Allowed, not free: a busy node still counts.", and the Nodes tile on the Now tab
  "Nodes allowed: chat 4 · agents 4 · science 10". They replace "May serve: 4 people's chats and
  API requests, ...", which read as a number of people or requests. The counts, `/v1/stats` and the
  page's `id="serve"` and `data-serve-*` attributes are unchanged. (gateway)
