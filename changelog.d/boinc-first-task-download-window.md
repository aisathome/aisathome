---
section: Fixed
---

- **A host's first BOINC task is no longer cancelled while its model still downloads.** The
  bridge cancels a pilot that BOINC sent but that never connected, and its clock runs from the
  send, so the client's download of the 13-14 GB model counts. A host that never ran a task of
  the pilot's app now gets `first_unconnected_minutes` (6 hours) instead of `unconnected_minutes`
  (2 hours, unchanged for hosts that ran one); at about 15 Mbit/s the download alone takes 2 hours.
  Such a pilot stops counting as supply 30 minutes after its bind as before, but holds one of the
  connector's `max_pilots` for up to 6 hours instead of 2. (bridge)
