---
section: Changed
---

- **A BOINC task that finds no usable GPU says why in its log.** The task's log, which the result
  page shows, had only "the engine lists no GPU": the engine's own messages stay on the machine,
  as they name local folders. It now has one `gpu listing` line with what is safe to show: the
  kinds of devices the engine listed, the backends it loaded, the form of the device the client
  assigned, on Windows whether the engine's and the driver's libraries are in place, and the
  engine's own error when it is one of a fixed list (CUDA could not start, a library did not
  load), with files cut to their names. Nothing else changes: the task ends as before. (node)
