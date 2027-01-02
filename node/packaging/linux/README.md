# AIs@home node on Linux (systemd)

Runs `llama-server` and `aisathome-node` as unprivileged system users (`aisathome` for the
agent, `aisathome-llama` for the engine), sandboxed by systemd: no access to `/home`, a read-only
system, no new privileges.
`llama-server` listens on 127.0.0.1 only, and the node only connects outward to the
gateway, so no inbound ports or router changes are needed.

**Hardened, not confidential:** whoever controls this machine can see the prompts it
serves.

## Install from the prebuilt bundle

Each release has `aisathome-node-bundle-linux-amd64.tar.xz`: this installer, `aisathome-node`
and `llama-server` with the libraries it needs. No compiler or CUDA toolkit, only the NVIDIA
driver.

```bash
base=https://github.com/aisathome/aisathome/releases/latest/download
curl -LO $base/aisathome-node-bundle-linux-amd64.tar.xz -LO $base/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
tar -xJf aisathome-node-bundle-linux-amd64.tar.xz && cd aisathome-node-bundle-linux-amd64
./install.sh --dry-run                 # checks only, no root needed
sudo ./install.sh    # "Link this node to your account? [Y/n]": y ends the install with the link step
```

The link step (`aisathome-node link`) prints a link and a code: open the link in a
browser (any device, for a headless server), sign in, check that the page shows the same code and
approve. The node gets its own token, written to `/etc/aisathome-node/token.env` (root, 0600) together
with the gateway that issued it, and starts. The node never sends a token to another gateway than that
one; a rerun of the installer moves a token without that record, or another gateway's, aside. Link it again later, or to another account: `sudo aisathome-node link`.

Requirements:

- x86_64 with AVX2, systemd, glibc 2.35 or newer (Ubuntu 22.04, Debian 12 or newer);
- an NVIDIA GPU with compute capability 8.6, 8.9 or 12.0 (RTX 30, 40, 50 series; 7.0, 7.5 or 8.0
  with the second bundle, below) with 16 GB
  or more, and enough of it free for its tier (below): 14,300 MiB on a 16 GB card (room for a
  light desktop of about 1.5 GB), 18,500 MiB on 24 GB and more;
- a decode speed of at least 12 tokens/s after a 32,000-token prompt (measured at install);
- NVIDIA driver **525.60.13 or newer**, and **570.26 or newer** on an RTX 50;
- about 16.5 GB free in `/var/lib` (the tier's model, 13.1 or 14.3 GB, plus 2 GB).

What is in it (`BUILD-INFO` has the exact values):

| | |
|---|---|
| llama.cpp | release `b12774` (upstream's v1.1.0), commit `171527522610996f5f0acf12334e185156ca8f44` (the presets were benchmarked with v0.5.0 and re-measured with b12323 and b12342; on an RTX 3090 this release used the same or less GPU memory than b12342) |
| CUDA | 12.8.1 (`nvidia/cuda:12.8.1-devel-ubuntu22.04`, pinned by digest), real code for `86-real;89-real;120a-real`, no PTX |
| Libraries | llama.cpp's, `libcudart.so.12`, `libcublas.so.12`, `libcublasLt.so.12` (NVIDIA, unmodified), `libgomp.so.1`; see `THIRD_PARTY_NOTICES.md` |
| Size | 497 MB packed (xz), 927 MiB unpacked; cuBLAS is most of it (869 MB unpacked, 439 MB packed). Measured on a local build with the same CUDA 12.8.1 libraries, 2026-10-11 |

Why driver 525: a CUDA 12.x build runs on any CUDA 12 driver (525 or newer) through NVIDIA's
minor version compatibility, as long as it contains no PTX, which the build ensures. RTX 50
cards need the CUDA 12.8 driver (570.26) anyway. Sources: NVIDIA, "CUDA Compatibility",
minor version compatibility, table 1; CUDA toolkit release notes, table 3. The installer
checks the driver and every GPU with `nvidia-smi`, the CPU and the C library before anything
else, and stops with a message naming the fix.

A release also has `aisathome-node-bundle-linux-amd64-cuda-old.tar.xz`: the same files with a
`llama-server` built for compute capability 7.0, 7.5 and 8.0 (`70-real;75-real;80-real`: Tesla
V100, TITAN RTX and Quadro RTX, RTX 20, A100) instead, for an installed node on one of those cards
and for their BOINC app versions (`boinc/README.md`). Which bundle a machine takes:

- **The one-line install** (`site/public/node.sh`, also how a node is updated) asks `nvidia-smi` for
  the cards' compute capability: all of 7.0, 7.5 or 8.0 takes `-cuda-old`, anything else the first
  bundle. It asks again at every update, so the choice stays the card's; when `nvidia-smi` cannot
  answer, an update takes the kind of the installed engine (`/opt/aisathome-node/BUILD-INFO`).
- **By hand**, download the one for your card. Each `install.sh` reads the capabilities from its own
  `BUILD-INFO`, takes those cards and names the other bundle to a card of the other kind.
- **A machine with cards of both kinds is refused**, by `node.sh` before any download and by either
  installer: one `llama-server` has code for one kind, and the installer does not keep the engine off
  the other card. Use `--llama-build` with a llama.cpp built for all of the machine's cards.

No installed node has run on one of the older cards: the speed floor, the memory figures and the
model check above were all measured on RTX 30, 40 and 50 cards.

CI builds the bundle (`.github/workflows/release.yml`, `scripts/build-llama.sh`, then
`scripts/build-release.sh` with `LLAMA_DIR`). A manual run of the release workflow is a dry
run that builds everything without publishing; its `dist` artifact (kept 7 days) holds the
bundle for a test install.

### The model

Without `--model`, the installer downloads the tier's file from `unsloth/Qwen3.8-27B-GGUF`,
pinned to commit `4ca720788d1e01f1bff70c033e0d0028fd02e502`, and checks its SHA-256 (hash and
size are the file's LFS pointer at that commit on the Hugging Face Hub; the files the tiers
were measured with):

| Tier | File | Bytes | SHA-256 | Model name (`--alias`, `node.json`) |
|---|---|---|---|---|
| standard | `Qwen3.8-27B-UD-Q3_K_XL.gguf` | 13,146,393,504 | `8c2a45ff85e7674ca185ec8eb6cdeab0e617ed9d8018caed0b64380eb2a67a5e` | `qwen3.8-27b-q3` |
| big | `Qwen3.8-27B-UD-IQ4_XS.gguf` | 14,252,845,984 | `40fac4050e940397dbf13087afd50f4734a11805bf9d65ef8ddd7483470e6199` | `qwen3.8-27b` |

`UD-IQ4_XS` replaced `UD-Q4_K_M` (16.5 GB) in v0.3.0; 16 GB cards run `UD-Q3_K_XL` since
v0.4.0. The file goes straight to `/var/lib/aisathome-node/models/model.gguf`:

- an interrupted download resumes from `model.gguf.part` on the next run;
- a wrong checksum deletes the download, so the next run starts clean;
- an existing `model.gguf` with the right checksum is kept (checked, about a minute);
- `--download-only <dir>` only downloads and checks, without root, e.g. on a slow line
  before installing with `--model <dir>/<file>`. It takes the tier of this machine's card, or
  `--tier standard|big` on a machine without it;
- `--model` accepts only the tier's pinned file (size, then SHA-256), and names the tier a
  file of the other tier belongs to. A tier never mixes model files, because the model check
  cannot tell close quants apart reliably (`UD-IQ4_XS` from `UD-Q4_K_M`, for one); the two
  tiers' files answer under different names, so they need a reference each;
- `MODEL_URL`, `MODEL_SHA256` and `MODEL_SIZE` (all three) choose another file.

### node.json

Without `--node-config`, the installer writes `node.json` with the gateway
(`--gateway-url`, default `wss://api.aisathome.org/v1/node/connect`), the tier's slots and
context, and the roles `deep` and `agent`. The node id comes from `--node-id`, else from a
token made on the account page (`nt-<node id>.<secret>`), else from the host name. Only a
token from a gateway's config needs `--node-id`. When the installer runs again on an
installed node, the node id and gateway come from the installed `node.json` unless
`--node-id` or `--gateway-url` is given.

## Install with your own llama.cpp build

For other GPUs, older systems, or if you prefer to compile.

- `llama-server` built with CUDA. You need the CUDA toolkit matching your driver
  (`nvidia-smi` shows the highest CUDA version it supports), `cmake`, `ninja` and a C++
  compiler. On Ubuntu 22.04 with driver 535, for example:
  ```bash
  wget https://developer.download.nvidia.com/compute/cuda/repos/ubuntu2204/x86_64/cuda-keyring_1.1-1_all.deb
  sudo dpkg -i cuda-keyring_1.1-1_all.deb && sudo apt-get update
  sudo apt-get install -y cuda-toolkit-12-2 cmake ninja-build build-essential
  export PATH=/usr/local/cuda/bin:$PATH   # nvcc is not on PATH by default

  git clone --depth 1 --branch b12774 https://github.com/ggml-org/llama.cpp && cd llama.cpp
  cmake -B build -G Ninja -DGGML_CUDA=ON "-DCMAKE_CUDA_ARCHITECTURES=86;89" -DCMAKE_BUILD_TYPE=Release
  cmake --build build --target llama-server
  ```
  `86;89` covers the RTX 30xx and 40xx series; a build for 89 only fails on an RTX 3090
  with "no kernel image is available". (`native` needs CMake 3.24; Ubuntu 22.04 has 3.22.)
- `aisathome-node`: either a prebuilt release binary (`--node-release`, linux amd64 or
  arm64) or your own build (`go build ./node/cmd/aisathome-node`, then `--node-bin`).
- Optional: a GGUF model you already have (`--model`) and your own `node.json`
  (`--node-config`, see `examples/node.json`).
- Your account: the install ends by linking the node to it (above). Or, advanced, a node token:
  sign in at `https://aisathome.org/account`, "Your nodes", "Add a node", and give it with
  `--token-stdin` (pasted, hidden). The token carries the node's id, so `node_id` (and `--node-id`) is needed
  only with tokens from a gateway's config.

```bash
sudo ./install.sh --llama-build llama.cpp/build --node-release latest
```

## Install options

- `--node-release latest` (or a tag such as `v0.1.0`) downloads `aisathome-node` for
  this machine's architecture from the
  [GitHub releases](https://github.com/aisathome/aisathome/releases) and checks it against
  that release's `SHA256SUMS`. This catches corrupt downloads, not a compromised release:
  the checksums come from the same place (the same holds for the bundle). Pin a tag to
  install a known version; `latest` skips pre-releases.
- `--node-bin ./aisathome-node` installs your own build instead.
- An explicit `--llama-build` wins over the bundle's `llama-server` and skips its checks.
- Your account: at a terminal the installer asks "Link this node to your account? [Y/n]".
  y (or Enter, or `--link` without asking) ends the install with `aisathome-node link`. Until
  the link is approved the node stays off; not approved within 10 minutes, the installer stops
  and says how to link later (`sudo aisathome-node link`, which also starts the node). n (or
  `--anonymous`) runs the node without an account (below).
- An installed node with a token for the same gateway keeps it without a question; `--keep-token`
  says so for scripts (it stops if there is no such token). `--link` on an installed node links
  it to another account; until that is approved it keeps its installed token.
- A node token instead (advanced): `--token-stdin` reads it from stdin, never from the command
  line: pasted and hidden at a terminal, or piped (`cat token.txt | sudo ./install.sh
  --token-stdin`; a script that pipes a token without any of these flags works as before).
- The installer leaves these decisions (and the checks of `node.json` and the gateway address) to
  the node agent it installs, `aisathome-node config preflight`, so a `--node-bin` or
  `--node-release` must be at least as new as the installer.
- Without an account: n at the question, or `--anonymous`, registers the node with the gateway
  after the speed test (`aisathome-node register -accept-terms`). Such a node does
  science work only, gets work once the gateway's model check has admitted it, and earns no
  credit until it is linked to an account (`sudo aisathome-node link`). The installer shows that,
  and that you must be 18 or older and accept the terms, before it installs. A node that has a
  token keeps it: `--anonymous` refuses to run over one. `curl -fsSL https://aisathome.org/node.sh | sh`
  downloads the latest bundle, checks it against `SHA256SUMS`, runs `--dry-run --anonymous`, asks
  at the terminal, and then runs `sudo ./install.sh --anonymous --enable-at-boot`. On a machine
  with a node already (its unit in `/etc/systemd/system` or its program in `/opt/aisathome-node`,
  both readable without sudo) it updates it instead: `--dry-run`, then `sudo ./install.sh` with
  no account option at the terminal, so the installer keeps a token recorded for the node's
  gateway (a node without an account whose gateway deleted or holds it registers again), asks
  the link question for one from before v0.6.0, and leaves start at boot as it was. An update
  keeps the node's gateway; only `AISATHOME_GATEWAY_URL` given to that run changes it.
- A file given with `--model` is **moved** to `/var/lib/aisathome-node/models/`.
- Defaults: the tier for the card (below), a thinking budget of 8,192 tokens, and
  reasoning from earlier turns is not kept in the prompt.
- The node does not start at boot unless you pass `--enable-at-boot` (the one-line install
  passes it for a new node), and then only once it has its token: a link or registration that
  did not finish leaves it off. `sudo systemctl disable aisathome-llama aisathome-node` turns
  it off again.
- An update keeps the installed node's gateway, node id, engine address (`upstream`) and local UI
  setting unless `--gateway-url`, `--node-id`, `--node-config` or `UI_PORT` says otherwise.
- `--speculation off|mtp|dflash2`: speculative decoding on 24 GB cards (below); `mtp` by default
  there, `off` (or `none`) turns it off.
- `--dry-run` runs the checks (bundle, driver, GPU, the tier's free memory, disk), prints the generated `node.json`,
  the `llama-server` command and its systemd unit, and exits without installing (no root
  needed; with `--node-release` it downloads and verifies the binary too).
  `./install_test.sh` tests the tiers, overrides, the checks (with a fake `nvidia-smi`,
  `systemctl` and `df`), the speed test (against a fake `llama-server`), the downloads and the units' GPU device rules (against `/proc/devices` as drivers
  530 and 575 list it) this way; `../../../scripts/bundle_test.sh` tests the bundle's
  packaging.

## Model settings

Every node runs one request at a time, with a model file and a context set by the card's
size only (two tiers). The installer picks the tier; there is nothing to choose.

| Tier | Cards (nvidia-smi total) | Model | Context | KV | Free GPU memory needed before start |
|---|---|---|---|---|---|
| standard | 15,500 to 22,999 MiB (16 GB class) | `UD-Q3_K_XL` | 1 × 81,920 | `q4_0` | 14,300 MiB: room for a light desktop, about 1.5 GB on a 16 GB card |
| big | 23,000 MiB and more (24 GB+) | `UD-IQ4_XS` | 1 × 196,608 | `q4_0` | 18,500 MiB |

The gateway keeps a conversation on the model file it started on, so a chat or an agent
session never switches between the two files midway; both serve the roles `deep` and `agent`.

- **It must fit; it is never shrunk.** The installer reads the card's free memory (the memory
  of this node's own running `llama-server` counts as free on an update) and stops with a
  message if the tier does not fit. If `llama-server` still runs out of memory at start, it
  stops and disables the node with the same advice. With several GPUs, the largest card is
  used and `llama-server` is pinned to it (`CUDA_VISIBLE_DEVICES=<uuid>`).
- **Speed test.** After the model has loaded and before the agent connects, the installer
  sends a 32,000-token prompt to `llama-server` and reads its decode speed for 256 tokens. Below
  12 tokens/s it stops and disables the node. A short prompt would misrank cards: an RTX 5070
  Ti writes 47 tokens/s at 200 tokens but 29 at 32k and 17 at 78k with `q4_0` KV (`UD-IQ4_XS`;
  `UD-Q3_K_XL`: 49, 30 at 32k, 17 at 80k).
- **Measured** with llama.cpp v0.5.0. Standard, `UD-Q3_K_XL` on an RTX 5070 Ti (15,839 MiB
  visible to CUDA; 2026-10-31): `llama-server`'s peak at a prompt filling 95% of the context is
  13,659 MiB at 65,536 and 14,211 at 90,112, so about 14,030 at 81,920; with memory held by
  other programs, 90,112 ran with 1.5 GB held and 81,920 failed at start with 2.0 GB. The
  14,300 MiB check leaves about 270 MiB at the peak on that card. (`UD-IQ4_XS` at 81,920, the
  standard tier before: 15,098 MiB at the peak of a 77k prompt, loads with 640 MiB held and
  fails at start with 768 MiB.) Big, `UD-IQ4_XS` (2026-10-22/23): 256k on an RTX 3090 used
  19,202 MiB at the peak, hard needles 77/80 at ~195k and 62/80 at ~247k (hence 192k).
  `q8_0` KV with `UD-IQ4_XS` does not fit 80k in 16 GB.

### Speculative decoding (big tier, MTP by default)

Speculation lets `llama-server` draft a few tokens with a small model and check them in one step
of the big one: the node writes faster (MTP: about 1.7-1.9x on our 24 GB nodes), and the output
follows the model's own distribution (a draft is only kept where the model agrees; the model check
passes with it). On the big tier (24 GB cards) the installer runs `mtp` unless you choose
otherwise: `--speculation off` (or `none`) turns it off, `--speculation dflash2` picks the other
drafter. A choice is kept on updates (`/etc/aisathome-node/speculation`); a node that never chose
(installers before this default wrote `off` for those) gets the default. The node runs it only when
it qualifies, else it runs without and the installer says why (on a 16 GB card it stays off without
a word):

| Mode | Draft model (downloaded and checked like the model) | Needs llama.cpp | Extra free GPU memory |
|---|---|---|---|
| `mtp` | Qwen3.8's multi-token-prediction head, `mtp-Qwen3.8-27B-Q4_0.gguf` (1.4 GB, Unsloth, the model's revision), 2 tokens a step | b12323 | 2,500 MiB (21,000 in all) |
| `dflash2` | z-lab's DFlash2 drafter, `Qwen3.8-27B-DFlash2-Q4_K_M.gguf` (1.1 GB, Apache-2.0), 7 tokens a step | b12377 (PR #32016, its `draft-dflash2` type; the speed-up needs PR #31533, b12342) | 2,900 MiB (21,400 in all) |

Big tier only: on 16 GB cards neither fits beside the standard tier's context. The Windows node
takes the same setting as `"engine": {"speculation": "mtp"}` in `node.json`, with the draft
model beside the model (or `"draft_model"`); it stays off there unless set, and the setup page does
not offer it yet.

### The Muse family (`--family muse`)

A node can serve Muse-Glimmer 1.5 30B instead of Qwen3.8: `--family muse`, or the one-line install
as `curl -fsSL https://aisathome.org/node.sh | sh -s -- --family muse`. Its files need llama.cpp
b13681 or newer, which the release's Muse bundles have (`aisathome-node-bundle-linux-amd64-muse`
for the RTX 30, 40 and 50 series, `-muse-cuda-old` for the older cards); the installer refuses an
older engine and names the bundle. The tier again follows the card, from 12 GB:

| Tier | Cards (nvidia-smi total) | Model | Context | KV | Free GPU memory needed before start |
|---|---|---|---|---|---|
| muse-small | 11,500 to 15,499 MiB (12 GB class) | `IQ2_XXS` | 1 × 81,920 | `q8_0` | 8,800 MiB |
| muse-std | 15,500 to 22,999 MiB (16 GB class) | `UD-IQ3_M` | 1 × 81,920 | `q8_0` | 13,300 MiB |
| muse-big | 23,000 MiB and more (24 GB+) | `INT4-Q4_K` | 1 × 196,608 | `q8_0` | 18,900 MiB, with its drafter |

muse-big always runs its own DFlash drafter (`dflash-Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf`, 1.9 GB,
downloaded and checked like the model); `--speculation` is for the qwen family only. The Muse tiers
announce the role `agent-muse`. The family is kept in `/etc/aisathome-node/model-family`: an update
(by hand, the one-line install or the updater, which takes the family's bundle) keeps it, and
`--family qwen` moves the node back. A node that never chose a family has no such file and serves
the default one.

For testing only, `SLOTS`, `CTX_PER_SLOT`, `KV_TYPE`, `REASONING_BUDGET` (`-1` =
unlimited), `CACHE_RAM_MIB`, `MODEL_ALIAS` and `MIN_DECODE_TPS` (`0`: measure, never refuse)
override the setting, e.g. `CTX_PER_SLOT=65536 sudo -E ./install.sh`; with any of the first
three the free-memory check is skipped. A node with a smaller context gets only requests that
fit it.

## Privacy hardening

These measures make it less likely that prompts end up on disk by accident:

- **No core dumps** (`LimitCORE=0` on both services): a crash dump would contain prompts
  from memory.
- **No swap** (`MemorySwapMax=0` on both services, needs cgroup v2): prompts are never
  paged out to the swap device.
- **Bounded prompt cache in RAM** (`--cache-ram`: half the machine's RAM, at most 16384 MiB;
  llama-server's own default is 8192): bounds how much conversation data stays warm in
  memory. llama-server has a size limit, not a time limit. One cached agent conversation is
  1-1.5 GiB, and 2048 held only one, so an agent switching between two conversations
  recomputed most of its prompt. Override with `CACHE_RAM_MIB`, where `0` disables the cache
  (follow-up turns then need a full prefill more often).
- **No prompt logging:** llama-server runs without verbose logging and without
  `--log-prompts-dir`.

They do not make the node confidential. Anyone with root on this machine can still read
prompts from RAM or VRAM while they are being served.

## Day to day

| | |
|---|---|
| Status | `aisathome-node status` (exit code 0 when connected), or the local UI below |
| Pause (model stays loaded) | the local UI's **Pause** button |
| Pause and free the GPU | the local UI's **Stop and free the GPU**, or `sudo systemctl stop aisathome-node aisathome-llama` (start again: `sudo systemctl start aisathome-llama aisathome-node`) |
| Resume | `sudo systemctl start aisathome-llama aisathome-node` |
| Logs | `journalctl -u aisathome-node -u aisathome-llama -f` |
| Update | automatic (below); by hand: `sudo ./install.sh --keep-token` from the new bundle |
| Automatic updates | `sudo aisathome-node updater status`, `off`, `on`, or `now` (install the latest at once) |
| Roll back the last update | `sudo aisathome-node-rollback` (below) |
| Remove | `sudo aisathome-node-uninstall` (keeps the model; `--purge` removes it too), or the local UI's **Uninstall** |

**Automatic updates:** `aisathome-node-updater.service` (root: it runs a release's own
`install.sh`) asks the node's gateway every 6 hours for the latest release. A newer one whose
`MANIFEST` is signed by a release key, unexpired, and pins the same models as the installed release
is installed at a random time within 4 hours (the bundle for the installed engine's cards, checked
against the manifest): the agent stops taking requests and finishes the ones in flight (at most 15
minutes; not the pause switch), the bundle's `install.sh --keep-token` runs as a transient unit
(output in `/var/lib/aisathome-node-updater/install.log`), and the new agent runs the speed test and
must connect within 30 minutes, or the updater runs `aisathome-node-rollback` and does not install
that release on its own again (`updater now` tries it again). The updater then restarts from the
release installed. It waits while `aisathome-node` is stopped, and stays off in containers.
`sudo aisathome-node updater off` turns it off; the setting is in
`/var/lib/aisathome-node-updater/auto-update.conf` (`min_tps=<n>` there raises the speed test's bar,
to test a rollback). Its log: `journalctl -u aisathome-node-updater`. Like an update by hand without
options, it writes a new node.json (keeping the node id, gateway and engine address): a node.json of your
own from `--node-config` is replaced, so turn automatic updates off for such a node.

**Update by hand:** unpack the new release's bundle and run its `install.sh` (`--keep-token` in a
script). It keeps the token, the node id, the gateway and the
model (checked again, about a minute), replaces the binaries and units and restarts the
node. Without systemd (a container), stop the two processes, swap the bundle directory for
the new one and start them again: `node.json` and the token live outside the bundle.

**Rollback:** each install puts its programs in a folder of their own,
`/opt/aisathome-node/releases/<version>-<time>/`, with its own copy of the bundle's
`install.sh`. `/opt/aisathome-node/current` points at the release that runs, `previous` at
the last one before it that passed its speed test, and only those two are kept (an update that
failed, even retried, never pushes out the last good release). `sudo aisathome-node-rollback`
installs the previous release again with its own installer, keeping the token, node id,
gateway, model and settings as any update does; give it the options you update with
(`--keep-token` in a script, `--node-config <file>` for a node.json of your own). A second
rollback goes forward again. An install from before releases had their own folders moves into `releases/` at its
next update and cannot be rolled back to; neither can one installed from your own llama.cpp
build. Reinstall those from their bundle.

**Suspend and resume:** the node stops before the computer sleeps and starts again after
resume, if it was running or starting (not if you stopped it). The sleep hook waits until
llama-server has released the GPU, before the NVIDIA driver suspends it (SIGKILL after 20 s,
at most 30 s in all), and llama-server starts again only after the driver's resume. Logs:
`journalctl -u aisathome-node-sleep`. Installs from before 2026-10-13: run the installer
again to get this.

## Local UI

The agent serves a status page at **http://127.0.0.1:7381/** (on desktops there is also an
"AIs@home node" menu entry). It shows whether the node is connected, paused or serving, the
gateway, node id, model and preset, slots in use, the GPU (name, memory, temperature, through
`nvidia-smi`), requests and tokens served today and in total (kept across reinstalls), and recent events
(connections, pauses, errors). It never shows prompts or answers. **Your nodes** links to
your account page.

**Controls** (pause, resume, restart the engine, stop the node, uninstall) need the local
password, created by the installer:

```bash
sudo cat /etc/aisathome-node/ui-password
```

Enter it once; the browser keeps a session cookie for 90 days or until the password
changes. To change it, write a new one (12 characters or more) to that file.

- **Pause** finishes requests in flight and takes no new ones; the model stays in GPU
  memory. The gateway is told at once. The pause survives restarts until you resume.
- **Restart engine** restarts `llama-server`, and the agent with it; requests in flight
  end. The agent has no privileges: it writes `/var/lib/aisathome-node/restart-engine`, and
  the root-owned `aisathome-node-restart.path` unit runs the restart. Without that unit the
  page shows the command to run instead: `sudo systemctl restart aisathome-llama`.
- **Stop and free the GPU** stops the agent and `llama-server`; the page goes away with them.
  Start them again with `sudo systemctl start aisathome-llama aisathome-node` (the page cannot:
  it is served by the agent). **Uninstall** (after a confirm step; tick the box to remove the
  model too) runs `/usr/local/sbin/aisathome-node-uninstall`, the installer's permanent copy of
  `uninstall.sh`, which removes itself last. Both work as the restart does: the agent writes one
  word to `/var/lib/aisathome-node/node-control`, and the root-owned `aisathome-node-control.path`
  unit does that and nothing else. Without that unit the page shows the commands instead.

When a newer release is out, the page says so, with a link to its notes and the one-line install to
copy (`curl -fsSL https://aisathome.org/node.sh | sh`); it installs nothing itself. It learns of
releases from the node's gateway (`GET /v1/node/release` on the gateway's host, no token, at most once
an hour, only while the page is open); `Environment=AISATHOME_UPDATE_CHECK=off` in the agent's unit
turns that off.

The UI listens on 127.0.0.1 only, so there is no port to open or to close. It answers only
to `127.0.0.1`, `localhost` or `[::1]` in the address bar, and its controls refuse requests
from other web pages. `UI_PORT=<port>` at install picks another port, `UI_PORT=off` turns the
UI off; an update without `UI_PORT` keeps what the node was installed with.

**Headless machines:** open an SSH tunnel from your own computer, then browse to
http://localhost:7381/ there:

```bash
ssh -N -L 7381:127.0.0.1:7381 you@node-machine
```

Any local port works on your side (`-L 8000:127.0.0.1:7381`, then http://localhost:8000/).

`aisathome-node status` prints the same status in a terminal (`-json` for the raw data). It
exits with 0 when the node is connected (also when paused), 1 when it is not, and 3 when no
agent answers.

Counters and events are kept in `/var/lib/aisathome-node/node-state.json`: counts and event
types only, no request content.
