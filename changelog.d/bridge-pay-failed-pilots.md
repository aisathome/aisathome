---
section: Fixed
---

- **A BOINC task that failed or was aborted after its pilot served is still paid for what it
  served.** BOINC's validator only looks at tasks that came back successfully, so a task that
  crashed, or that the volunteer aborted, earned nothing in BOINC although the gateway had counted
  its work. The bridge's grant program (`grant_unreported`), which already paid tasks a computer
  never reported, now also takes a result its host reported as failed (a client error, which BOINC
  writes as invalid): once the gateway's credit for the pilot is final, more than 0 and not
  withheld, it is granted once to the BOINC computer and account the pilot ran on. A task that
  served nothing, or whose credit the gateway withheld, still gets nothing. Rebuild
  `pilot_grant_unreported` together with the bridge: the bridge now names the BOINC host it checked
  to the program (`--host_id`, required), and a bridge and program of different versions grant
  nothing until both are updated. (bridge) (boinc)
