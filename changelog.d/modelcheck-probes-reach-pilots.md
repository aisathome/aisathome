---
section: Fixed
---

- **The model check reaches BOINC pilots.** A probe no longer waits for requests that the node could
  not serve. A pilot is checked per BOINC host: the host's next pilot continues an unfinished check
  and inherits the host's result, and a probe due when a pilot connects is its first request, which
  waiting requests wait for. A host's pilots share one record (`host:<connector>/<host>` in
  `accounts model-check`, its latest pilot on the operations page); nodes that are no pilot are
  checked as before. (gateway)
