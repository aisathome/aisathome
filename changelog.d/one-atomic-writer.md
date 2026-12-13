---
section: Fixed
---

- **State files survive a crash or power loss mid-write.** The node's config (`node.json`, which
  holds its token), its status file, the BOINC pilot's progress files, and the gateway's
  model-check and replay-check results and credit corrections were written through a fixed
  `.tmp` name and renamed without being flushed to disk. A crash could leave an empty or partial
  file, and two writers could write into each other's temporary file. Every one now goes through
  one writer that flushes first and gives each write a temporary file of its own. (node, gateway)
