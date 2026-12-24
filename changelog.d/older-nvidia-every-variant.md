---
section: Added
---

- **NVIDIA cards older than the RTX 30 series in every way of running a node.** Cards of compute
  capability 7.0, 7.5 and 8.0 with 16 GB or more (Tesla V100, TITAN RTX, Quadro RTX, A100) were
  taken by the Linux BOINC app versions only. Now the one-line install (`node.sh`) takes the
  bundle for the machine's card, `aisathome-node-bundle-linux-amd64-cuda-old.tar.xz` for these,
  and again at every update; each bundle's installer names the other bundle to a card of the
  other kind. A machine with cards of both kinds is refused before anything is downloaded. On
  Windows the installer and the BOINC app run them with the one Windows engine, from PTX, which
  needs NVIDIA driver 551.61 or newer: the setup says so, and the BOINC app versions get plan
  classes of their own, `cuda_big_old_win` and `cuda_std_old_win`, with that driver minimum
  (`boinc/app-version.sh` refuses `cuda_*_old` for Windows). None of these cards has run a node
  yet; the speed floor of 12 tokens/s applies to them as to every card. (node)
- **The bridge's host report holds a host to its own platform's driver minimum.** A host whose
  card fits plan classes of several platforms was measured against all of them, so its reason
  could be another platform's. (bridge)
