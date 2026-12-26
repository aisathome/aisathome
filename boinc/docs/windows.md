# Windows

Part of [BOINC pilot app](../README.md).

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
