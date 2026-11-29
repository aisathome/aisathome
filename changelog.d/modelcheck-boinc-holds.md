---
section: Added
---

- **A held pilot holds its BOINC host, and withheld credit is invalid in BOINC.** When a guard or
  the model check (with withholding on) holds a pilot, the gateway also holds the BOINC host it ran
  on for the connector's `hold_hours` (default 72; 0: until cleared; `hold_users` holds the BOINC
  user too): the host's other pilots end, and a pilot BOINC sends it meanwhile is ended at its bind,
  so it serves nothing and earns nothing. The holds are kept in the accounts file, shown in
  `accounts nodes`, on the ops page and, in plain words, on the volunteer's account page, and lifted
  by `accounts node-clear <pilot>` or `accounts host-clear`. The bridge now writes withheld credit as
  `withheld <reason>`, and the pilot validator marks such a result invalid instead of valid with 0
  credit, so BOINC counts it against the host. (gateway)
