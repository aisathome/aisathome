---
section: Added
---

- **A connector's credit hold can be set.** `credit_hold_minutes` (default 1440, a day; at least
  10) is how long after its end a pilot's credit becomes final, so a staging gateway whose bridge
  grants no credit can see a pilot's credit reach BOINC the same hour. (gateway)
