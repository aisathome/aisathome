---
section: Fixed
---

- **"Only my nodes" and "Science only" hold everywhere.** A request already waiting for a node when
  its account saves "Only my nodes" no longer goes to someone else's node once a slot frees.
  "Science only" now holds for nodes on a gateway with `chat_rules_off` too, as it did for pilots
  (creating a node there chooses chat, as the form now says), and choosing chat there no longer
  records an acceptance of operator terms the page did not show. A node
  link that expires while it is approved no longer leaves chat on for the account's other machines.
  A model served only by science-only nodes is refused as `science_only`, not `operator_terms`. The
  BOINC card says what that connector's pilots serve, pilots of a connector without a card show in
  "Your other pilots", and each Copy button copies its own attach command. (gateway)
