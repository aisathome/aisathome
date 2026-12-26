---
section: Removed
---

- **The gateway no longer takes a runner's status report, and the operations page no longer shows
  one.** `POST /v1/projects/<id>/status` is gone (it answers 405), with everything that was read
  from it: on `/account/ops`, the Runner, Attempts running, Queue, Finished and Candidates waiting
  cards, the "Contract ends" column of the nodes online, the runner tile of the summary, and the
  health warnings `no-status`, `status-stale`, `stalled`, `slow`, `budget`, `interruptions`,
  `ci-backoff`, `contract` and `candidate-waiting`. Nothing has posted that report for a long time,
  so those warnings only repeated old numbers under "Needs you". The Science tab keeps the task
  queue and the heartbeats; "Needs you" keeps held nodes and hosts, failed checks, and the warnings
  `no-nodes`, `no-chat-nodes` and `heartbeat`. `GET /v1/projects/<id>/status` still gives a
  project's key its active warnings, now without `received_at` and without `attempt` in a warning.
  A `status-<project>.json` left in `state_dir` is no longer read and can be deleted. (gateway)
