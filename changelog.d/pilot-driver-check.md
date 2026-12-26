---
section: Added
---

- **The BOINC pilot checks the NVIDIA driver before the model loads.** BOINC's scheduler skips a
  plan class's driver minimum for a host whose client reports no driver version, so such a host
  could get a task whose engine then failed with no word of the driver. The pilot now reads the
  driver from `nvidia-smi` and the card's compute capability from the engine's own listing of the
  card it was assigned, and checks them against the engine bundle's `BUILD-INFO` (every CUDA
  bundle, Linux and Windows): below the minimum, for example 551.78 for a card older than the RTX
  30 series on Windows, the task ends with the reason `driver`, a message that names the driver
  found and the one needed and how to update it, and is postponed for 6 hours. A driver it cannot
  read changes nothing. (node)
