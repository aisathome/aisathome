---
section: Changed
---

- **The operations page has four tabs and opens with what needs the operator.** Now (the default)
  starts with "Needs you": a card per held node, held connector host, connected node with a failed
  check and health warning, each with its reason, since when and the link or button the page has
  for it, or one line when there is nothing; then a summary that links into the other tabs and the
  attempts running. Nodes and checks (`/account/ops?tab=nodes`) lists held nodes and failed checks
  first, then the nodes online and every check and rule as before; Science (`?tab=science`) has the
  runner, attempts, queues, candidates and heartbeats; Growth (`?tab=growth`) has the funnel. A
  tab's label counts what needs attention on it. `/account/ops` has not moved and is still for
  admins only on every tab, the page reloads itself on the open tab, "Clear hold" comes back to the
  tab it was pressed on, `?rates=` opens the tab with the speed what-if, and an old link such as
  `/account/ops#queue` shows a note that leads to the card's new place. No check or rule changed.
  (gateway)
