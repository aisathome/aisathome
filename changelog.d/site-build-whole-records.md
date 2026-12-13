---
section: Fixed
---

- **The site's build reads every record or fails.** Reading the gateway's prove2me records, it stopped
  at 20 pages of a list (10,000 tasks) or at a cursor seen before, and it left out a row it could not
  parse, then published history and GPU-hour totals with those records missing. It now reads up to
  200 pages and fails, naming the page and why, when a list cannot be read whole, so a deploy keeps
  the site it serves. The browser's live view still shows what it can read. (site)
