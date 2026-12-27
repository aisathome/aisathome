# NVIDIA cards older than the RTX 30 series

Part of [BOINC pilot app](../README.md).

Status: released for Linux, where these cards get tasks today. The Windows app versions described
below are not released yet.

The first CUDA bundle has code for compute capability 8.6, 8.9 and 12.0 only, and a card of another
generation cannot run it: the engine fails at its first kernel. Cards of compute capability 7.0
(Tesla V100, TITAN V), 7.5 (TITAN RTX, Quadro RTX, RTX 20, T4) and 8.0 (A100, A30) get their own
plan classes in the same two apps: `cuda_big_old` (24 GB) and `cuda_std_old` (16 GB) on Linux,
`cuda_big_old_win` and `cuda_std_old_win` on Windows (below: a plan class has one driver minimum, and
the two platforms' engines need different ones). On Linux
their app versions take a second bundle, `aisathome-node-bundle-linux-amd64-cuda-old.tar.xz`: the
same llama.cpp commit, built by the same script in the same CUDA 12.8 image with
`CUDA_ARCHS="70-real;75-real;80-real"`, in the same layout. `app-version.sh` refuses any other
pairing, by the bundle's name and by the compute capabilities in its `BUILD-INFO`. Nothing changes
for the other plan classes: their bundle is built from the same inputs as before and has the same
files, and no host of theirs downloads the second one.

```sh
boinc/app-version.sh --version 1.14 --app pilot_std --plan-class cuda_std_old \
  --wrapper ~/.cache/aisathome-boinc/wrapper/26019-static/wrapper_26019_x86_64-pc-linux-gnu \
  --node aisathome-node-linux-amd64 --bundle aisathome-node-bundle-linux-amd64-cuda-old.tar.xz --out <dir>
```

- **The project's plan classes** must keep the two kinds of card apart, because BOINC gives a host the
  app version of any plan class it passes: `min_nvidia_compcap` 700 and `max_nvidia_compcap` 800 for
  the two new ones (the existing ones start at 806), the same memory minimums as the other tiers, and
  the first bundle's driver minimum (52560: no PTX, so CUDA 12's minor version compatibility holds).
  The bridge's host report reads the same file: with these plan classes and a released app version, a
  V100, a TITAN RTX or an A100 counts as a host that could run a pilot; without them, and for a
  Tesla T4 (15 GiB) or an RTX 2080 Ti (11 GB), nothing changes.
- **Speed is unknown.** The floor is the same 12 tokens/s after a 32,000-token prompt, measured in the
  task; a card below it ends as any slow card does (the task is postponed with its reason). No such
  card has run a task yet.
- **On Windows** these cards take the one Windows CUDA bundle unchanged: upstream's build has
  PTX from compute capability 5.0 up, which the driver compiles at the engine's first start, and that
  needs a driver of the build's own CUDA version (551.78 or newer: `min_driver_ptx` in the bundle's
  `BUILD-INFO`, from `node/setup` `WindowsCUDA124`). The scheduler takes the first plan class of a
  name and a plan class has one driver minimum, so the Windows app versions have plan classes of
  their own, `cuda_big_old_win` and `cuda_std_old_win`: the same `min_nvidia_compcap` 700,
  `max_nvidia_compcap` 800 and memory minimums as Linux's, and `min_driver_version` 55178. Linux
  hosts keep 52560, and no Windows host with an older driver downloads an engine it cannot start.
  `app-version.sh` refuses `cuda_*_old` for Windows and `cuda_*_old_win` for Linux, and prints the
  `min_driver_version` the plan class needs, read from the bundle. The bridge's host report holds a
  host to the plan classes that have an app version for its platform. No card has run this path.
  BOINC's scheduler skips a plan class's driver minimum for a host whose client reports no driver
  version (0), so such a host may still get a task, on Linux as on Windows. The pilot then checks the
  driver itself before the model loads (above): below the bundle's minimum for the card it ends with
  the reason `driver` and a message that names the driver found and the one needed, and the task is
  postponed, instead of an engine that fails at its start or its first kernel. No such card has run
  this check.

  ```sh
  boinc/app-version.sh --platform windows_x86_64 --version 1.14 --app pilot_std --plan-class cuda_std_old_win \
    --wrapper ~/.cache/aisathome-boinc/wrapper/26019-windows/wrapper_26019_windows_x86_x64.exe \
    --node aisathome-node-windows-amd64.exe --bundle aisathome-node-bundle-windows-amd64.tar.xz --out <dir>
  ```
- **The model check's references** were recorded on RTX 40 cards. Another generation runs other
  kernel code and may round differently; whether its answers stay within the check's limits is not
  measured.
