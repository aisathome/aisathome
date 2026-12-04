---
section: Added
---

- **A project's own view of a running task lists its model calls.** `live.calls` in `GET
  /v1/projects/{id}/tasks/{task}` gives each counted call's end, time, model and the serving node
  as a pseudonym of the project, so a project can tell which node served which step. Never in a
  task list or a public view, and never a node id. (gateway)
