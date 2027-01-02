---
section: Added
---

- **The Muse family in the Linux installer and its updater.** `install.sh --family muse` (and the one-line
  install, `sh -s -- --family muse`) installs a node that serves Muse-Glimmer 1.5 30B: the Muse tier for the
  card (muse-small from 12 GB, muse-std from 16 GB, muse-big from 24 GB with its DFlash drafter), from the
  release's `-muse` bundles, whose llama.cpp the installer checks. The generated `node.json` announces the
  tier's own roles, and the family is kept in `/etc/aisathome-node/model-family`, so updates by hand, by the
  one-line install and by the updater keep it; the updater takes the family's bundle and model pins. Muse
  bundles name their family in `BUILD-INFO`. Qwen installs are unchanged. (node)
