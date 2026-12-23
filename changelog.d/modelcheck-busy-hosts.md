---
section: Fixed
---

- **The model check reaches busy BOINC hosts.** A pilot whose slots are always busy, with requests
  waiting for it, used to get at most one probe prompt per connection. A due prompt now takes the
  next slot one of its requests frees after a random count of 0 to 4 finished requests (or after 30
  minutes), and waiting requests wait for it. A pilot's first request is a probe only one time in 5.
  (gateway)
