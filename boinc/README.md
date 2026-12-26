# BOINC pilot app

The node agent as a BOINC application. A volunteer attaches the AIs@home BOINC project in the
BOINC client they already run; the client then runs **pilots**: tasks that serve model calls for
the gateway for up to 4 hours and then end. Status: first version, not yet published on the
project. Linux (`x86_64-pc-linux-gnu`) and Windows (`windows_x86_64`, below) take the same pilot;
what differs on Windows is in [Windows](#windows).

## How a pilot runs

BOINC's stock `wrapper` is the app's main program. It reads `job.xml` and runs one task,
`aisathome-node pilot` (package `node/pilot`), which:

- unpacks the node's Linux bundle (llama-server and its CUDA libraries), or on Windows the Windows
  engine bundle, once into the project folder, in Go (no `tar` or `xz` program needed);
- checks the model file against the SHA-256 in `node/setup/tiers.json` of the tier it may serve
  (with `--tier auto`, any tier whose file has its size), before anything of the engine runs, even
  `--list-devices` below: the client checks the sticky file only against the work unit's MD5, which
  comes from the project's server, not from the signed app version. A file of another size or
  SHA-256, or one that changes while it is hashed, ends the task with the reason `engine` and exit
  1, without connecting. Hashing 13-14 GB takes about half a minute (a few times that from a hard
  disk), so a match is remembered in `model-checks.json` in the engine folder for that file (its
  path, size, modification time, inode and inode change time, or on Windows volume, file index
  and change time) and that SHA-256: later tasks on the same sticky file skip the hash, and a file
  that changed in any of these is hashed again. The change time is what catches a file written in
  place with its modification time set back (no system call sets the ctime back); the cost is an
  extra hash after a harmless chmod or hard link;
- picks its tier (`--tier auto` in `job.xml`): the tier whose model file the task brought (each
  tier has its own file, `node/setup` Tiers: UD-Q3_K_XL for the standard tier, UD-IQ4_XS for the
  big one);
- checks the card as the engine sees it: `llama-server --list-devices` with the task's
  environment, so on the GPU the client assigned (`CUDA_VISIBLE_DEVICES=$GPU_DEVICE_NUM`). It
  refuses a card smaller than the tier (the big tier's file on a 16 GB card) or one with less free
  memory than the tier needs (the installer's numbers: 14,300 MiB for the standard tier, 18,500 for
  the big one), and exits 1 without connecting;
- starts llama-server itself with the node's settings for that tier, on a free local port, and
  answers under the tier's model name and context (`qwen3.8-27b-q3` with 81,920 tokens on the
  standard tier, `qwen3.8-27b` with 196,608 on the big one);
- gives llama-server an API key of its own, new for each run (`--api-key-file`, a file
  `engine.key` in the task's folder that only its owner may read, removed when the pilot ends) and
  sends it on every request to the engine. llama-server then answers only `/health` without it
  (checked against the pinned build, b12774): `/slots`, `/metrics`, `/props`, the model list and
  the completions need the key, so the machine's other users and programs, which can reach
  127.0.0.1 too, can neither use the engine nor read what it is working on;
- runs llama-server confined (`engine.LlamaSandbox`): with `no_new_privs` (no setuid program or
  file capability raises what it may do) and, where the kernel has Landlock (Linux 5.13 and later,
  when enabled), reaching only its bundle's `bin/` and `lib/` and the system's libraries (to run),
  the model file, its key file, `/proc`, `/sys` and the loader's cache (to read), its own threads'
  files in `/proc` (to write: below), the NVIDIA driver's device files (`/dev/nvidia*`,
  `/dev/nvidia-caps`; what CUDA opened in a trace) with `/dev/null`, `/dev/zero`, `/dev/full`,
  `/dev/random` and `/dev/urandom` (not the rest of `/dev`, nor `/dev/shm`), and a scratch folder
  `engine-tmp` in the task's folder (`TMPDIR`, emptied for each run, the only place it may create
  files).
  - **Vulkan engines:** a bundle whose `BUILD-INFO` says `backend=vulkan` (AMD cards) gets the
    kernel's render nodes (`/dev/dri/renderD*`) instead of NVIDIA's files,
    and may list `/dev/dri` and read `/etc/vulkan` and `/etc/drirc`. Tested with Mesa's software driver
    (`TestLlamaServerSandboxed`, `AISATHOME_VULKAN_DEVICE`); on a real card, a Radeon Pro VII has run a
    full task on Linux.
  - **Launcher:** the pilot starts the engine through itself (`aisathome-node engine-exec`, its
    own executable): that process confines itself and then executes llama-server in place, so the
    engine keeps its pid. The pilot itself is never confined.
  - **Own threads:** NVIDIA's driver (580; 530 does not) names its helper threads in `cuInit` by
    writing `/proc/self/task/<tid>/comm`, opened with `O_TRUNC`; refused, CUDA does not start
    (`ggml_cuda_init: failed to initialize CUDA: OS call failed or operation not supported on this
    OS`) and llama-server runs on the CPU. The launcher allows writing and truncating (not creating
    or removing) below its own `/proc/<pid>/task` only, which exists only once the engine's
    process does. The rest of `/proc` stays read-only: not another process's files, not
    `/proc/sys` (which an engine running as root could otherwise write).
  - **Truncation:** Landlock controls it only from ABI 3 (Linux 6.2). Before that, a seccomp filter
    refuses `truncate(2)` and read-only opens with `O_TRUNC` (which would let it empty the model
    file), and with them `openat2` and `io_uring_setup`.
  - **Network:** from ABI 4 (Linux 6.7) it may bind no TCP port but its own and open no TCP
    connection (Landlock checks ports, not addresses; `--host 127.0.0.1` keeps it on loopback).
    Those rules cover plain TCP sockets, which llama-server uses, but not MPTCP or UDP sockets.
  - **Signals:** from ABI 6 (Linux 6.12) it can signal no process outside its sandbox (the BOINC
    client, the pilot, other tasks).
  - **Why:** llama-server holds the model's output and parses what people send; a flaw in it then
    reaches neither the volunteer's files nor the BOINC client's folder (account keys) nor the
    project folder (other tasks' credentials).
  - **Failure:** the sandbox fails closed. On a kernel with Landlock, an engine whose sandbox
    cannot be applied in full does not start, and after three tries the task ends with `engine`
    and the reason. Only a kernel without Landlock runs the engine with `no_new_privs` alone. The
    pilot's log says once what applied (`engine sandbox`).
  - **Outside the sandbox:** the card's listing (`--list-devices`, above). The first CUDA program
    after a boot may have the driver load its modules through `nvidia-modprobe`, a setuid program
    that `no_new_privs` would stop. The listing then runs again in the sandbox: when the card is
    not listed there, the task ends at once with the reason `no_gpu` (the pilot exits 3, or 0 if
    the task served before), rather than after an hour of a failed speed test on the CPU; when the
    listing cannot run there at all (the sandbox, a timeout), with the reason `sandbox` and the
    error. The stock wrapper reports any failing exit as its own (195), so the reason is told
    apart in the pilot's log (stderr) and `summary.json`, not by the result's exit status.
  - **By hand:** a `--llama-server` given by hand (not the bundle) may run only that program and a
    `lib/` beside its `bin/`.
  - **Tested** with the pinned build (b12774) on an RTX 4090 under Landlock ABI 1 (Linux 5.15),
    with the seccomp guard: the card is listed and the model served from it at GPU speed; and on
    an RTX 4080 SUPER with driver 580 in a container under Landlock ABI 4 (Linux 6.8);
  - **GPU check:** a new driver can need something new from the sandbox. Before an app version
    ships, and on a new driver branch, run the real engine in its sandbox on a GPU host as the
    pilot does: `CUDA_VISIBLE_DEVICES=0 AISATHOME_LLAMA_SERVER=<bundle>/bin/llama-server
    AISATHOME_LLAMA_LIB=<bundle>/lib AISATHOME_SMOKE_MODEL=<model.gguf> go test -count=1 -v -run
    '^TestLlamaServerSandboxed$' ./node/engine/` (or the test binary, `go test -c`, copied to the
    host). The card must be listed in the sandbox, and the serving engine must hold the model in
    GPU memory (`nvidia-smi`); `LLAMA_ARG_*` variables are cleared for it;
- checks the NVIDIA driver against what its engine bundle needs (`BUILD-INFO`: `min_driver` for every
  card, `min_driver_ptx` for cards the Windows bundle runs from PTX, `min_driver_cc12` for RTX 50
  cards), before the model loads, because the plan class's driver minimum does not always hold (below,
  under "NVIDIA cards older than the RTX 30 series"). The driver comes from `nvidia-smi`, one for the
  machine; the card's compute capability from the engine's own listing, which sees only the card the
  client assigned (`CUDA_VISIBLE_DEVICES`, in CUDA's order, not `nvidia-smi`'s), else from `nvidia-smi`
  when every card of the machine has the same one, else only `min_driver` is checked. A driver below
  the minimum, or a card the engine has no code for, ends the task with the reason `driver` without
  connecting, and the volunteer's message names the driver found and the one needed; the task is
  postponed for 6 hours where the client allows it, as a slow card's is. A driver it cannot read (no
  `nvidia-smi`, output it cannot parse) and a bundle without `min_driver` are logged and change
  nothing;
- runs the installer's speed test before it connects, since no installer ran on the machine: at
  least 12 tokens/s after a 32,000-token prompt (`--min-tps`; 0 measures and never refuses).
  Below the floor it ends with the reason `slow` without connecting, and not as an error where the
  client allows it ("A card below the speed floor", under "Open"). A pass is remembered for 7
  days per card, tier and engine bundle in `speed-checks.json` in the engine folder, so a task the
  client restarts, and the next tasks on the same card, start serving at once. A refusal is
  remembered there too, for 6 hours and for that card only (the BOINC device it was given): the
  next tasks on it end with `slow` at once, before they load the model, rather than spend minutes
  of the GPU on a test that fails again (at 3 tokens/s the prompt alone takes over 3 minutes).
  After 6 hours, or once the volunteer deletes the file, the card is tested again;
- keeps llama-server's prompt cache in RAM (`--cache-ram`) within the BOINC client's memory limit,
  not the machine's RAM: the client lets all its tasks together use a share of the RAM (by default
  50 % while the computer is in use, 90 % while it is not; the volunteer's computing preferences),
  and a pilot with the installer's cache (half the RAM, up to 16 GiB) filled all of it on a 32 GB
  machine, so the client stopped the volunteer's other projects' tasks. The pilot reads the lower of
  the two limits from the client's `global_prefs.xml` and `global_prefs_override.xml` (the client's
  data folder, two levels above the task's slot folder, or `--boinc-dir`; it reads no other file of
  the client's) and keeps itself, about 3 GiB without the cache, and the cache within half of it,
  and never above 3 GiB: about 0.9 GiB of cache on a 16 GB machine with the defaults, 3 GiB from
  about 24 GB on, none when less than 512 MiB would be left. `--cache-ram` sets it in MiB instead
  (0: none), for example from the volunteer's `app_config.xml` (`job.xml` appends its command
  line), within the same 3 GiB cap;
- declares what it really uses: the work unit's `rsc_memory_bound` is 6 GiB (6442450944 bytes),
  the pilot's 3 GiB and the largest cache it ever starts the engine with (a test keeps the two
  together). The project's scheduler sends a work unit only to a host whose usable RAM (the RAM
  times the client's higher limit, 90 % by default) is at least the bound, so 8 GB hosts still
  qualify; the client, before it has seen the app version run, starts a task only while the
  bound fits under its current limit, which on a 16 GB machine (about 7.8 GiB at the default
  50 % while in use) it does. The bound was 4 GB, below what any pilot holds, and the cache could
  reach 16 GiB, so the client's first estimate was too low and the declared number meant nothing;
  raising the bound to cover a 16 GiB cache instead (19 GiB) would have kept every 16 GB machine
  out. The cost: machines with 24 GB or more keep a 3 GiB cache (two or three agent
  conversations) rather than up to 4.8 GiB with the defaults;
- declares a runtime the client can plan with: the work unit's `rsc_fpops_est` is 1.4e14. The
  client estimates a task's runtime as `rsc_fpops_est` divided by the app version's projected
  FLOPS, which the scheduler, until it has elapsed-time statistics for the host, sets from the
  host's CPU benchmark (about 11 times its per-core `p_fpops`), not the GPU, for both tiers alike.
  The estimate is then at most the pilot's 4 hours on any host whose CPU benchmark is at least the
  client's default 1e9 (3.5 hours at 1e9, about 40 minutes at a typical 5e9); once it runs, the
  pilot's fraction done corrects it, and after 10 results the scheduler goes by the host's real elapsed times. The value was 5e17, which
  the client turned into 526 days on a 2-day deadline: enough to run the task ahead of the
  volunteer's other projects' GPU work (deadline panic) and to skew their work fetch, and the
  scheduler refused the task to any host with GPU work queued. Such hosts now get pilots too; one
  that holds the task behind other work for 2 hours has it cancelled by the bridge (below), but a
  new project has the client's highest priority, so it often starts at the client's next
  rescheduling (hourly by default).
  `rsc_fpops_bound` goes from 1e19 to 1e22, so the client's time limit (`rsc_fpops_bound` over the
  same FLOPS) stays days above a pilot's run, also while the scheduler's statistics still come
  from work units with the old estimate.
  The template's comment has the formulas, and a test checks both values;
- connects to the gateway that its app version's `job.xml` names (never one from the work unit)
  over the node WebSocket, with the credential the work unit carries;
- ends after 4 hours (it pauses, lets requests in flight finish, then exits 0), after 30 minutes
  with no request routed to it (exit 0; the gateway's model check sends no probe to a pilot that
  has had no other request for 10 minutes, `model_check.pilot_idle_seconds`, so probes do not keep
  an idle pilot running), or when the engine keeps failing (exit 1, which BOINC
  reports as an error; exit 0 once the task has served an answer, in this run or an earlier run
  of the same task, so that BOINC validates the result and the work served earns its credit: a
  file next to the checkpoint, `pilot_checkpoint.served`, records it across runs);
- on SIGTERM (the client quits or preempts the task; the wrapper kills it 10 s later) pauses at
  once, so the gateway routes nothing new to it (a request already on its way is refused and the
  gateway retries it elsewhere), lets requests in flight finish for 5.5 s, then closes the
  connection and stops the engine, within 8 s (`--stop-budget`, below). When the wrapper is gone
  without a SIGTERM (the client killed it), it stops at once;
- closes the connection with its reason (`pilot: time`, `idle`, `sigterm` or `engine`) and writes
  a small summary as the task's output file (with its tier and, when it ran one, the speed test);
- reports a checkpoint only when it has been idle for 5 minutes past one of the client's
  60-minute rotation boundaries, so a busy pilot keeps the GPU and an idle one lets the client
  run the volunteer's other projects;
- reports the fraction done as elapsed time over 4 hours.

**How long a stop may take.** The client asks a GPU task to quit whenever it suspends or preempts
it (the volunteer's activity or a suspend, another project's deadline; a GPU task is always
removed from memory) and when the client exits, and kills it if it is still there 60 s later
(`QUIT_TIMEOUT` in the client's `client_state.h`). The stock wrapper polls the client every second;
on a quit it sends the task SIGTERM and kills the task and everything it started 10 s later
(`kill_descendants` in BOINC's `lib/proc_control.cpp`), with no setting to change that. So the
pilot's stop budget is 8 s and answers in flight get 5.5 s of it: enough for a short answer, not for
a 700-token one (about 16 s on a 3090). `--stop-budget` (at most 50 s, under the client's 60 s)
gives answers all of the budget but 2.5 s; raising it is only safe with a wrapper whose wait before
the kill is longer than the budget, set together in the same app version (`job.xml`'s command
line, or a host's `app_config.xml`).

**It never opens BOINC's `init_data.xml`**, which holds the volunteer's account key, and it logs
neither that key nor the credential. A test runs the pilot in a task folder with an
`init_data.xml` and checks that the key reaches neither the gateway nor the log nor the output.

**The credential is a file, and its name stays private.** The wrapper prints the task's command
line to stderr, and BOINC shows each result's stderr on the project's public result page. The
work unit's command line carries only the tier; the credential comes as a per-work-unit
input file with an unguessable name. Input files are plain HTTP downloads at a URL derived from
that name, so the name must not appear either: `job.xml` passes the logical name (`credential`)
rather than `boinc_resolve(credential)`, which the wrapper would print resolved, and the pilot
follows BOINC's soft-link file itself and names no file in its errors. The pilot's own log
(stderr) holds no secrets for the same reason; llama-server's output goes to `engine.log` in the
task folder, which is not uploaded. When the engine ends before the pilot connected (a start that
fails), the pilot logs its last lines (at most 20, 2 KiB) as `engine output`, each absolute path
cut to its last element: the slot folder is deleted with the task, so they are the only account of
why that reaches the project. Once the pilot has connected the engine's output stays out of the
log, because it may tell of requests.

**What a work unit can make the pilot read and send.** A work unit is not signed, and its input
files can be anything its maker chose. So the pilot follows a link to the credential (BOINC's
soft-link file, or a symlink) only to a file inside the project folder (`--project-dir
$PROJECT_DIR` in `job.xml`), after resolving every symlink on the way, and reads it through a
handle rooted there; a link elsewhere ends the task with `engine`, exit 1. It then takes the
file's content only if it is exactly a pilot credential as the gateway issues it
(`pc-<12 hex digits>.<43 base64url characters>`, at most 4 KB read): anything else is refused
before it dials, so no other file's content can reach an `Authorization` header, and the error
quotes nothing of it. A test work unit made by hand needs a pilot credential too (the connector
API makes one), not an account's node token.

**The task's environment is only `job.xml`'s `<setenv>` entries.** On Linux the wrapper starts
the task with those variables instead of its own environment, so `job.xml` sets `PATH` next to
`CUDA_VISIBLE_DEVICES`, and the pilot runs no helper program to unpack the bundle.

## Files

| File | What |
|---|---|
| `job.xml` | the wrapper's job file (part of the app version; the same for both production apps): the production gateway |
| `job-staging.xml` | the same job file with the staging gateway, for the staging apps' app versions (`app-version.sh --staging`) |
| `job-windows.xml`, `job-windows-staging.xml` | the same two job files for the Windows app versions (`app-version.sh --platform windows_x86_64`): the project folder taken from the model's (`--project-dir-of-model`: no absolute path on the command line, which BOINC shows publicly), and no `PATH` |
| `templates/pilot_in.xml` | input template: file 0 the model, a remote sticky file from its pinned Hugging Face URL (`create_work --remote_file URL NBYTES MD5`, open name `model.gguf`); file 1 the credential (open name `credential`); one result, no quorum, 2-day deadline, 6 GiB memory bound, a runtime estimate of at most 4 hours (above) |
| `templates/pilot_out.xml` | output template: the summary (`summary.json`, at most 64 KB) |
| `app-version.sh` | lays out one app version for a project's `apps/` folder, unsigned |
| `wrapper/` | builds the app's main program, BOINC's stock wrapper, reproducibly with libzip linked in, and tests it in clean distro images (below); `fetch-windows.sh` fetches BOINC's own Windows wrapper, pinned |
| `bridge/` | the bridge between the project and a gateway (below) |
| `validator/` | the pilot app's validator, which grants the bridge's credit, and its grant program for results never reported (below) |

A work unit's command line is `--passthrough_child`, and from a bridge with tiers `--passthrough_child --tier <tier>`.
The command line goes to the wrapper, which refuses options it does not know; it hands what
follows `--passthrough_child` to the task (`<append_cmdline_args/>` in `job.xml`), followed by the
volunteer's `app_config.xml` `<cmdline>` (which is how a volunteer sets `--cache-ram`; that is why
`<append_cmdline_args/>` stays, and why every work unit carries `--passthrough_child`).

**The gateway is the app version's.** `job.xml` names the production gateway
(`wss://api.aisathome.org/v1/node/connect`), and `job-staging.xml` the staging one; each is part of
a signed app version, so whoever controls the project's server, its database or the bridge's host
cannot point pilots at a gateway of their own (which would receive the credential, the people's
requests and the pilot's answers). Staging therefore has its own apps (for example `pilot_staging`
and `pilot_std_staging`, with the same plan classes) whose app versions take `job-staging.xml`, and
the staging bridge's `tiers` name those apps: a work unit picks its app, never its app version, so
staging and production must never share an app.

**A work unit may set only `--tier` and `--cache-ram`.** `job.xml`'s command line
ends with `--work-unit`, and the wrapper appends the work unit's arguments (and the volunteer's
`app_config.xml` `<cmdline>`) after it. `job.xml` is part of the signed app version; the work unit
comes from the project's server, which signs nothing. So the pilot takes after `--work-unit` only
the tier (one of the signed tier table's, whose pinned SHA-256 the model file must then have) and
the prompt cache's size (capped, below). Any other argument there, such as `--gateway` with another
URL, `--llama-server`, `--engine-archive`, `--engine-dir`, `--model`, `--project-dir`,
`--engine-log` or `--boinc-dir`, makes the pilot exit 2 before it starts anything: the gateway, the
engine, the model and the bundle are always the app version's own and the task's pinned model. A
`--gateway` that repeats the job file's own URL exactly is let through, because work units made
before the bridge stopped sending it carry it; it changes nothing.

**Changing over.** App versions before 1.04 have no gateway in `job.xml` and need it from the
work unit. The bridge's `pilot_gateway` (legacy) keeps putting it there: set it while such app
versions can still be sent, and remove it once they are deprecated. A 1.04 pilot accepts it,
because it is the same URL.

## AMD cards

Released as a normal app version since 1.13; before that only hosts that had chosen test applications
got it. It is new. One card has passed the speed test in a real task so far: a Radeon Pro VII on Linux,
18.6 tokens/s against the floor of 12, and it served requests for the whole task. None has passed on
Windows yet: an RX 9070 XT measured far below the floor there, with part of the engine's memory in the
machine's RAM while other programs held memory on the card. The installed node (`install.sh`, the Windows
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

## NVIDIA cards older than the RTX 30 series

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

## Windows

The Windows app versions (platform `windows_x86_64`, the same apps and plan classes) take four
files as the Linux ones do: BOINC's prebuilt Windows wrapper at the same tag (`wrapper/26019`; it
links its runtime statically, so unlike the Linux one it is not rebuilt: `wrapper/fetch-windows.sh`
fetches it and checks `wrapper/expected-windows.sha256`), the node built for `windows/amd64`,
`job-windows.xml` (or `job-windows-staging.xml`), and the Windows engine bundle
`aisathome-node-bundle-windows-amd64.tar.xz` (a release asset: `bin/` with the pinned upstream
llama.cpp Windows CUDA 12.4 build that the Windows installer ships, `llama-server.exe` beside its
DLLs and the CUDA runtime; `BUILD-INFO`; the licences). The programs' physical names end in `.exe`.

```sh
boinc/wrapper/fetch-windows.sh          # ~/.cache/aisathome-boinc/wrapper/26019-windows
boinc/app-version.sh --platform windows_x86_64 --version 1.05 --app pilot --plan-class cuda_big --beta \
  --wrapper ~/.cache/aisathome-boinc/wrapper/26019-windows/wrapper_26019_windows_x86_x64.exe \
  --node aisathome-node-windows-amd64.exe --bundle aisathome-node-bundle-windows-amd64.tar.xz --out <dir>
```

The engine build has native code for compute capability 8.6 and 8.9 and PTX that RTX 50 cards
(12.0) compile at the first start (`node/setup` `WindowsCUDA124`), so the same plan classes apply:
CUDA 12.0 and BOINC's driver minimum let in every Windows driver that runs it on RTX 30 and 40
cards, and every driver that knows an RTX 50 card is newer than the 570.65 that its PTX needs.

What is different on Windows:

- **No drain.** BOINC's Windows wrapper sends no SIGTERM: on a quit (the volunteer's activity,
  another project's deadline, a suspend, the client's exit) and at `<time_limit>` it ends the
  pilot and the engine with `TerminateProcess` at once (`kill_descendants` in BOINC's
  `lib/proc_control.cpp`). Requests in flight are cut; the gateway sees the connection drop at
  once (Windows resets the pilot's sockets) and retries them on another node, as after any lost
  connection. So the pilot writes its served marker at its first answer rather than at its end:
  a later run of the task still exits 0 after an engine failure. The time limit and the idle exit
  are the pilot's own and end it cleanly, as on Linux. A drain on Windows needs either the
  client's shared-memory messages, which the pilot can reach only through `init_data.xml` (which
  it never opens: the segment's name is there), or a wrapper that asks before it kills.
- **The environment.** The wrapper starts the task with `job.xml`'s `<setenv>` entries alone, so
  without `SystemRoot`, and Winsock cannot load its providers without it: the pilot sets
  `SystemRoot` and `windir` from the system before anything else (and the engine inherits them).
  `job-windows.xml` sets no `PATH`: Windows finds llama-server's DLLs beside it.
- **The wrapper's end.** Windows never gives an orphan a new parent, so the pilot holds a handle
  on the wrapper's process from its start and stops when it has ended.
- **The engine's sandbox** (`node/engine` `sandbox_windows.go`) replaces no_new_privs and
  Landlock with what an unprivileged program can do on Windows: llama-server runs at **low
  integrity** (a copy of the pilot's token with a Low label), so it can write no file outside its
  scratch folder `engine-tmp` (labelled Low; `TEMP`, `TMP` and the CUDA cache point there), open
  no process of the pilot's or the client's for writing, and send no message to their windows;
  and in a **Job object** that holds that one process (it cannot start a program), without the
  clipboard, global atoms, others' window handles, desktops or system settings, and killed when
  the pilot ends however it ends. The secrets get a no-read-up label at Medium, so the engine
  cannot read them: the client's `init_data.xml` in the slot and its `account_*.xml` and
  `sched_request_*.xml` (account keys), its `gui_rpc_auth.cfg` (control of the client), and the
  credential file. That works where the volunteer's account may relabel them, which it normally
  may (not under a service install, whose task account cannot read them anyway); the log says
  how many. The labels stay after the task, harmless to programs at Medium. **What Linux has and
  Windows does not:** other reads are not limited (the engine can read what the volunteer's
  account can, other tasks' slots and the account file of a project attached after the start
  among them), nor is the network (it could open connections; Landlock ABI 4 stops TCP on Linux). Both need a
  flaw in llama-server first. An AppContainer would limit both; whether CUDA and an `AF_UNIX`
  socket work in one is untested. As on Linux, the card is listed
  again inside the sandbox before the model loads: a driver whose CUDA does not start at low
  integrity ends the task at once with `no_gpu`.
- **The engine listens on a Unix socket, not a port.** On Windows a loopback port is not
  exclusive: llama-server sets `SO_REUSEADDR` (upstream `server-http.cpp`), and Windows then lets a
  program of another account bind the same `127.0.0.1` port and take requests, with the key. So
  the pilot starts llama-server with `--host <scratch>\engine.sock` (Windows 10 1803 and later have
  `AF_UNIX`) and reaches it only through that socket. The scratch folder has a protected DACL with
  only the volunteer's account, so no other account can connect (that needs write access to the
  socket's file), bind its path or make a socket beside it; a path too long for a socket (107
  bytes) ends the pilot rather than falling back to a port. The Windows installer's node still uses
  port 8000 and has this gap.
- **The key file** is created with a protected DACL with only the pilot's user (Windows ignores
  the 0600 mode); a slot folder under `%ProgramData%\BOINC` may be readable by the machine's other
  users.
- **Files.** The model check remembers a file by volume, file index and change time. Windows does
  not let a file that another process holds open be replaced or removed: the speed cache's lock
  treats that as busy, and a fraction file that the wrapper is reading at that moment is written
  again 10 s later.
- **The public result page** shows the wrapper's command line. `job-windows.xml` puts no absolute
  path in it: the pilot takes the project folder from the model's path (`--project-dir-of-model`;
  BOINC keeps the model there, and `boinc_resolve` gives it relative to the slot) and the engine
  folder below it, so a BOINC data folder under the volunteer's profile (`C:\Users\<name>\...`)
  does not name them. The pilot's own log keeps only the last element of any path.

**GPU check** before a Windows app version ships, and on a new driver branch: on a Windows machine
with the card, the engine in its sandbox must list it and serve from it. Build the test binary
anywhere (`GOOS=windows GOARCH=amd64 go test -c -o engine-test.exe ./node/engine`), fetch the engine and a small
model (`go run ./node/packaging/windows/fetch-llama -out <dir> -smoke-model`), and run there, in
PowerShell: `$env:AISATHOME_LLAMA_SERVER='<dir>\llama\llama-server.exe';
$env:AISATHOME_SMOKE_MODEL='<dir>\smoke-model.gguf'; $env:AISATHOME_EXPECT_GPU='1';
$env:CUDA_VISIBLE_DEVICES='0'; .\engine-test.exe -test.run 'TestLlamaServerSmoke/sandboxed' -test.v`.
It fails when CUDA does not start at low integrity.

Tested without a GPU in CI on Windows Server 2025: the engine's sandbox (low integrity, the write,
spawn and hidden-file checks); the pinned llama-server in it on the CPU, serving over its Unix
socket with its key, no TCP port open, and a second account unable to connect to the socket, bind
its path or make one beside it; and the pilot's arguments, environment and network under BOINC's real Windows wrapper with a
project folder whose name has a space, and its time limit ending the task with no signal. Not yet:
CUDA at low integrity on an NVIDIA driver, and a real client (attach, download, quits).

## Two apps, one set of files

The project has one app per tier, because a work unit brings its model as an input file and its app
decides which hosts may get it: `pilot` for the big tier (cards with 24 GB, plan classes `cuda_big`
and `cuda_big_bw`) and `pilot_std` for the standard tier (16 GB cards, `cuda_std` and
`cuda_std_bw`), and for AMD cards `amd_big` and `amd_std`; for NVIDIA cards older than the RTX 30
series, `cuda_big_old` and `cuda_std_old` on Linux and `cuda_big_old_win` and `cuda_std_old_win` on
Windows ("NVIDIA cards older than the RTX 30 series", above). One bridge serves both apps, on one connector and one batch: it creates each tier's
work units in that tier's app, with that tier's model file. Never run one bridge per app on the same
connector: a bridge reconciles every pilot of its connector and would end the other's. BOINC's
plan classes have a minimum GPU memory but no maximum, so a 24 GB host may also get a `pilot_std`
task: it then serves the standard tier. The gateway offers work that the standard tier can do in both
apps (`docs/gateway.md`, "With `pilot_tiers`"), so a 24 GB host also finds `pilot` tasks for it. Both
apps' versions take the same four files (same physical names, signed once); the pilot finds its tier in
the model file.

## Making an app version

```sh
boinc/app-version.sh --version 1 --app pilot --plan-class cuda_big --beta \
  --wrapper ~/.cache/aisathome-boinc/wrapper/26019-static/wrapper_26019_x86_64-pc-linux-gnu \
  --node <aisathome-node built for linux/amd64> \
  --bundle aisathome-node-bundle-linux-amd64.tar.xz \
  --out <dir>
```

For a staging app add `--staging` (and `--app pilot_staging`, say): the version then takes
`job-staging.xml`, whose physical name differs, and the script prints the gateway it names.

The wrapper is the one `boinc/wrapper/build.sh` builds (below); the script says on stderr whether
the file given matches that build's pinned SHA-256, and lays out the version either way.
It writes `<dir>/<app>/1/x86_64-pc-linux-gnu__<plan class>/` (`--app` defaults to `pilot`) with
the four files, each named with the
start of its SHA-256 (a physical name in BOINC never changes content), and `version.xml`
(`is_wrapper`, `needs_network`, optionally `beta`). Every file must then be signed with the
project's code-signing key on an offline machine (BOINC's `sign_executable`, a `.sig` beside each
file); the key never goes on a server. The project's `update_versions` refuses unsigned files
when it has no private key.

The bundle runs on x86_64 Linux with an NVIDIA GPU of compute capability 8.6, 8.9 or 12.0 (RTX 30,
40 and 50 series) and a driver new enough for its CUDA 12 build; the project's plan class must
match (`scripts/build-llama.sh`). The big tier needs a card with about 23 GB of memory (a 24 GB
card), the standard tier one with 15.5 GB (a 16 GB card); compute capability 12.0 cards (RTX 50)
need a driver for CUDA 12.8, hence their own plan classes. Compute capability 7.0, 7.5 and 8.0 have
a bundle and plan classes of their own ("NVIDIA cards older than the RTX 30 series", above).

## The wrapper (`wrapper/`)

The app's main program is BOINC's stock wrapper at tag `wrapper/26019` (commit `a2729486`), built
from source because the prebuilt binary on BOINC's release page links `libzip.so.4` dynamically:
it fails to load (`libzip.so.4 => not found`) on a host without libzip, as on clean Ubuntu 22.04
and 24.04, Debian 12 and 13, Fedora and Arch, where the task would end before the pilot starts.
The build is the same source with zlib and libzip linked statically:

```sh
boinc/wrapper/build.sh [--no-cache] [out-dir]   # default ~/.cache/aisathome-boinc/wrapper/26019-static
boinc/wrapper/build.sh --verify <wrapper>       # compare a binary with the pin, no build
boinc/wrapper/test/run-tests.sh <wrapper> [image ...]
```

`build.sh` builds the image in `Dockerfile`, which only downloads pinned sources: `debian:buster`
by digest (the base of BOINC's own release build, frozen on archive.debian.org, so its gcc 8.3 and
glibc 2.28 cannot change), BOINC by tag checked against its commit, zlib 1.3.1 and libzip 1.11.4 by
SHA-256. It then compiles in `docker run --network none` (`build-inside.sh`): zlib and libzip as
static archives (libzip with deflate only: the wrapper's `<unzip_input>` and `<zip_output>` need
nothing else, and `job.xml` uses no zip at all), then BOINC's `api`, `lib` and `zip` libraries and
`samples/wrapper` with the flags of BOINC's release build for x64 apps (`-O3`,
`-static-libstdc++ -s`) plus `-static-libgcc`. The fixed host name (`boinc-build`), path and
`SOURCE_DATE_EPOCH` make the output bit for bit the same on any machine with Docker: `build.sh`
compares it with `expected.sha256` and exits 1 when it differs. `BUILDINFO.txt` beside the binary
records the sources, the toolchain packages, the libraries it needs (glibc's `libc`, `libm`,
`libpthread` and the loader, nothing else) and the highest symbol version (`GLIBC_2.14`). A change to
the recipe that changes the binary changes `expected.sha256` in the same commit, and the new
binary needs a new physical name and signature in a new app version.

`test/run-tests.sh` runs the binary standalone (no BOINC client, `--network none`) in clean images,
by default Ubuntu 22.04 and 24.04, Debian 12 and 13, and the latest Fedora and Arch, and prints one
row per image; it exits 1 when a check failed. Each container runs four jobs (`test/in-container.sh`):
`job.xml`'s shape (`$GPU_DEVICE_NUM` in `<setenv>`, `boinc_resolve()` of soft-link files,
`--passthrough_child`, checkpoint and fraction files; a shell script stands in for the pilot and
records what it got), `<zip_output>` and `<unzip_input>` (libzip writing and reading), and
`<time_limit>` (the task gets SIGTERM and the wrapper reports success). Not covered: the wrapper
under a real client (shared memory, suspend and resume, the client's quit). CI builds the wrapper,
checks its SHA-256 and runs these tests (the `wrapper` job).

## The bridge (`aisathome-bridge`)

The bridge joins the project to a gateway as its connector (`docs/gateway.md`, "Connectors and
pilots"). It runs on the project's host as the project's user, where BOINC's tools and the project
directory are (for example in a container from the server's own image), and holds the only connector
key. The gateway is the source of truth; the bridge mirrors it into BOINC:

| Every | What |
|---|---|
| 60 s | **Demand**: as many pilots as the gateway wants. For each, it creates the pilot at the gateway, writes the credential into the download directory as a per-work-unit input file with an unguessable name (`bin/dir_hier_path`, mode 0640) and runs `bin/create_work` with the pilot's id as the work unit's name, the model as a remote sticky file and the credential as file 1. Unsent work units the gateway no longer wants (newest first), and those whose pilot has less than `min_runway_hours` left, are cancelled (`bin/cancel_jobs --name`) and reported `cancelled`. If BOINC sent the work unit while it was being cancelled, the pilot is not ended: it is bound and reported when its result is over. If `create_work` fails, the pilot is ended and its credential removed only when the work unit really is not there (a timed-out `create_work` may have made it). The chat headroom comes as chat pilots, each assigned to one host of an opted-in BOINC user (below) |
| 10 s | **Binds and ends**: when BOINC sends a work unit, it tells the gateway the BOINC user, host and team (`result.userid`, `hostid`, `teamid`). Right after the bind it posts what BOINC says about that host (`POST .../pilots/{pid}/reported-host`, `reportedhost.go`): the plan class, app version and platform the result was sent with, the host's `os_name` and `os_version`, its cards (each type's model, count, memory and driver, from `host.misc` or `serialnum`) and the BOINC client's version, never the host's name, addresses or CPID. The gateway keeps it on the pilot's record for display only (reported, not checked). Best effort, at the end of the pass and within 5 seconds for all of its binds (those not reached go without, with a warning): a failed read or post is logged (a read refused for want of the grants above warns once) and never holds up the bind; a gateway before the call answers 404. When the gateway holds that host (or user) after one of its pilots was held (`docs/gateway.md`, "Held hosts"), the bind answers with the pilot already ended: the bridge logs it and counts it (`held_hosts_binds`), and leaves the work unit alone (the task cannot connect, ends idle, and its result is validated invalid; a cancel would not lower the host's quota in BOINC, since BOINC does not count a task the project aborts against the host); when the result is over, it reports the outcome (success, error, `expired` for no reply by the deadline, `cancelled`). A pilot with no work unit 5 minutes after its creation is reported `error` (the bridge stopped between the two steps). A pilot that BOINC sent but that never connected to the gateway is cancelled (`bin/cancel_jobs --name`) and reported `cancelled` 2 hours after BOINC sent it (`result.sent_time`; `unconnected_minutes`), or 6 hours after when its host never ran a task of the pilot's app (no earlier result of the app on the host with elapsed time; `first_unconnected_minutes`): the clock runs from the send, so such a host's download of the model counts, which takes 2 hours at about 15 Mbit/s. Its host vanished, is off, or holds it behind other work. Without this it would hold one of the connector's pilots until BOINC's deadline, two days later. The gateway already stopped counting it as supply 30 minutes after the bind. The credential is refused from the report on. If the host comes back, the client aborts the task at its next scheduler request when the project's `config.xml` has `<send_result_abort>` (`make_project` sets it). Without it, the task runs, cannot connect, and ends idle. A client that holds the task behind other work asks the scheduler only when it needs work or reports, which may be hours later; `<next_rpc_delay>` in `config.xml` makes every client ask at least that often, so the abort reaches it before the task starts and downloads the model |
| 60 s | **Credit**: for each successful result that waits for validation (every page of them, oldest first, so a backlog still in the gateway's hold never keeps later ones out), it asks the gateway for the pilot's credit and, once final (a day after the pilot's end, or the connector's `credit_hold_minutes`), writes it to `credit_dir/<pilot id>` (one number; written whole) and runs the validator (below) on that one work unit, which grants it. Whether a run granted is read from the database, not from its exit status; one that did not is logged with the validator's output and tried again on a later pass, at most every 10 minutes. A result the validator claimed but did not finish (a run killed between its writes) is never run again, since it could grant twice: it is logged ("stuck" in the status line) for a person to check the totals, as is a result another validator pass left inconclusive (BOINC never asks again for those; setting the work unit's `need_validate` to 1 by hand lets the bridge finish it). Validator runs in one pass start within 2 minutes; the rest wait for the next pass, so binds, reports and requests are not held up. Credit the gateway withheld is written as `withheld <reason>` (the reason in printable ASCII, at most 120 bytes), which the validator marks invalid. A file found on disk as a number (one an older bridge wrote, which wrote withheld credit as 0) is checked with the gateway once per run before the validator runs on it, and rewritten as `withheld` if the gateway withheld it; `zero_credit` writes 0 for every pilot (a bridge for a test gateway) but still passes `withheld` on, so a test bridge sees that path. **Results never reported**: with `grant_unreported`, a result whose host never reported it (BOINC timed it out at its deadline, outcome no reply, or saw the client detach) and whose deadline is at most 14 days old gets its pilot's credit too: once the gateway's credit is final, more than 0 and not withheld, and the gateway's pilot was bound to the result's BOINC host and user (`GET .../pilots/{pid}`), the bridge runs `pilot_grant_unreported` (below) on that result, which grants it once. Withheld, zero or unknown credit, or a pilot of another host or user, grants nothing (asked again every 6 hours, in case the gateway's answer changes); a result such a run claimed but did not finish is never run again ("stuck"), as with the validator; the status line counts grants as `unreported_granted` |
| 10 s | **People's requests**: "Run on BOINC" calls `create_account.php` with the person's own address (the gateway passes on only one it knows is theirs or that they confirmed with a mailed code), the display name and the person's password hash (or, without one, the hash of a password derived from the request with the password secret, or without one the connector key, so a retry after a crash finds the same user) and, when the person accepted the project's terms of use on the form, `consent_flag=1` and `source=aisathome.org` (as a BOINC client sends them; BOINC then records the consent to the ENROLL consent type, and a project with `account_creation_rpc_require_consent` refuses a new account without them; BOINC records consent only while the ENROLL consent type is enabled and the project has its terms file, `TERMSOFUSE_FILE`; it writes the consent after the user, so if that write fails it answers -1, and the retry finds the user without consent, which BOINC's site then asks for at the first web login when `enable_login_mustagree_termsofuse` is on), then `am_get_info.php` for the user id and the weak (attach-only) key. An address that has a user already (BOINC's -137 or -207) is refused with the reason `email_taken`, and the account page offers to link that user with its password. A claim calls `am_get_info.php` with the account key the person gave, or `lookup_account.php` with the address and password hash they gave (a wrong password and an unknown address get the same refusal), then `am_get_info.php`. "Show my BOINC password" derives the password again and checks it with `lookup_account.php` for the address the request names. BOINC's refusals become the request's failure reason; a failed call (network, database, a wrong invitation code) is tried again 2 minutes later |
| 60 s | **Ban emails**: for each BOINC user the gateway lists (an account its operator banned with a rule, while the connector's `ban_notices` is on; `docs/gateway.md`, "Ban emails"), it reads the user's address (`user.email_addr`) and posts it to the gateway, which emails the rule and the appeal route once, to a real address only, and keeps no address. A user BOINC no longer has posts none. At most 2 a pass (one whose lookup or post failed waits 10 minutes, so it never holds up the rest), only for user ids as BOINC writes them, and only when `gateway` is https or plain http to the same machine. The log names the user id, never the address. A gateway from before ban emails lists none |
| 60 s | A status line in its log (open pilots by state, created, cancelled, bound, reported, requests answered, credit files, ban notices, errors) |

**The credential in the download directory.** A work unit's input files are plain downloads from
the project's download directory, by name, without authentication: that is how BOINC clients fetch
them. A pilot's credential lies there under a name with 128 random bits, so its name is its only
protection. The bridge therefore refuses to start (and `-check` fails) unless the project's web
server answers the download directory and its fan-out directories with something other than a
listing (Apache: `Options -Indexes`), and keeps the credential short-lived: it works only after the
bind, for one connection at a time, until the pilot ends or its deadline passes (60 hours), and an
unsent work unit is cancelled after about 6 hours. What remains: whoever learns the file's name (the
host it was sent to, the web server's access log, anything between the client and the server) can
connect with the credential after the bind; if they connect before the pilot does, they hold its one
connection and receive what the pilot would have (science, and people's chats once chat on pilots
is on and the BOINC user opted in to it on the account page; never personal data), and the pilot's credit goes to the BOINC user it was sent to. A
credential that the first connection redeems for a per-pilot secret only the real pilot keeps would
close that; it needs the node agent and the gateway, and is not built yet.

It reads the project's database (SELECT on `workunit`, `result` and `app`, only its own apps' work units, and on `user`'s `id` and `email_addr` for ban emails, and with `host_report` on `host`'s `id`, `rpc_time`, `os_name`, `serialnum` and `misc`, `app_version` and `platform`; for the reported host on `host`'s `id`, `os_name`, `os_version`, `serialnum` and `misc`, `app_version`'s `id`, `platformid`, `plan_class` and `version_num`, and `platform`'s `id` and `name`; give it a user with no
other rights, or it uses `config.xml`'s) and never writes it: BOINC's own tools make and cancel work
units. Its work units carry `create_work --batch <batch>`, and it looks only at its own batch, so a
test work unit made by hand, or a second bridge for another gateway (a staging one, with
`target_host` and `zero_credit`), share the project safely. Never give two bridges the same batch or
the same connector. It never logs a credential, an account key, a weak key, an address or a password
hash. The account RPCs take their parameters in the query string: the bridge calls them on the
project's own web server, which should keep those pages out of its access log.

A user made here without a chosen password gets one the bridge derives from the creation request
(never stored; "Show my BOINC password" on the account page asks for it). `password_secret_file`
(one line, at least 32 characters, made once and never changed) is what it derives them from, so a new
connector key leaves them as they are; without it the connector key is, and a new key makes them
impossible to show. Users made before the secret was set still show theirs while the connector key
stays the same.

```json
{
  "gateway": "https://api.example.org",
  "connector": "boinc",
  "key_file": "/run/bridge/connector.key",
  "project_dir": "/home/boincadm/project",
  "batch": 1,
  "model": {"url": "https://huggingface.co/<repo>/resolve/<revision>/<file>.gguf", "nbytes": 14252845984, "md5": "<32 hex>"},
  "web_url": "http://apache/project/",
  "invite_code_file": "/run/bridge/invite_code",
  "password_secret_file": "/run/bridge/password_secret",
  "db_dsn_file": "/run/bridge/db.dsn",
  "validator": "bin/pilot_validator",
  "grant_unreported": "bin/pilot_grant_unreported",
  "max_granted_credit": 150000
}
```

**Tiers.** When the gateway's connector has `pilot_tiers` (a 16 GB tier beside the 24 GB one), the
bridge's `tiers` replaces `app` and `model`: one entry per tier, with its name at the gateway, its own
BOINC app and its model:

```json
"tiers": [
  {"name": "big", "app": "pilot", "model": {"url": "https://huggingface.co/<repo>/resolve/<revision>/<24 GB file>.gguf", "nbytes": 14252845984, "md5": "<32 hex>"}},
  {"name": "standard", "app": "pilot_std", "model": {"url": "https://huggingface.co/<repo>/resolve/<revision>/<16 GB file>.gguf", "nbytes": 13146393504, "md5": "<32 hex>"}}
]
```

Take each tier's model and context from `node/setup/tiers.json` at the code commit you deploy, the
node's own tier table: `model.url`, `model.size` (the bridge's `nbytes`) and `model.md5` for the
bridge's tier, `name` and `ctx` for the connector's `pilot_tiers`. The file's `schema` changes only
when a field is renamed or removed; a deployment should refuse a schema it does not know, and a tier the
file does not define.

Each work unit's command line from a bridge with tiers names the node's tier (`--tier standard` or `--tier big`; a tier's
`node_tier`, default its name), so the pilot runs the model with that tier's context and model name
whatever the app version's `job.xml` says.

The gateway's demand then says how many pilots each tier needs, and the bridge creates each tier's pilots
(with the tier's name) as work units of that tier's app, with that tier's model. The apps' plan classes
decide which cards may get them, so a work unit's model always fits the host BOINC sends it to: a 16 GB
card never gets a work unit of the 24 GB tier (or downloads its model). Unsent work units are cancelled per
tier, a work unit's tier read from its app; the validator runs with each work unit's app. The connector's
tiers and the bridge's must be the same (`-check` compares them); with tiers in the bridge and none at the
gateway, the bridge creates nothing.

**Chat pilots.** The gateway keeps `chat_headroom` pilots for people's chats and API calls, and a
pilot serves those only on a host whose BOINC user's AIs@home account chose science, chat and API
(with the operator terms accepted). An ordinary work unit goes to any host whose card fits, so the
headroom would also land on volunteers who signed up for science only, where it serves nothing but
takes their GPU. So the demand asks for these apart (`chat.pilots_wanted`, `docs/gateway.md`, "Chat
pilots"): the bridge creates each with `"chat": true`, the gateway picks the BOINC host it is for
(`target_host`: a host of an opted-in user that ran a pilot in the last 30 days) and its tier (the
largest one of that host's pilots connected with), and the bridge makes its work unit in that tier's
app with `create_work --target_host <host id>`. That is
BOINC's assigned work: `create_work` makes the work unit without a result (the transitioner makes
none for it), and the scheduler makes one only when that host asks for work
(`sched/sched_assign.cpp`, with `<enable_assignment>` in the project's `config.xml`, which `-check`
then requires; without it the work unit is never sent). The scheduler skips its checks of RAM, disk
and deadline for assigned work, which is why the target is a host that has run a pilot. The gateway
names in `chat.cancel` the unsent chat pilots to cancel (their user opted out, nobody took them for
90 minutes while another target host has none, or more than the headroom); the bridge cancels
those and only those. A chat pilot whose target is not a BOINC host id gets no work unit and is
ended, and one whose `create_work` failed after making the work unit is cancelled (its assignment
may be missing). With `target_host` in the config (a test bridge) that host wins. Ordinary pilots
stay for any host, and a science-only volunteer's host serves science only on them. The validator
takes the pilot from the work unit's name: the scheduler names an assigned result
`<work unit>_<pid>_<time>_<seq>`, not `<work unit>_<n>`.

Optional: `pilot_gateway` (legacy, `wss://host/v1/node/connect`: repeated on each work unit's
command line for app versions before 1.04, whose `job.xml` names no gateway; remove it once those
are deprecated), `app` (`pilot`), `wu_template` and `result_template` (`templates/pilot_in`,
`templates/pilot_out`), `target_host`, `deadline_hours` (60: the pilot's deadline at the gateway, after which its credential is refused),
`min_runway_hours` (54: the work unit's 48 h delay bound, a 4 h pilot and 2 h), `unconnected_minutes` (120, at least
10: how long after BOINC sent a pilot to a host that ran a task of its app before it may take to connect before the
bridge cancels it), `first_unconnected_minutes` (360, at least `unconnected_minutes`: the same for a host that never
ran one, whose client downloads the 13-14 GB model first; the download took 2 to 8 minutes in tests, 2 hours at
about 15 Mbit/s), `credit_dir`
(`project_dir/credit`), `zero_credit`, `poll_seconds` (10), `demand_seconds` (60), `grant_unreported`
(the grant program for results never reported, below; without it they earn nothing in BOINC),
and the host report: `host_report` (off), `host_report_minutes` (5), `host_window_minutes` (15),
`plan_class_spec` (`plan_class_spec.xml`, relative to `project_dir`).

The host report (`hosts.go`) says why pilots may wait unsent. Every `host_report_minutes` the bridge
counts the hosts whose last scheduler contact (`rpc_time`) is in the last `host_window_minutes`: those
that run one of its pilots (`busy`), those idle that could (`eligible_idle`), and the others by reason:
`no_nvidia_gpu`, `integrated_gpu` (AMD's, when the plan class file has AMD plan classes), `gpu_memory`, `compute_capability`, `driver`, `platform` (no released app version
for its OS and the plan classes its card fits), `beta_only`. It logs them ("bridge hosts") and posts
them to the gateway (`POST /v1/connectors/{id}/hosts`, a gateway before it answers 404), which shows
them in `/v1/stats/pressure` and names `no_eligible_hosts` from them. Counts only: no host, user or
address leaves the bridge. The card's memory and driver come from `host.misc` (BOINC 8.2 clients;
`serialnum` before) and the thresholds from `plan_class_spec.xml`. The database has no compute
capability, so it is judged from the card's name: an A100 (8.0), a Turing card (7.5) or a V100 (7.0)
fits only a plan class that sets both `min_nvidia_compcap` and `max_nvidia_compcap` and includes it, other
data-centre and older cards fit none, and a name it does not know passes as an RTX 30 or 40. Of the plan
classes a card fits, a host is held to the driver minimum of those with an app version for its platform. A host that contacted the scheduler and runs no pilot asked for
work and got none, or did not want GPU work: the database cannot tell those apart.
Without `validator` the bridge only writes the credit files; with it or `grant_unreported`,
`max_granted_credit` is needed (the cap on one result; the gateway caps a pilot's credit too).

```sh
go build -o aisathome-bridge ./boinc/bridge/cmd/aisathome-bridge
aisathome-bridge -config bridge.json -check   # key, database, tools, credit directory, no listing
aisathome-bridge -config bridge.json
```

Tests: `go test -race ./boinc/bridge/` (stand-ins for the gateway and BOINC);
`AISATHOME_BRIDGE_TEST_MYSQL='user:pass@tcp(127.0.0.1:3306)/empty_db'` adds the SQL against a real
MariaDB; `e2e/bridge_test.go` runs it against the real gateway with a real node agent as the pilot.

## The validator (`validator/`)

BOINC grants a result's credit through the app's validator. The pilot's (`pilot_validator.cpp`) is
BOINC's validator framework (`sched/validator.cpp`) with its own `check_set` and `check_pair`, the
framework's lower-level interface: `check_set` reads `<credit_dir>/<work unit name>`, the file the
bridge writes once the gateway's credit is final, into the result's claimed credit and makes the
result canonical and valid; with `--post_assigned_credit` BOINC grants exactly that, capped by
`--max_granted_credit`. A file that says `withheld` (the gateway withheld the credit) makes the
result invalid instead (below).

**It never runs as a daemon.** The bridge runs it on one work unit right after writing that work
unit's file:

```sh
pilot_validator --app pilot --one_pass --one_pass_N_WU 1 --min_wu_id N --max_wu_id N \
  --post_assigned_credit --max_granted_credit 150000 --credit_dir /home/boincadm/project/credit
```

The gateway holds credit for hours after a pilot ends, and BOINC's framework cannot wait on a work
unit with one result. If a pass finds no canonical result (the usual "transient error, try later"),
it marks the result inconclusive, raises the work unit's `target_nresults` and transitions it at
once: with `max_total_results` 1 that errors the work unit, and the transitioner never asks again for
an inconclusive result. If `check_set` returns an error instead, the work unit is left as it was,
but a daemon's scan reads the same work unit again at once and spins (measured: about 4,300 passes a
second). Run on one work unit, a run without the file ends and leaves the work unit as it was, so
the work unit simply keeps waiting with `need_validate` set until the bridge has its credit. Do not
start the stock validator daemon for the pilot app.

- **At most once.** The framework writes the credit (user, team and host totals), the result and
  the work unit in separate statements, so a run killed in between, run again, would grant again.
  `check_set` therefore claims the result first, in one conditional statement (`result.opaque`
  from 0 to 1; the framework writes the result back with it). A run that finds the result claimed
  grants nothing and logs it, and the bridge never runs the validator again on a claimed result
  that still waits: a person checks whether the interrupted run reached the totals. A run killed
  after writing the result but before the work unit leaves the work unit without its canonical
  result (the credit is right; the work unit is not assimilated): also for a person.
- A file holding 0 (an idle pilot) is valid with no credit.
- A file holding `withheld`, optionally with a space and a reason (one line of printable ASCII), is
  **invalid**: claimed like a grant, nothing granted, no canonical result. The framework then runs
  BOINC's `is_invalid` on the host (its run of valid results, `consecutive_valid`, starts again at 0,
  and a job a day above `daily_result_quota` is taken back), writes the result as invalid and
  transitions the work unit, which errors for lack of another result (`max_total_results` 1): no
  second result is made. The log line gives the reason.
- A file that is neither one non-negative number nor `withheld` is an error, logged: the result waits
  (the bridge's to fix) instead of losing its credit.
- A work unit that is not a pilot's (its name is not `p-` and 12 hex digits), such as a test work unit made by
  hand: valid with no credit.
- A second result of a work unit (there should never be one) is invalid, so a pilot never earns
  twice.

### Results never reported (`pilot_grant_unreported`)

BOINC's validator framework looks only at results that came back. When a host goes away after its
pilot served (the computer died, was rebooted into another system, or its client detached), the
transitioner times the result out at its deadline (outcome no reply; the client's detach: client
detached), errors the work unit for lack of another result, and BOINC grants nothing, although the
gateway counted the work. `pilot_grant_unreported`, built beside the validator, grants such a result
the gateway's final credit. The bridge runs it on one result:

```sh
pilot_grant_unreported --app pilot --result_id N --credit 123.25 --max_granted_credit 150000
```

- **BOINC's own credit path.** It grants with BOINC's `grant_credit` (and `grant_credit_by_app`
  with `<credit_by_app>`), as the framework does for a valid result: the host's, user's and team's
  total and recent average credit, so `db_dump`'s statistics export and the sites that read it
  count it as any other credit. The result is then valid with that granted credit (its status stays
  "Timed out - no response" or "Abandoned"); the work unit stays as the transitioner left it. The
  host keeps what BOINC's timeout did to it (its daily quota lowered, its run of valid results
  reset): it did not report. The bridge itself still never writes the database.
- **At most once.** It claims the result first in one conditional statement (`result.opaque` 0 to 1,
  only while it is over with no reply or detached, not validated and granted nothing), then grants,
  then writes the result. A second run, or one after a late report, finds it claimed or changed and
  grants nothing. A client that reports the task after the grant: BOINC's scheduler takes the late
  result and writes it as a success, keeping its validate state (valid) and granted credit, and the
  transitioner never asks for validation again (the work unit has an error); a validator run on it
  anyway finds it claimed. A run killed after the claim leaves it claimed and not valid, which the
  bridge reports for a person and never runs again.
- **Refused**, changing nothing: a result that came back, was validated, granted or claimed; of
  another app; of a work unit that is not a pilot's or has more than one result; one whose host now
  belongs to another user than the result's (`grant_credit` credits the host's user); and a credit
  that is not more than 0. The credit is capped by `--max_granted_credit`.

The alternatives were worse: the bridge writing the totals itself would make it a database writer
and copy BOINC's averaging; turning the result into a success so that the validator takes it would
rewrite what BOINC saw, and the transitioner has already errored its work unit.

It is built against the BOINC server source the project runs, with its `lib/`, `db/` and `sched/`
libraries built and `svn_version.h` generated, and rebuilt with every server upgrade:

```sh
make -C boinc/validator BOINC=/path/to/boinc test   # pilot_validator, pilot_grant_unreported, then the check_set fixture test
BOINC=/path/to/boinc MYSQL_HOST=127.0.0.1 MYSQL_USER=root MYSQL_PASSWORD=... \
  boinc/validator/integration_test.sh               # in BOINC's framework, against MariaDB
```

CI builds it against server release 1.6.3 (`server_release/1.6/1.6.3`) and runs both: the
integration test loads BOINC's own schema, runs the validator on one work unit at a time as the
bridge does, and checks the grant, the cap, the host and user totals, that a work unit without its
file is left exactly as it was, that a result an interrupted run claimed is not granted again, and
that a withheld result is invalid with nothing granted, its work unit done and the host's run of
valid results reset; and that `pilot_grant_unreported` grants a timed-out or detached result once to
its host, user and team (capped), leaves the host's quota alone, refuses each case above, and that a
late report after the grant is granted nothing more, by it or by the validator.

## Open

- **Held hosts.** A held host (`docs/gateway.md`, "Held hosts") still gets work units from BOINC:
  the gateway ends each at its bind, so it never serves, and its result is invalid. Blocking a host in
  BOINC itself needs a write to the project's database, and the bridge stays read-only on it by
  design. For a host that keeps coming back, the project's administrator blocks it by hand, with the
  host id from `accounts nodes` or the ops page:

  ```sql
  UPDATE host SET max_results_day = -1 WHERE id = <host id>;  -- block
  UPDATE host SET max_results_day = 0 WHERE id = <host id>;   -- undo (0: the project's default)
  ```

  BOINC's scheduler then refuses every request from that host for the whole project ("Not accepting
  requests from this host", and the client waits a day before asking again; `handle_request.cpp`). A
  volunteer who detaches and attaches again gets a new host id, which a gateway hold does not cover
  either; holding the BOINC user (`hold_users`) or banning the user in BOINC covers that.

- The pilot starts a fresh 4-hour budget when the client restarts a task it quit.
- The client counts the pilot's whole working set, prompt cache included, against its limit; the
  cache rule above keeps the pilot to half of it and to the declared 6 GiB, measured only on one
  32 GB machine (3.0 GB before the cache filled).
- **A card below the speed floor** still gets tasks and downloads the model once: plan classes cannot
  tell its speed. Its first task ends with `slow` after the test, the next ones at once (the refusal is
  remembered for 6 hours).
  - **On Linux** the pilot asks the client to postpone the task until the next test, as BOINC's
    `boinc_temporary_exit` does (`node/pilot/postpone.go`). The client shows "Postponed: this GPU writes
    11.8 tokens/s after a long prompt, AIs@home needs 12; ...", records no error, gives the GPU to other
    projects, and fetches no GPU work from this project meanwhile (also after the client restarts; seen with
    client 7.24.1 and the stock wrapper). The bridge cancels the work unit
    after `unconnected_minutes`, as for any pilot that never connects; the client then drops the task
    ("Cancelled by server", which does not lower the quota) and may take another, which is postponed at
    once for the time that is left. A task that is not cancelled completes without an error or credit when
    the delay is over, and the next one tests the card. The client also ends the delay when any other GPU
    task on the machine ends, so there it completes sooner; BOINC counts it as a success, which raises the
    host's quota, up to `daily_result_quota`. And a postponed task holds back new work for the machine's
    other cards of the same maker, also for one that is fast enough. So such a card holds one pilot at a
    time, about one every 2 hours, and the gateway counts each as supply for its first 30 minutes.
  - **On Windows** the client looks at the stock wrapper's finish file before the postponement, and the
    wrapper writes it once the pilot has exited. So the pilot ends the wrapper itself with exit code 0
    (TerminateProcess) after it has written the postponement and before it exits: no finish file, and the
    client postpones the task as on Linux. The wrapper's checkpoint then says its task is not done, so when
    the delay is over (or another GPU task on the machine ends it) the client starts the wrapper again,
    which runs the pilot again: it refuses at once for the time that is left, or tests the card once the
    refusal is forgotten. The pilot ends the wrapper only while it is still its parent and its program is a
    BOINC wrapper (`wrapper*.exe`) in the pilot's own folder, the project folder; otherwise, or when ending it fails, the task ends as an error as before,
    and BOINC's quota for failing hosts cuts the tasks the host gets: each error lowers its jobs a day for
    that app version by one, down to one, and each success doubles them again, up to the project's
    `daily_result_quota` (`config.xml`); that only bites with a small quota (`make_project`'s default,
    500, lets a failing host take hundreds of tasks a day), so the project sets a small one. The client gives up on a task after 100 postponements ("too many
    boinc_temporary_exit()s"), which before the bridge's cancel only a machine whose other GPU tasks end
    every minute or so reaches. Checked against the client's source and under the real wrapper in CI
    (`wrapper_windows_test.go`), not yet on a volunteer's machine.
  - When the speed test could count the memory other programs held on the card (an AMD card on Windows:
    during the test; otherwise what the card did not offer before the engine loaded), the refusal says how much, from 1 GiB.
- **A card whose memory other programs hold** can pass the free-memory check and still fail when the engine
  allocates the model or its context (`cudaMalloc failed: out of memory`, `ErrorOutOfDeviceMemory`, "unable to
  allocate CUDA0 buffer"). The pilot does not start the engine again after such a failure before it served: it
  ends with `gpu_memory`, says how much memory other programs hold on the card once the engine stopped (or, when
  the card cannot be listed then, what it did not offer before the engine started; with CUDA only: Vulkan's
  listing gives a budget for one process, not other programs' use), stops the engine before its supervisor
  starts it again, and postpones the task for
  an hour as above ("Postponed: this GPU ran out of memory loading the model; ..."; `node/pilot/gpumem.go`).
  Both refusals tell the volunteer in one frame (`node/pilot/refusal.go`): what happened, the memory other
  programs hold when it was measured, and whether the task was postponed or ended.
  The next start tries the load again; nothing is remembered between tasks. After the pilot served, such a
  failure counts as any other engine failure.
- **A card that reads slowly** passes the floor, which measures writing. The node agent gives up on a request
  whose first token takes over 300 seconds (the gateway after 330) and the gateway redoes it on another node.
  A Radeon Pro VII with Vulkan reads about 150 tokens/s, so there a new prompt of more than about 45,000
  tokens fails after 5 minutes, though its context is 81,920.
- The gateway mints per-pilot credentials (`pc-<hex>.<secret>`, "Connectors and pilots" in
  `docs/gateway.md`): one pilot, one connection at a time, until the pilot ends or its deadline
  passes; the node agent takes its node id from it. The bridge (below) requests them; a test work
  unit made by hand needs one too (the pilot refuses any other form). The project keeps the credential file in
  its download folder until the work unit is done and the file deleter removes it; the credential
  dies with the pilot, which makes that copy worthless.
