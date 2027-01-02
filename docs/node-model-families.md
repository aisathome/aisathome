# Model families on the node

A node serves one model family. **Qwen** (Qwen3.8 27B) is the default and the network's model:
every installer, the Windows app and the BOINC pilots serve it, and nothing in this page changes
them. **Muse** (Muse-Glimmer-1.5-30B) is a second family a developer can run with a node built
from source, for testing, or choose in the Windows app's setup (below). A release also builds Muse
bundles (below), which nothing installs yet.

The families and their tiers are data, in `node/setup/tiers.json` (`default_family`, `family`, `roles`,
`draft` and `families`). Everything that does not name a family (`setup.Tiers`, the installers, the pilot,
the gateway) sees only the default family's tiers, Qwen's. `default_family` must equal the node's own
fallback, `setup.FamilyQwen` (`TestDefaultFamily`): moving the default changes both, and install.sh.

**The updater** (`node/updater`) reads the release's `tiers.json`, a release file that `SHA256SUMS` lists
(so the signed `MANIFEST` covers it), and compares only the node's own family: `engine.model_family`, or
the release's `default_family` when it is not set. A release that changes that family's files waits for
an update by hand. A release that moves `default_family` moves every node without the setting, on its
own, when its `MANIFEST` carries `flag family-move` (its installers carry out the move: see
[RELEASING.md](RELEASING.md)) and the node's card reaches one of the new family's tiers and the disk
holds its files plus 4 GB (else by hand); the health check then allows 3 hours. On Linux a node with
the setting updates by hand: install.sh writes a new `node.json` without it. A
release without `tiers.json` (before this) is judged by its `MANIFEST`'s `model` lines, as before.

## The Muse tiers

| Tier | Card (memory.total) | Model file | Model name | Context | KV | Free memory needed |
|---|---|---|---|---|---|---|
| `muse-small` | 11,500 MiB and more (12 GB) | `IQ2_XXS` (8.6 GB) | `muse-glimmer-1.5-30b-iq2` | 81,920 | `q8_0` | 8,800 MiB |
| `muse-std` | 15,500 MiB and more (16 GB) | `UD-IQ3_M` (13.4 GB) | `muse-glimmer-1.5-30b-iq3` | 81,920 | `q8_0` | 13,300 MiB |
| `muse-big` | 23,000 MiB and more (24 GB) | `INT4-Q4_K` (15.7 GB) plus its DFlash drafter (1.9 GB) | `muse-glimmer-1.5-30b` | 196,608 | `q8_0` | 18,900 MiB |

- **Free memory:** `llama-server`'s measured peak with a prompt filling the context, plus about
  250 MiB, rounded up to 100, as for the Qwen tiers (peaks measured by the project, the benchmark
  notes not public yet: 8,484, 13,017 and 18,574 MiB, the last with the drafter).
- **Roles:** a Muse node announces only the role `agent-muse`, never `deep` or `agent`, so the
  network's ordinary traffic never reaches it. A request reaches it by naming `agent-muse` or the
  tier's model name.
- **Speculation:** `muse-big` always drafts with its own DFlash file (`--spec-type draft-dflash`,
  7 tokens a step); the node's `speculation` setting must be left out. The other two tiers do not
  speculate.
- **Engine:** llama.cpp b13681 or newer (the first release with Muse's tool-call parser and all of
  the DFlash fixes). The node refuses an older or unknown build. The Windows installer ships
  it beside Qwen's engine, in `engine-muse\`. Both engines pin the same CUDA runtime zip
  (cudart, cuBLAS), which the installer carries once and installs into both folders.
- **Bundles:** a release builds the Muse family's engine bundles beside Qwen's, with `-muse` after
  the platform: `aisathome-node-bundle-linux-amd64-muse.tar.xz` and `-linux-amd64-muse-cuda-old`
  (llama.cpp built from source by `scripts/build-llama.sh` with `LLAMA_PIN=muse`, the pin
  `MUSE_LLAMA_TAG` / `MUSE_LLAMA_COMMIT`, in the same CUDA 12.8 image as Qwen's: glibc 2.35, any
  CUDA 12 driver from 525), and `-windows-amd64-muse`, `-linux-amd64-muse-vulkan` and
  `-windows-amd64-muse-vulkan` (upstream's builds of the same commit, as pinned for `fetch-llama`).
  The Qwen bundles stay on their own pin. `scripts/build-release.sh` refuses a Muse bundle whose
  engine is older than b13681, and any Linux bundle with a file that needs a newer glibc than 2.35
  (or libstdc++ than `GLIBCXX_3.4.30`); `boinc/app-version.sh` gives an app whose name has `muse`
  in it only the Muse bundles, and the other apps never. The Muse tiers' files have no `md5` in
  `tiers.json` yet, which BOINC's remote files need.
- **Licence:** the Muse files are Apache-2.0, with the model maker's usage policy on top.

## Run a Muse node (Linux, NVIDIA)

Disk: about 17.6 GB for the `muse-big` files (13.4 GB for `muse-std`, 8.6 GB for `muse-small`),
plus 2 GB that the download keeps free, plus the engine (839 MB of archives, more unpacked).

```bash
go build -o aisathome-node ./node/cmd/aisathome-node
# The engine: upstream's b13681 Ubuntu CUDA 12.8 build and its CUDA runtime, checked by SHA-256.
go run ./node/packaging/windows/fetch-llama -build muse-linux-cuda -out "$HOME/muse/engine"
# The model and, for muse-big, its drafter, checked by SHA-256 (a rerun resumes).
./aisathome-node fetch-model -tier muse-big -dir "$HOME/muse/models"
```

`node.json`:

```json
{
  "gateway_url": "wss://<gateway>/v1/node/connect",
  "engine": {
    "model_family": "muse",
    "tier": "muse-big",
    "llama_server": "/home/<you>/muse/engine/llama/llama-server",
    "model": "/home/<you>/muse/models/Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf"
  }
}
```

Leave `tier` out to take the largest Muse tier the card reaches. The draft file is found beside
the model (`engine.draft_model` names another place). The node token comes from the environment,
with the gateway that issued it (it must be `gateway_url` exactly):

```bash
AISATHOME_NODE_TOKEN=... AISATHOME_TOKEN_GATEWAY="wss://<gateway>/v1/node/connect" \
  ./aisathome-node -config node.json
```

At start the agent checks the card's size and free memory, the engine's build and the model and
draft files' sizes, and stops with the reason when one does not fit. It pins the engine to the card
it checked unless `engine.cuda_device` or `CUDA_VISIBLE_DEVICES` names one. The checks read the card
with `nvidia-smi`, so a Muse node runs on NVIDIA cards only for now (the `muse-*-vulkan` builds
are pinned for later). The CUDA 12.8 build needs NVIDIA
driver 570.26 or newer.

## The Windows app (NVIDIA)

The setup page asks which model the node serves: Qwen, selected by default, or Muse. The choice
comes before the card check, because the tier is the family's: the largest Muse tier the card
reaches (12, 16 or 24 GB cards). The setup downloads the tier's model, and for `muse-big` its
drafter, into the models folder under their own file names, so Qwen's `model.gguf` stays as it is,
checks them by SHA-256, runs the speed test on the Muse engine, and writes `engine.model_family`,
`engine.tier` and `engine.model` into `node.json`. The agent then runs `engine-muse\llama-server.exe`
(the engine of a family other than the default has a folder of its own, `engine-<family>`; an
installation without it is refused with the reason). Running the setup again starts from the
family `node.json` names; choosing Qwen again writes the Qwen engine as before. The updater keeps
`node.json`, and each release's installer carries both engines. The Windows app uses CUDA for every
family.
