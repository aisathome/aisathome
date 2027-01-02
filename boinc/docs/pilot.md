# How a pilot runs

Part of [BOINC pilot app](../README.md).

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
  big one). A tier of another model family (`muse-small`, `muse-std`, `muse-big`) is taken by its
  name (`--tier muse-big`) or its file, and brings that family's settings: its model name and role
  (`agent-muse`), its context and KV type. Such a family may need a newer llama.cpp than the
  engine bundle's (`min_llama_build` in `tiers.json`): a bundle whose `BUILD-INFO` names an older
  release, or none, ends the task with `engine` before the model is hashed. A tier with its own
  drafter (`muse-big`: DFlash) needs the drafter file too (`--drafter`, from `job.xml`:
  `boinc_resolve(drafter.gguf)`, a second sticky file of the work unit), checked against its pinned
  SHA-256 like the model and readable in the engine's sandbox; a tier without one ignores it;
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
    When a listing, in the sandbox or before it, gives no usable GPU, the log has one `gpu listing`
    line before the error that says why, as far as the public result page may: the backend, the
    kinds of devices listed and how many, the backends the engine loaded, the form of the device
    the client assigned (`index 0`), on Windows whether the engine's and the driver's libraries
    are in place, and up to four of the engine's own lines that a fixed list knows (CUDA's start
    error, a library that did not load), with every file cut to its name. Every other line of the
    engine is only counted (`withheld`); all of them stay in `engine.log`.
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
