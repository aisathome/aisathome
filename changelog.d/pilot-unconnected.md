---
section: Fixed
---

- **A pilot whose machine vanished stops counting as supply.** A bound pilot that has not connected
  30 minutes after its bind no longer counts in its connector's demand (`pilots.unconnected`), so
  the connector makes another; it still counts against `max_pilots`. The BOINC bridge cancels such
  a pilot's work unit and reports it 2 hours after BOINC sent it (`unconnected_minutes`), instead
  of holding it until BOINC's deadline two days later. (gateway)
