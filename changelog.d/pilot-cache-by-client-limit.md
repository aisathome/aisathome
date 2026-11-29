---
section: Fixed
---

- **A BOINC pilot keeps its prompt cache within the BOINC client's memory limit.** It used the
  installer's cache, half the machine's RAM up to 16 GiB, and on a 32 GB machine at the client's
  50 % in-use limit it took the client's whole share, so the client stopped the volunteer's other
  projects' tasks. The pilot now reads the limit from the client's two memory preference files and
  keeps itself and its cache within half of it (about 4.8 GiB of cache on that machine);
  `--cache-ram` sets the cache instead. (node)
