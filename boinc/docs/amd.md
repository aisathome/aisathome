# AMD cards

Part of [BOINC pilot app](../README.md).

Released as a normal app version since 1.13; before that only hosts that had chosen test applications
got it. It is new. One card has passed the speed test in a real task so far: a Radeon Pro VII on Linux,
18.6 tokens/s against the floor of 12, and it served requests for the whole task. AMD cards have since
passed on Windows too, with validated tasks. One Windows result to know: an RX 9070 XT measured far
below the floor, with part of the engine's memory in the machine's RAM while other programs held memory
on the card. The installed node (`install.sh`, the Windows
installer) still supports NVIDIA cards only.

AMD cards run the same apps, work units and model
files under their own plan classes, `amd_big` (24 GB) and `amd_std` (16 GB); the app version's engine
bundle is the Vulkan one (release assets `aisathome-node-bundle-linux-amd64-vulkan.tar.xz` and
`-windows-amd64-vulkan.tar.xz`: upstream's pinned Vulkan build), and `app-version.sh` refuses any other
pairing. The wrapper, the node and the job files are the same: Vulkan ignores `CUDA_VISIBLE_DEVICES`,
and the pilot finds the card itself (integrated graphics are left out). Of several identical AMD cards it
takes the one at the number the client assigned (`$GPU_DEVICE_NUM`, which `job.xml` puts in that variable), so
two tasks do not share one (the number wraps around where the client counts integrated graphics too); but
OpenCL's order, which BOINC counts in, may not be Vulkan's, so another project's task on "the other" card can
land on the same one. AMD cards that differ are refused.

- **The plan classes' names must contain `amd`**: BOINC's scheduler takes the GPU type an app version
  needs from its plan class's name (`plan_class_to_proc_type`), and one it does not know counts as a CPU's.
- **They need `min_gpu_peak_flops`.** Integrated graphics report the machine's RAM as their memory, so
  `min_gpu_ram_mb` alone lets them in.
- **BOINC finds AMD cards through OpenCL**: without an OpenCL driver (on Linux often a package of its
  own) the client reports none. It reports the best GPU of the type, so integrated graphics with much
  RAM can hide a card; `<ignore_ati_dev>` in `cc_config.xml`, or turning them off, shows it.
- **On Linux the Vulkan loader (`libvulkan.so.1`) is the machine's**, with the AMD driver.
- **A slow card explains itself in the task's log** (stderr, on the result page), around the speed test:
  - `vulkan driver`: what the engine found. `matrix_cores=none`, `int_dot=0` or `fp16=0` means a fast path
    is missing, which slows the prompt most.
  - `engine memory`: where the engine asked for its buffers. About 640 MiB in the machine's RAM is normal
    (the token embeddings and transfer buffers).
  - `gpu use during the speed test`: what the operating system counted. On Windows, per process: much
    `engine_ram_mib` means that Windows moved the model out of the card's memory, which the engine does not
    see; `others_busy_pct` and `others_vram_mib` are other programs'. On Linux, per card: `ram_used_mib`,
    `busy_before_pct` (other programs: the engine is idle then) and the clock, `core_mhz`; with `amd_cards`
    (several), they are those of the card whose memory is used most, which may be another task's. Windows has no
    counter for the clock.
  - `gpu memory offered to a new process`, before and after: the driver's estimate, which may count memory
    that the engine already fills.
  - `short prompt`: the speed after 256 tokens. A card that is slow there too is slow at everything, not at
    long prompts.
