# Releasing

For the maintainer. Volunteers read the site page "About the binaries"
(`site/src/content/docs/node/binaries.md`).

## With every change

Every user-visible change adds its changelog entry as a file in `changelog.d/`, in the same
commit, tagged with where it applies: (node), (gateway), (site) or (docs). The format is in
[changelog.d/README.md](../changelog.d/README.md). Pull requests do not edit `CHANGELOG.md`'s
Unreleased section (the CI job `changelog` fails when one does); only a release moves entries
into `CHANGELOG.md`.

## Before a release

1. `main` is green in CI, and the changes are on prod or reviewed on staging.
2. **Dry run on GitHub:** Actions → release → "Run workflow" on the branch (or
   `gh workflow run release.yml --ref <branch>`). It builds everything, publishes nothing and
   keeps `dist/` as a 7-day artifact. A single architecture (`cuda_archs: 89-real`) is a
   faster first check; the full build takes an estimated 1 to 2 hours.
   `llama-server` is built twice, in two jobs side by side: `llama` for the node bundle (RTX 30, 40
   and 50) and `llama-old` for `aisathome-node-bundle-linux-amd64-cuda-old.tar.xz` (compute
   capability 7.0, 7.5 and 8.0; `cuda_archs_old`). Neither takes anything from the other.
   `muse` and `muse-old` build the same two at the Muse family's llama.cpp release
   (`LLAMA_PIN=muse`), for the `-muse` bundles ([node-model-families.md](node-model-families.md)).
   In a dry run, `llama-server` (most of that time) comes from the Actions cache when nothing
   that goes into it changed: the llama.cpp pin, `scripts/build-llama.sh`, the CUDA image, the
   CUDA architectures and the build command in `release.yml` make up the cache key, so a change
   to any of them builds it afresh. The job summary says which it was. A dry run's files are
   for testing only. A tag run never uses the cache: it always builds `llama-server` from
   scratch, since a cache entry is not a trusted source for a published binary.
3. **Test the artifact on a GPU** before tagging: unpack, `./install.sh --dry-run`, a real
   install with a throwaway node token from staging, one chat request through the node, then
   `uninstall.sh --purge`. Do it on at least one RTX 30 with an older driver (535) and one RTX
   40; add an RTX 50 when its build changed. The bundle for the older generations has not run on
   a card yet: before its first BOINC app versions, one task on a V100, a Turing card with 16 GB or
   more, or an A100 must pass the speed test. Nor has the Windows engine run on one (from PTX, driver
   551.78 or newer): the same holds before the first `cuda_*_old_win` app versions. On each, `aisathome-node modelcheck` must pass;
   when llama.cpp or a model file changed, record the new reference on the RTX 40 first
   ([modelcheck.md](modelcheck.md)).

## Building locally

`./scripts/build-release.sh v0.1.0 dist` builds the static node and gateway binaries
(`aisathome-node`: linux amd64/arm64, windows amd64; `aisathome-gateway`: linux amd64/arm64)
and `SHA256SUMS`; with `LLAMA_DIR` pointing at the output of `scripts/build-llama.sh` it packs
the node bundle too. `aisathome-node -version` prints the version. The Windows installer
(`AIsAtHome-node-setup-<version>.exe`) builds only on Windows with Inno Setup 6:
`node/packaging/windows/build-installer.ps1 -Version v0.1.0 -OutDir dist-win`.

## Making a release

```bash
git tag -a v0.1.0 -m "v0.1.0" && git push origin v0.1.0
```

The workflow runs the CI checks, builds the Go binaries, `llama-server` with CUDA (for both
Linux bundles), the bundles and the Windows installer (on a Windows runner; its agent must be byte-identical to
`aisathome-node-windows-amd64.exe`), writes `SHA256SUMS`, and attaches everything to a
**draft** release. The installer is attached twice, as `AIsAtHome-node-setup-<version>.exe` and
as `AIsAtHome-node-setup.exe` (the same bytes), so that the site's download button
(`releases/latest/download/AIsAtHome-node-setup.exe`) follows every release. The installer is not
signed yet: Windows shows a SmartScreen warning. Review the
draft (files, sizes, `BUILD-INFO`, generated notes). Tags with a `-` (for example
`v0.2.0-rc1`) become pre-releases.

**Sign the manifest, then publish.** The draft also carries `MANIFEST`, unsigned: the release's
version, the SHA-256 and size of its `SHA256SUMS` and of each platform's installer, the model pins and
an expiry 180 days on (`node/manifest`). The installer's `--node-release` installs only a release whose
`MANIFEST` is signed by a release key, the node's updater too (and later the one-line install): a
published release without `MANIFEST.sig` cannot be installed that way, and no node updates to it on its
own. The maintainer signs it on the
machine that holds the offline key (one manual run a release; no key is in CI or on a server). The
maintainer's signing command does these steps; by hand they are:

```bash
gh release download <tag> -p MANIFEST -p SHA256SUMS -D /tmp/sign && cd /tmp/sign
cat MANIFEST                       # the version and files are this release's
awk '$1 == "sha256sums" { print $2 "  SHA256SUMS" }' MANIFEST | sha256sum -c -
ssh-keygen -Y sign -f <release key> -n aisathome-release MANIFEST     # writes MANIFEST.sig
ssh-keygen -Y verify -f <repo>/node/manifest/allowed_signers -I aisathome-release -n aisathome-release -s MANIFEST.sig < MANIFEST
gh release upload <tag> MANIFEST.sig
```

The `verify` line is also how anyone checks a release, with the release's three files downloaded.

**When no release follows within about 150 days**, the latest manifest needs a new expiry before it
runs out (after it, installs and updates from it stop; running nodes are not affected): the signing
command's renew mode does this. By hand: download the published `MANIFEST` and `MANIFEST.sig` and run the
`verify` line below on them first (renew only a manifest a release key signed: a matching `SHA256SUMS`
proves nothing, it may have been replaced with the manifest), then
`go run ./node/manifest/write-manifest -renew MANIFEST` (a new
`expires`), sign it as above (remove the old `MANIFEST.sig` first: `ssh-keygen` does not overwrite it),
and `gh release upload --clobber <tag> MANIFEST MANIFEST.sig`.

**What the updater does with a published release** (`node/updater`): every standalone node (installed
with the Linux or the Windows installer; not BOINC tasks or containers) sees the gateway's latest release
within 6 hours and installs it at a random time within 4 hours after that, so within about 10 hours of
publishing most nodes run it. A release that pins another model, or carries a `flag` line the installed
updater does not know, is not installed on its own (the local page asks for an update by hand). The
updater compares only the default family's model pins (install.sh's `tier_model`): a release that changes
a model file of another family in `node/setup/tiers.json` needs the flag. Add the line
`flag manual-update` at the end of the draft's `MANIFEST`, `gh release upload --clobber <tag> MANIFEST`,
then sign it; nodes leave that release for an update by hand. A node
whose new release fails its speed test or does not connect within 30 minutes rolls back and does not try
that release again. **Stopping a bad release:** edit it on GitHub into a pre-release (the gateway serves
only the latest stable release, within about 15 minutes): nodes that have not installed it yet do not; to
replace it, publish a fix with a higher version.

**Model families and the updater.** The release carries `tiers.json` (`node/setup/tiers.json`, listed
in `SHA256SUMS`, so the signature covers it). An updater compares the node's own family's model files
with it ([node-model-families.md](node-model-families.md)): a release that changes them waits for an
update by hand, one that changes another family's files installs on its own. A release that changes
`default_family` moves every node without a family setting to the new family, on its own when the node's
card and disk fit a tier of it, and only when its `MANIFEST` carries `flag family-move`: add that line by
hand before signing (as any flag), and only when the release's installers carry out the move (download
the new family's files, keep the installed model until the new release is healthy, Linux and Windows).
Without the flag those nodes wait for an update by hand. On Linux a node with a family setting always
updates by hand (install.sh writes a new `node.json`). Nodes on a release before `tiers.json` judge by
the `MANIFEST`'s `model` lines (the default family's pins) only, and do not know the flag.

**The automatic update on both systems.** Before a release that changes the updater, the installers or
how the node starts, and at least once after the updater first ships, check an automatic update and a
rollback on a Linux node and a Windows node that run the release before (the updater's own "now" takes a
tag, so two signed pre-releases do for a test before the stable release). On each, as root (Linux) or in
an administrator's terminal (Windows, `& "$env:ProgramFiles\AIsAtHome\aisathome-node.exe"` for
`aisathome-node`):

1. The rollback: add `min_tps=1000` to the updater's settings (`/var/lib/aisathome-node-updater/auto-update.conf`;
   `updates\auto-update.conf` in the program folder on Windows), then `aisathome-node updater now <tag>`.
   Within about 30 minutes `aisathome-node updater status` must say the update failed (the speed test)
   and was rolled back, `aisathome-node -version` print the release before, and the node be connected.
2. The update: remove that line, `aisathome-node updater now <tag>` again. `updater status` must say the
   last update worked, `-version` print the new release, and the node be connected, its token, node id
   and settings kept.
3. Restart the updater's service (`systemctl restart aisathome-node-updater`; the Services window on
   Windows): it installs nothing again, and the local page shows "Automatic updates are on".

The logs: `journalctl -u aisathome-node-updater` and `/var/lib/aisathome-node-updater/install.log`;
`updates\updater.log` and `updates\update-setup.log` in the program folder on Windows.

**Release notes:** on the release branch, `python3 scripts/changelog.py fold v0.7.0` (add
`--dry-run` to see the result first) moves whatever is under Unreleased in `CHANGELOG.md` and
every fragment in `changelog.d/` into a new section `## [v0.7.0] — <today>`, one `### Added`,
`### Changed` and so on each, deletes the fragments and updates the compare links at the end.
Then edit that section by hand: a short lead paragraph, the order of the entries, and the
**Known issues** and **Updating a node** sections (with the update commands for a node). Commit
it as the release commit and use that text as the release's notes. A maintainer reviews the text
before the draft is published; then publish it.

**The one-line install against the draft, before publishing:** on one of the GPU machines above,
fetch the draft's bundle (`gh release download <tag> -p 'aisathome-node-bundle-linux-amd64.tar.xz'
-p SHA256SUMS -D /tmp/draft`; a draft's files are not public yet) and run the one-liner on it:
`AISATHOME_RELEASE_BASE=file:///tmp/draft sh site/public/node.sh`, answering y. It must check the
bundle, pass the dry run and install a node without an account. Reboot (the one-liner unpacks
into `/tmp`), check that the node started by itself (`aisathome-node status`; the one-liner turns on
start at boot), run the one-liner again (it must say "Existing node found: updating it, keeping its
settings" and update the node without an account it installed, keeping its token), check that
`sudo aisathome-node-uninstall` still works, and remove the node with it.
An `install.sh` change that breaks the one-liner (a flag, a question, the bundle's layout) shows
here, before anyone runs it.

**After publishing:** nothing to do for the site. The gateway reads the latest release from GitHub
every 10 minutes and serves it at `/v1/node/release` (`node_release_url`, [gateway/statistics.md](gateway/statistics.md),
"The latest node release"); the Windows download on the home page, `/node/` and `/node/windows/`
shows it in the browser: the version, the installer's size, and the button linked to that release's
own file. Check that it does, within
about 15 minutes (10 for the gateway, 5 for its cache): `curl -s https://aisathome.org/v1/node/release`.

`nodeRelease` in `site/src/data/node-release.ts` is only the build's copy: the page without
JavaScript, the JSON-LD's `softwareVersion`, and the block while the gateway does not answer (or knows
only an older release). Refresh it whenever convenient, from the values `/v1/node/release` answers.
The driver minimums and the disk and model sizes in that file are not in a release and stay
hand-kept: change them with the change that moves them (a new CUDA build, a new model).

## Changing what is built

- **llama.cpp:** change `LLAMA_TAG` and `LLAMA_COMMIT` in `scripts/build-llama.sh` together
  (`MUSE_LLAMA_TAG` and `MUSE_LLAMA_COMMIT` for the Muse family's bundles, with the `muse-*` pins
  in `node/setup/llama.go`),
  rerun the benchmarks and record a model-check reference on the new build with
  `aisathome-node modelcheck record` (a new llama.cpp moves the numbers the model check
  compares against; [modelcheck.md](modelcheck.md)), and say so in the release notes.
- **CUDA image:** update the digest in `release.yml` and the driver minimums in
  `install.sh`, the packaging README and the site page if the CUDA version changes.
- **Model:** the pin (repository, revision, file, SHA-256, size) lives in `install.sh`; keep
  the gateway's tokenizer pin (in the deployment) on the same model. A new model file (even another quant of
  the same model) needs the tiers re-measured (`tier_min_free`, the speed floor) and a new
  model-check reference, and every node switches in the same release: the network never mixes
  model files.
- **Tiers:** a change to a tier's context or KV type, or to llama.cpp, needs `tier_min_free`
  re-measured on a 16 GB and a 24 GB card (memory after load and at the peak of a prompt near
  the full context).

## Release keys

Two Ed25519 keys sign releases: the current one and a spare, each made with `ssh-keygen -t ed25519`,
protected by a passphrase and kept offline, apart from each other. Their public halves are in
`node/manifest/allowed_signers`, built into the node, with copies in `install.sh` (and later the one-line
install and the site) that a test keeps equal. A release signed by either is good. To replace a key
(lost, or suspected), sign a release with the other one that ships the new pair; nodes trust the new pair
from that release on. Making a key and every signing run are the maintainer's own steps.

## Not done yet

Build provenance (for example GitHub artifact attestations), reproducible builds that others can
verify, and a code-signing certificate for the Windows installer.
