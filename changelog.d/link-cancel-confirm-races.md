---
section: Fixed
---

- **A link cancelled as it was approved is never applied behind the page's back.** The setup page
  checked for a cancel without its lock: a cancel right after the approval arrived could still
  write the cancelled link's token while the page showed no link. A cancel now either stops the
  link or comes after it was applied, and the page shows which. (node)
- **A linked node its owner confirms as it connects is the owner's own node at once**, not after
  the next sweep of the accounts file (up to 2 s). (gateway)
