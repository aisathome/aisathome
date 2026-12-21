---
section: Added
---

- **The gateway keeps the hardware class of each BOINC pilot's machine.** After a bind, the BOINC
  bridge posts what BOINC knows of the host (plan class, app version, platform, OS and version,
  each card's model, count, memory and driver, and the client's version) to a new connector call,
  `POST /v1/connectors/{id}/pilots/{pid}/reported-host`. The gateway stores it cleaned on the
  pilot's record and shows it as `reported_host`: reported by the connector, not checked, and used
  for display only. The host classes (the operations page's card "By host class" and `accounts
  host-classes`) read a pilot's OS, platform, plan class, app version, card and card memory from it;
  in the host file, a node's line still wins over it, and it over a host's line. Either side works
  with an older other side, and the offline command reads a science database from before it.
  (gateway) (docs)
