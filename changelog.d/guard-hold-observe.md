---
section: Changed
---

- **Guard holds are observe-only by default.** A guard still stops a node's answer that, for
  example, reads credential paths or pipes a download into a shell: the flagged call never reaches
  the requester. But a requester's own agent task can ask for the very file search a rule matches, and
  the hold then fell on an honest node: its pilot's credit withheld and its BOINC host held. With
  the new `guard_hold` key at `"observe"` (the default) a stop no longer holds the node, its pilot's
  credit or its host; the guard log records it as `observed`, and the ops page lists it under
  "Stopped answers" with a warning card for the node. `"hold"` restores the holds. (gateway)
