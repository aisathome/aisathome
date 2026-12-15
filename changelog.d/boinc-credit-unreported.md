---
section: Added
---

- **A BOINC task your computer never reported still gets its credit.** When the computer goes away
  before the BOINC client reports a pilot (it crashed, was rebooted into another system, or
  detached), BOINC times the task out and granted nothing, although the pilot had served. After the
  deadline, the bridge now grants the gateway's final credit for it through BOINC's own credit code,
  once, to the BOINC host and user the pilot ran for; withheld or zero credit still grants nothing.
  (boinc)
