---
section: Added
---

- **Project heartbeats, with an opt-in watchdog mail.** A project's scheduled job posts
  `POST /v1/projects/{id}/heartbeat` each time it runs; the operations page shows the latest of each
  name. A project's `heartbeats` config watches some of them: a health warning, and a mail to its
  `notify` address when it starts, once a day and when it clears, while one is late or reports a low
  lead with no campaign created since. (gateway)
- **Create-only campaign PUT.** `PUT /v1/projects/{id}/campaigns/{campaign}` with
  `If-None-Match: *` answers 412 and changes nothing when the campaign exists. (gateway)
