---
section: Changed
---

- **BOINC credit becomes final 6 hours after a pilot ends, not 24.** The project's BOINC connector
  now sets a 6-hour hold; the gateway's default for a connector stays a day. The node pages and the
  credit, gateway and model check documents say so. (site) (docs)
- **The account page states each connector's own credit hold.** The hint under a connector's pilots
  said 24 hours whatever the connector's `credit_hold_minutes`. (gateway)
