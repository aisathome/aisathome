---
section: Fixed
---

- **The usage log's replay at start reads past a damaged line.** A line longer than 1 MiB stopped
  it without a word, so today's and all-time statistics and the history missed every record after
  it. Such a line, and one that is not a record, is now skipped and counted in the log, and a read
  error or an unreadable file is logged. (gateway)
