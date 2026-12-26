# App versions

Part of [BOINC pilot app](../README.md).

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
apps (`docs/gateway/pilots-wanted.md`, "With `pilot_tiers`"), so a 24 GB host also finds `pilot` tasks for it. Both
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
