---
section: Added
---

- **BOINC pilots for the Muse tiers.** The bridge can run the Muse tiers, each in its own app like the
  Qwen tiers. A muse-big work unit carries the model and its DFlash drafter as two files kept on the
  volunteer's disk, with a disk need raised to 21 GB. The job files pass the drafter to the pilot,
  which ignores it for tiers without one. Qwen work units are unchanged. A tier with no MD5 for a
  file, or a muse-big tier without its drafter, stops the bridge at start with the reason. (BOINC)
