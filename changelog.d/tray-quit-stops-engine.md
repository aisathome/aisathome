---
section: Changed
---

- **Quitting the Windows tray asks whether to stop the engine too.** **Quit tray** in the tray menu
  used to close the icon and leave the node running, so the GPU stayed busy with no icon to stop it.
  Now **Quit...** asks, as BOINC Manager does on exit: Yes (the default) stops the engine, which
  frees the GPU, then closes the icon; No closes the icon and the node keeps running; Cancel keeps
  it. When the engine cannot be stopped the tray says why and stays. The installer's `aisathome-tray
  -quit` still closes the tray without asking. (node)
