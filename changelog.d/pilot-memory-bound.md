---
section: Fixed
---

- **A BOINC pilot declares the memory it uses.** The work unit's `rsc_memory_bound` goes from 4 GB,
  less than any pilot holds, to 6 GiB, and the pilot keeps its prompt cache to 3 GiB (its own
  3 GiB plus the cache stay within the bound), whatever the client's limit or `--cache-ram` says.
  8 GB hosts still get work, and a 16 GB machine can start a pilot while in use; machines with
  24 GB or more keep a 3 GiB cache instead of up to 4.8 GiB. (boinc)
