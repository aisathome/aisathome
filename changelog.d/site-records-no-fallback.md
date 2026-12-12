---
section: Changed
---

- **The prove2me pages are never built from an old copy of the records.** The site's build reads
  the gateway's public prove2me records and now fails, naming the URL and the cause, when it cannot;
  it no longer falls back on a copy committed to the repository, which was weeks old. A deploy that
  cannot reach the gateway leaves the site as it was. (site)
