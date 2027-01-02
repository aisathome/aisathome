#!/usr/bin/env bash
# shellcheck disable=SC2016 # (whole file) the single-quoted $ are in stub scripts and in node.sh lines it matches
# Tests for site/public/node.sh (the one-line install without an account, and the update of a node that
# is there already) against a fake release: it checks the bundle against SHA256SUMS, runs the installer's
# checks first, asks at the terminal (here a file) and, only on yes, installs a new node with --anonymous
# and start at boot (--enable-at-boot), or updates an installed one with no account option, as the
# installer updates a node at a terminal. It takes the bundle for the machine's cards: the one for compute
# capability 7.0, 7.5 and 8.0 or the first one, the installed engine's kind on an update when nvidia-smi
# cannot say, and none on a machine with both kinds. What the real installer then does with each kind of installed
# token (linked, without an account, from before v0.6.0) is tested in node/packaging/linux/handoff_test.sh.
#
# SPDX-License-Identifier: Apache-2.0
set -uo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
script="$root/site/public/node.sh"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
fails=0
fail() { echo "FAIL: $1" >&2; fails=$((fails + 1)); }

rel="$tmp/release"; mkdir -p "$rel/b/aisathome-node-bundle-linux-amd64"
# A fake bundle: install.sh records how it was called and, when it installs, the first line of its
# stdin (the terminal's answer file, so it reads the terminal); bin/aisathome-node is v0.7.0.
mkdir -p "$rel/b/aisathome-node-bundle-linux-amd64/bin"
cat > "$rel/b/aisathome-node-bundle-linux-amd64/install.sh" <<'SH'
#!/bin/sh
echo "install.sh${*:+ $*}" >> "$CALLS"
case "$*" in *--dry-run*) [ -z "${DRY_FAIL:-}" ] || exit 1; exit 0 ;; esac
read -r line || line=""
echo "stdin: $line" >> "$CALLS.stdin"
exit 0
SH
printf '#!/bin/sh\n[ "$1" = -version ] && echo "aisathome-node v0.7.0"\n' > "$rel/b/aisathome-node-bundle-linux-amd64/bin/aisathome-node"
chmod +x "$rel/b/aisathome-node-bundle-linux-amd64/install.sh" "$rel/b/aisathome-node-bundle-linux-amd64/bin/aisathome-node"
(cd "$rel/b" && tar -cJf "$rel/aisathome-node-bundle-linux-amd64.tar.xz" aisathome-node-bundle-linux-amd64)
(cd "$rel" && sha256sum aisathome-node-bundle-linux-amd64.tar.xz > SHA256SUMS)

# run <answer>: node.sh piped into sh as the one-liner does, the answer on the "terminal". The machine is
# $tmp/root (empty: a fresh machine).
mkdir -p "$tmp/root"
# sleep: a twentieth of a second, whatever node.sh asks (its download loop waits a second a turn; no
# check here depends on the wait)
mkdir -p "$tmp/stubs"; printf '#!/bin/sh\nexec /bin/sleep 0.05\n' > "$tmp/stubs/sleep"; chmod +x "$tmp/stubs/sleep"
# nvidia-smi: the cards of $FAKE_CARDS ("name, compute capability" lines; default one RTX 3090), or a
# driver that does not work (FAKE_CARDS=fail).
cat > "$tmp/stubs/nvidia-smi" <<'SH'
#!/bin/sh
[ "${FAKE_CARDS:-}" != fail ] || { echo "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver." >&2; exit 9; }
printf '%b\n' "${FAKE_CARDS:-NVIDIA GeForce RTX 3090, 8.6}"
SH
chmod +x "$tmp/stubs/nvidia-smi"
run() {
  printf '%s\n' "$1" > "$tmp/tty"; : > "$tmp/calls"; rm -f "$tmp/calls.stdin"
  out="$(CALLS="$tmp/calls" AISATHOME_RELEASE_BASE="file://$rel" AISATHOME_SUDO="" AISATHOME_TTY="$tmp/tty" TMPDIR="$tmp" \
    AISATHOME_ROOT="$tmp/root" PATH="$tmp/stubs:$PATH" sh < "$script" 2>&1)"; code=$?
  calls="$(cat "$tmp/calls")" stdin="$(cat "$tmp/calls.stdin" 2>/dev/null)"
}

run y
[[ $code -eq 0 ]] || fail "yes: exit $code: $out"
[[ "$calls" == $'install.sh --dry-run --anonymous --enable-at-boot\ninstall.sh --anonymous --enable-at-boot' ]] || fail "yes: calls were: $calls"
for want in "does science work only, never people's chats, and earns no credit" "You must be 18 or older" "https://aisathome.org/about/terms/" "Install? [y/N]" ": OK" "MB downloaded" \
  "The node starts at boot" "sudo systemctl disable aisathome-llama aisathome-node"; do
  [[ "$out" == *"$want"* ]] || fail "yes: the output lacks '$want'"
done
[[ "$stdin" == "stdin: y" ]] || fail "yes: the installer did not read the terminal ($stdin)"
[[ "$out" != *"Existing node"* ]] || fail "yes: a fresh machine taken for an update"

for no in n "" maybe; do
  run "$no"
  [[ $code -eq 0 && "$calls" == "install.sh --dry-run --anonymous --enable-at-boot" ]] || fail "answer '$no': installed anyway ($calls)"
  [[ "$out" == *"Nothing was installed"* ]] || fail "answer '$no': no message"
done

# A machine with a node already: an update, with no account option and no --enable-at-boot (the node keeps
# its token, settings and boot choice; a token from before v0.6.0 gets the installer's link question at
# the terminal), saying so and naming both versions. Found by its unit or by its program.
mkdir -p "$tmp/root/etc/systemd/system" "$tmp/root/opt/aisathome-node/bin"
: > "$tmp/root/etc/systemd/system/aisathome-node.service"
printf '#!/bin/sh\n[ "$1" = -version ] && echo "aisathome-node v0.6.0"\n' > "$tmp/root/opt/aisathome-node/bin/aisathome-node"
chmod +x "$tmp/root/opt/aisathome-node/bin/aisathome-node"
run y
[[ $code -eq 0 ]] || fail "update: exit $code: $out"
[[ "$calls" == $'install.sh --dry-run\ninstall.sh' ]] || fail "update: calls were: $calls"
[[ "$stdin" == "stdin: y" ]] || fail "update: the installer did not read the terminal ($stdin)"
for want in "Existing node found: updating it, keeping its settings (v0.6.0 -> v0.7.0)" "Update? [y/N]" \
  "keeps its token (linked to an" "whether it
starts at boot" "installed before v0.6.0 is linked to your account again"; do
  [[ "$out" == *"$want"* ]] || fail "update: the output lacks '$want'"
done
for not in "Install? [y/N]" "earns no credit" "--anonymous" "--enable-at-boot"; do
  [[ "$out" != *"$not"* ]] || fail "update: the output has '$not'"
done
run n
[[ $code -eq 0 && "$calls" == "install.sh --dry-run" && "$out" == *"Nothing was installed"* ]] || fail "update, n: installed anyway ($calls)"
rm "$tmp/root/etc/systemd/system/aisathome-node.service"
run y
[[ "$calls" == $'install.sh --dry-run\ninstall.sh' && "$out" == *"(v0.6.0 -> v0.7.0)"* ]] || fail "update, program only: calls $calls"
: > "$tmp/root/etc/systemd/system/aisathome-node.service"; rm "$tmp/root/opt/aisathome-node/bin/aisathome-node"
run y
[[ "$calls" == $'install.sh --dry-run\ninstall.sh' && "$out" == *"(an unknown version -> v0.7.0)"* ]] || fail "update, unit only: calls $calls: $out"
printf 'y\n' > "$tmp/tty"; : > "$tmp/calls"
out="$(CALLS="$tmp/calls" AISATHOME_RELEASE_BASE="file://$rel" AISATHOME_GATEWAY_URL=wss://api.staging.example.org/v1/node/connect \
  AISATHOME_SUDO="" AISATHOME_TTY="$tmp/tty" TMPDIR="$tmp" AISATHOME_ROOT="$tmp/root" sh < "$script" 2>&1)"; code=$?
want=$'install.sh --dry-run --gateway-url wss://api.staging.example.org/v1/node/connect\ninstall.sh --gateway-url wss://api.staging.example.org/v1/node/connect'
[[ $code -eq 0 && "$(cat "$tmp/calls")" == "$want" ]] || fail "update, gateway: calls were: $(cat "$tmp/calls")"
# A test site's copy has its gateway as the built-in default: that is for new nodes; an installed node keeps its
# own gateway (no --gateway-url), while a fresh machine gets the test site's.
sed 's|^gateway="${AISATHOME_GATEWAY_URL:-}"$|gateway="${AISATHOME_GATEWAY_URL:-wss://api.staging.example.org/v1/node/connect}"|' "$script" > "$tmp/site-node.sh"
grep -q 'api.staging.example.org' "$tmp/site-node.sh" || fail "the test site's copy was not made"
site_run() {
  printf 'y\n' > "$tmp/tty"; : > "$tmp/calls"
  out="$(CALLS="$tmp/calls" AISATHOME_RELEASE_BASE="file://$rel" AISATHOME_SUDO="" AISATHOME_TTY="$tmp/tty" TMPDIR="$tmp" \
    AISATHOME_ROOT="$tmp/root" sh < "$tmp/site-node.sh" 2>&1)"; code=$?
}
site_run
[[ $code -eq 0 && "$(cat "$tmp/calls")" == $'install.sh --dry-run\ninstall.sh' ]] || fail "update, a test site's default gateway: calls were: $(cat "$tmp/calls")"
# A release candidate names itself in full.
printf '#!/bin/sh\n[ "$1" = -version ] && echo "aisathome-node v0.8.0-rc1"\n' > "$tmp/root/opt/aisathome-node/bin/aisathome-node"
chmod +x "$tmp/root/opt/aisathome-node/bin/aisathome-node"
run y
[[ "$out" == *"(v0.8.0-rc1 -> v0.7.0)"* ]] || fail "update, release candidate: $out"
rm -rf "$tmp/root"; mkdir -p "$tmp/root"
site_run
want=$'install.sh --dry-run --anonymous --enable-at-boot --gateway-url wss://api.staging.example.org/v1/node/connect\ninstall.sh --anonymous --enable-at-boot --gateway-url wss://api.staging.example.org/v1/node/connect'
[[ $code -eq 0 && "$(cat "$tmp/calls")" == "$want" ]] || fail "fresh, a test site's default gateway: calls were: $(cat "$tmp/calls")"

# The bundle for the machine's cards. A second fake bundle, for the older generations: its installer says
# which one it is in the calls.
ob=aisathome-node-bundle-linux-amd64-cuda-old
mkdir -p "$rel/b/$ob/bin"
sed 's/^echo "install.sh/echo "cuda-old install.sh/' "$rel/b/aisathome-node-bundle-linux-amd64/install.sh" > "$rel/b/$ob/install.sh"
cp "$rel/b/aisathome-node-bundle-linux-amd64/bin/aisathome-node" "$rel/b/$ob/bin/"
chmod +x "$rel/b/$ob/install.sh"
(cd "$rel/b" && tar -cJf "$rel/$ob.tar.xz" "$ob")
(cd "$rel" && sha256sum aisathome-node-bundle-linux-amd64.tar.xz "$ob.tar.xz" > SHA256SUMS)
fresh=' --dry-run --anonymous --enable-at-boot'
for cards in "Tesla V100-SXM2-32GB, 7.0" "NVIDIA TITAN RTX, 7.5" "NVIDIA A100-SXM4-40GB, 8.0" "Quadro RTX 8000, 7.5\nQuadro RTX 8000, 7.5"; do
  FAKE_CARDS="$cards" run y
  [[ $code -eq 0 && "$calls" == "cuda-old install.sh$fresh"$'\n'"cuda-old install.sh --anonymous --enable-at-boot" ]] || fail "$cards: exit $code, calls: $calls: $out"
  [[ "$out" == *"a generation before the RTX 30 series: taking the bundle built for it ($ob)"* && "$out" == *"$ob.tar.xz: OK"* ]] || fail "$cards: $out"
done
# Every other card gets the first bundle, also one that no bundle has code for (its installer says so).
for cards in "NVIDIA GeForce RTX 3090, 8.6" "NVIDIA GeForce RTX 4090, 8.9" "NVIDIA GeForce RTX 5090, 12.0" "NVIDIA H100 80GB HBM3, 9.0" \
  "NVIDIA GeForce GTX 1080 Ti, 6.1" "NVIDIA GeForce RTX 3090, 8.6\nNVIDIA GeForce RTX 4090, 8.9"; do
  FAKE_CARDS="$cards" run y
  [[ $code -eq 0 && "$calls" == "install.sh$fresh"$'\n'"install.sh --anonymous --enable-at-boot" ]] || fail "$cards: exit $code, calls: $calls: $out"
  [[ "$out" != *"cuda-old"* ]] || fail "$cards: the older generations' bundle: $out"
done
# A machine with both kinds: nothing is downloaded or run, and the message names the cards.
for cards in "NVIDIA GeForce RTX 3090, 8.6\nNVIDIA TITAN RTX, 7.5" "NVIDIA TITAN RTX, 7.5\nNVIDIA GeForce GTX 1080, 6.1"; do
  FAKE_CARDS="$cards" run y
  [[ $code -ne 0 && -z "$calls" && "$out" == *"NVIDIA cards of two kinds"* && "$out" == *"  NVIDIA TITAN RTX, 7.5"* && "$out" == *"Nothing was downloaded"* ]] ||
    fail "both kinds ($cards): exit $code, calls: $calls: $out"
  [[ "$out" != *"Downloading"* ]] || fail "both kinds ($cards): a download"
done
# nvidia-smi cannot say (no driver, a broken one, a driver without the field): a fresh machine gets the
# first bundle, whose installer names the fault.
for cards in fail 'Field "compute_cap" is not a valid field to query.'; do
  FAKE_CARDS="$cards" run y
  [[ $code -eq 0 && "$calls" == "install.sh$fresh"$'\n'"install.sh --anonymous --enable-at-boot" ]] || fail "no answer from nvidia-smi ($cards): calls: $calls: $out"
done
# An update makes the same choice again: from the card, and from the installed engine when nvidia-smi
# cannot say (never from the installed engine against the card: a changed card gets its own bundle).
mkdir -p "$tmp/root/opt/aisathome-node/bin"
printf '#!/bin/sh\n[ "$1" = -version ] && echo "aisathome-node v0.6.0"\n' > "$tmp/root/opt/aisathome-node/bin/aisathome-node"
chmod +x "$tmp/root/opt/aisathome-node/bin/aisathome-node"
printf 'backend=cuda\ncompute_caps=7.0 7.5 8.0\n' > "$tmp/root/opt/aisathome-node/BUILD-INFO"
FAKE_CARDS="NVIDIA TITAN RTX, 7.5" run y
[[ $code -eq 0 && "$calls" == $'cuda-old install.sh --dry-run\ncuda-old install.sh' && "$out" == *"Existing node found"* ]] || fail "update, an older card: calls: $calls: $out"
FAKE_CARDS=fail run y
[[ $code -eq 0 && "$calls" == $'cuda-old install.sh --dry-run\ncuda-old install.sh' ]] || fail "update, no answer from nvidia-smi, an older engine installed: calls: $calls: $out"
[[ "$out" == *"taking the bundle of the installed engine's kind"* ]] || fail "update, no answer from nvidia-smi: no word of it: $out"
FAKE_CARDS="NVIDIA GeForce RTX 4090, 8.9" run y
[[ $code -eq 0 && "$calls" == $'install.sh --dry-run\ninstall.sh' ]] || fail "update, the card changed to an RTX 40: calls: $calls: $out"
printf 'backend=cuda\ncompute_caps=8.6 8.9 12.0\n' > "$tmp/root/opt/aisathome-node/BUILD-INFO"
FAKE_CARDS=fail run y
[[ $code -eq 0 && "$calls" == $'install.sh --dry-run\ninstall.sh' && "$out" != *"cuda-old"* ]] || fail "update, no answer from nvidia-smi, the first engine installed: calls: $calls: $out"
FAKE_CARDS="Tesla V100-SXM2-32GB, 7.0" run y
[[ $code -eq 0 && "$calls" == $'cuda-old install.sh --dry-run\ncuda-old install.sh' ]] || fail "update, the card changed to a V100: calls: $calls: $out"
rm -rf "$tmp/root"; mkdir -p "$tmp/root"

# The model family: --family muse (sh -s -- --family muse) takes the Muse bundles of the card's kind and
# passes --family muse on; an update without --family keeps the installed engine's family (its BUILD-INFO).
for mb in aisathome-node-bundle-linux-amd64-muse aisathome-node-bundle-linux-amd64-muse-cuda-old; do
  mkdir -p "$rel/b/$mb/bin"
  sed "s/^echo \"install.sh/echo \"${mb#aisathome-node-bundle-linux-amd64-} install.sh/" "$rel/b/aisathome-node-bundle-linux-amd64/install.sh" > "$rel/b/$mb/install.sh"
  cp "$rel/b/aisathome-node-bundle-linux-amd64/bin/aisathome-node" "$rel/b/$mb/bin/"
  chmod +x "$rel/b/$mb/install.sh"
  (cd "$rel/b" && tar -cJf "$rel/$mb.tar.xz" "$mb")
done
(cd "$rel" && sha256sum aisathome-node-bundle-linux-amd64*.tar.xz > SHA256SUMS)
frun() {  # frun <answer> <node.sh options...>: run with options, as sh -s -- <options>
  local a="$1"; shift
  printf '%s\n' "$a" > "$tmp/tty"; : > "$tmp/calls"; rm -f "$tmp/calls.stdin"
  out="$(CALLS="$tmp/calls" AISATHOME_RELEASE_BASE="file://$rel" AISATHOME_SUDO="" AISATHOME_TTY="$tmp/tty" TMPDIR="$tmp" \
    AISATHOME_ROOT="$tmp/root" PATH="$tmp/stubs:$PATH" sh -s -- "$@" < "$script" 2>&1)"; code=$?
  calls="$(cat "$tmp/calls")"
}
frun y --family muse
[[ $code -eq 0 && "$calls" == $'muse install.sh --dry-run --anonymous --enable-at-boot --family muse\nmuse install.sh --anonymous --enable-at-boot --family muse' ]] ||
  fail "fresh, --family muse: exit $code, calls: $calls: $out"
[[ "$out" == *"aisathome-node-bundle-linux-amd64-muse.tar.xz: OK"* ]] || fail "fresh, --family muse: not the Muse bundle: $out"
FAKE_CARDS="NVIDIA TITAN RTX, 7.5" frun y --family muse
[[ $code -eq 0 && "$calls" == "muse-cuda-old install.sh --dry-run --anonymous --enable-at-boot --family muse"* ]] || fail "fresh, --family muse, older card: calls: $calls: $out"
frun y --family qwen
[[ $code -eq 0 && "$calls" == $'install.sh --dry-run --anonymous --enable-at-boot --family qwen\ninstall.sh --anonymous --enable-at-boot --family qwen' ]] || fail "fresh, --family qwen: calls: $calls"
for bad in "--family" "--family llama" "--tier big"; do
  # shellcheck disable=SC2086 # the options split on purpose
  frun y $bad
  [[ $code -ne 0 && -z "$calls" && "$out" == *"node.sh: "* ]] || fail "options '$bad': exit $code, calls: $calls: $out"
done
# An update of a Muse node: its bundle, and --family muse for its installer (whose dry run, without sudo,
# cannot read the node's own setting).
mkdir -p "$tmp/root/opt/aisathome-node/bin"
printf '#!/bin/sh\n[ "$1" = -version ] && echo "aisathome-node v0.6.0"\n' > "$tmp/root/opt/aisathome-node/bin/aisathome-node"
chmod +x "$tmp/root/opt/aisathome-node/bin/aisathome-node"
printf 'backend=cuda\ncompute_caps=8.6 8.9 12.0\nmodel_family=muse\n' > "$tmp/root/opt/aisathome-node/BUILD-INFO"
frun y
[[ $code -eq 0 && "$calls" == $'muse install.sh --dry-run --family muse\nmuse install.sh --family muse' && "$out" == *"serves the muse model family"* ]] || fail "update, a Muse node: calls: $calls: $out"
printf 'backend=cuda\ncompute_caps=7.0 7.5 8.0\nmodel_family=muse\n' > "$tmp/root/opt/aisathome-node/BUILD-INFO"
FAKE_CARDS=fail frun y
[[ $code -eq 0 && "$calls" == $'muse-cuda-old install.sh --dry-run --family muse\nmuse-cuda-old install.sh --family muse' ]] || fail "update, an older Muse node, no nvidia-smi: calls: $calls: $out"
# --family moves an installed node: the family's bundle, with --family for its installer.
FAKE_CARDS="NVIDIA TITAN RTX, 7.5" frun y --family qwen
[[ $code -eq 0 && "$calls" == $'cuda-old install.sh --dry-run --family qwen\ncuda-old install.sh --family qwen' ]] || fail "update, a Muse node to qwen: calls: $calls: $out"
printf 'backend=cuda\ncompute_caps=8.6 8.9 12.0\n' > "$tmp/root/opt/aisathome-node/BUILD-INFO"
frun y --family muse
[[ $code -eq 0 && "$calls" == $'muse install.sh --dry-run --family muse\nmuse install.sh --family muse' ]] || fail "update, a Qwen node to muse: calls: $calls: $out"
frun y
[[ $code -eq 0 && "$calls" == $'install.sh --dry-run\ninstall.sh' ]] || fail "update, a Qwen node: calls: $calls: $out"
rm -rf "$tmp/root"; mkdir -p "$tmp/root"
(cd "$rel" && sha256sum aisathome-node-bundle-linux-amd64.tar.xz aisathome-node-bundle-linux-amd64-cuda-old.tar.xz > SHA256SUMS)

# Piped (no terminal), the download shows plain lines, not curl's bar.
[[ "$out" != *"#"* && "$out" != *$'\r'* ]] || fail "yes: a progress bar in piped output"
# A download that fails says so (and nothing is installed).
mv "$rel/aisathome-node-bundle-linux-amd64.tar.xz" "$tmp/bundle.keep"
run y
[[ $code -ne 0 && -z "$calls" && "$out" == *"download failed"* ]] || fail "a failed download: exit $code: $out"
mv "$tmp/bundle.keep" "$rel/aisathome-node-bundle-linux-amd64.tar.xz"

# A bundle that does not match SHA256SUMS is never unpacked or run.
cp "$rel/SHA256SUMS" "$tmp/sums.ok"
echo "0000000000000000000000000000000000000000000000000000000000000000  aisathome-node-bundle-linux-amd64.tar.xz" > "$rel/SHA256SUMS"
run y
[[ $code -ne 0 && -z "$calls" ]] || fail "a bad checksum: exit $code, calls $calls"
[[ "$out" == *"does not match SHA256SUMS"* ]] || fail "a bad checksum: no message: $out"
cp "$tmp/sums.ok" "$rel/SHA256SUMS"

# Failed checks: no install.
DRY_FAIL=1 run y
[[ $code -ne 0 && "$calls" == "install.sh --dry-run --anonymous --enable-at-boot" ]] || fail "failed checks: exit $code, calls $calls"

# No terminal to ask on: nothing is downloaded or installed.
printf '' > "$tmp/calls"
out="$(CALLS="$tmp/calls" AISATHOME_RELEASE_BASE="file://$rel" AISATHOME_SUDO="" AISATHOME_TTY="$tmp/none" TMPDIR="$tmp" AISATHOME_ROOT="$tmp/root" sh < "$script" 2>&1)"; code=$?
[[ $code -ne 0 && ! -s "$tmp/calls" && "$out" == *"needs a terminal"* ]] || fail "no terminal: exit $code: $out"

# A test site's copy names its gateway: both installer runs get it.
printf 'y\n' > "$tmp/tty"; : > "$tmp/calls"
out="$(CALLS="$tmp/calls" AISATHOME_RELEASE_BASE="file://$rel" AISATHOME_GATEWAY_URL=wss://api.staging.example.org/v1/node/connect \
  AISATHOME_SUDO="" AISATHOME_TTY="$tmp/tty" TMPDIR="$tmp" AISATHOME_ROOT="$tmp/root" sh < "$script" 2>&1)"; code=$?
want=$'install.sh --dry-run --anonymous --enable-at-boot --gateway-url wss://api.staging.example.org/v1/node/connect\ninstall.sh --anonymous --enable-at-boot --gateway-url wss://api.staging.example.org/v1/node/connect'
[[ $code -eq 0 && "$(cat "$tmp/calls")" == "$want" ]] || fail "gateway: calls were: $(cat "$tmp/calls")"
# The two defaults are single lines a test site can replace.
grep -q '^base="${AISATHOME_RELEASE_BASE:-https://github.com/aisathome/aisathome/releases/latest/download}"$' "$script" || fail "no base line"
grep -q '^gateway="${AISATHOME_GATEWAY_URL:-}"$' "$script" || fail "no gateway line"

grep -q '^set -eu$' "$script" || fail "node.sh does not stop on errors"
sh -n "$script" || fail "node.sh is not valid sh"

if [[ $fails -gt 0 ]]; then echo "node.sh: $fails failed" >&2; exit 1; fi
echo "node.sh: all tests passed"
