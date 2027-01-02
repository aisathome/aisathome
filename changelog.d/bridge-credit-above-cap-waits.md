---
section: Fixed
---

- **BOINC credit above the bridge's cap is no longer cut.** A pilot whose final credit is above
  `max_granted_credit` used to be granted only the cap, and the rest was lost. Such a result now
  waits ungranted, is logged once and counted as `over_cap_waiting` in the bridge's status line, and
  is granted in full once the cap is raised; a never-reported result is granted the cap on its last
  day in the bridge's window rather than nothing. (BOINC)
