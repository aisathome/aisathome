---
section: Added
---

- **An engine bundle for NVIDIA cards older than the RTX 30 series.** A release now also builds
  `aisathome-node-bundle-linux-amd64-cuda-old.tar.xz`: the same `llama-server`, compiled for compute
  capability 7.0, 7.5 and 8.0 (Tesla V100, TITAN RTX and Quadro RTX, A100), which the first bundle
  has no code for. `boinc/app-version.sh` pairs it with the new plan classes `cuda_big_old` and
  `cuda_std_old`, and the bridge's host report counts such a card once the project has those plan
  classes and an app version for them. The bundle for RTX 30, 40 and 50 cards is built from the
  same inputs as before and stays the same size. No such card has run a task yet: the speed floor of
  12 tokens/s applies to them as to every card. (node)
- **The installer names the cards its bundle was built for.** A card of another generation was told
  "RTX 30, 40 and 50 series" whatever the bundle held; the message now follows the bundle's
  `BUILD-INFO`. (node)
