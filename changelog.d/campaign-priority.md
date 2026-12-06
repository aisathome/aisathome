---
section: Added
---

- **The task queue claims by campaign priority, and an operator can reorder it after posting.** A
  campaign (the value of a project's `campaign_labels`, else its `campaign_auto_finish` labels) can
  get a priority from -1000 to 1000, higher claimed first: after requeued tasks and before a task's
  own `order`. A campaign without a record ranks 0, so the claim order stays as before until one is
  set. A record without a number takes its class's default (trial 0, bench -100, probe -200; a
  `bench-` id is a bench), so trials go before benches. `PUT`/`DELETE
  /v1/projects/{id}/campaigns/{campaign}/priority` and `POST .../tasks/{task}/order` change it with
  the project's key and are logged with who and why. The harness's `queuectl` is the command line,
  and its slot gate sorts by the new order. (gateway, harness)
