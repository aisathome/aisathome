---
section: Fixed
---

- **A reload names the settings it does not apply.** SIGHUP applies keys, node tokens, projects and
  connectors and read every other setting without using it, while the log said only "config
  reloaded". A reload that finds another setting changed now logs a warning naming those keys,
  which take effect at the next restart. (gateway)
