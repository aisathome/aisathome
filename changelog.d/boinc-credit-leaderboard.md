---
section: Added
---

- **BOINC pilot credit counts on the site once it is final.** Within a minute of a pilot's credit
  becoming final (a day after it ends), the gateway adds that number once to its ledger: the
  account's today and total, the network page's totals and, with a username, the leaderboard and
  `/stats/` (`user.gz`, `host.gz`, `tables.xml`; at their next hourly rebuild). A pilot's answers still never count as a node's,
  withheld credit adds nothing, and the 150,000 cap per pilot stands. Each BOINC computer an
  account's pilots ran on is one host of that account in `host.gz`, with the ledger's own number.
  An unclaimed BOINC user's credit counts as anonymous and moves to the person's account when they
  claim it. Pilots whose credit was final before the upgrade are added at the first pass after it,
  as credit of that day. (gateway)
