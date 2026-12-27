---
section: Changed
---

- **Automatic updates follow the node's own model family.** A release now carries its tier table
  (`tiers.json`, covered by the signed manifest), and a node's updater compares only the models of the
  family it serves. When a release changes the network's default model, a node that never chose a family
  moves to it on its own if its card and disk fit; otherwise it waits for an update by hand. (node)
