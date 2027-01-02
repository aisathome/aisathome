---
section: Added
---

- **Installed nodes have a daily credit cap.** The nodes of one account that connect to the gateway
  themselves are granted at most `max_node_credit_per_account_day` credit together per UTC day
  (default 1,800,000, the default of the pilots' cap per account and day; `-1`: no cap). Credit above
  it is not granted, and the usage record then keeps `metered_credit` next to `credit`. Credit
  already granted is unchanged. (gateway)
