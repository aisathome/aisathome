#!/usr/bin/env bash
# Build static release binaries and their SHA256SUMS into an empty directory.
#
#   [LLAMA_DIR=<dir>] [LLAMA_OLD_DIR=<dir>] [WIN_LLAMA_DIR=<dir>] [VULKAN_DIR=<dir> WIN_VULKAN_DIR=<dir>] \
#     [MUSE_LLAMA_DIR=<dir> ... MUSE_WIN_VULKAN_DIR=<dir>] ./scripts/build-release.sh <version> <outdir>
#
# Assets are named aisathome-<command>-<os>-<arch>[.exe]; install.sh relies on that.
# With LLAMA_DIR (the output of scripts/build-llama.sh) it also packs the prebuilt node
# bundle aisathome-node-bundle-linux-amd64.tar.xz: install.sh, aisathome-node, llama-server
# and its libraries, ready for `sudo ./install.sh`. With LLAMA_OLD_DIR (the output of
# scripts/build-llama.sh with CUDA_ARCHS="70-real;75-real;80-real") it packs the same layout as
# aisathome-node-bundle-linux-amd64-cuda-old.tar.xz, for NVIDIA cards older than the RTX 30 series
# (site/public/node.sh takes it for such a card; the BOINC pilot's cuda_*_old app versions); the first
# bundle is the same with or without it.
# With WIN_LLAMA_DIR (fetch-llama's llama/
# folder: the pinned upstream Windows build, llama-server.exe beside its DLLs) it packs the
# Windows engine bundle aisathome-node-bundle-windows-amd64.tar.xz for the BOINC pilot's Windows
# app versions: bin/ with that folder, BUILD-INFO (fetch-llama -info), the licences. VULKAN_DIR and
# WIN_VULKAN_DIR (fetch-llama -build linux-vulkan, windows-vulkan) give the same for AMD cards:
# aisathome-node-bundle-linux-amd64-vulkan.tar.xz and aisathome-node-bundle-windows-amd64-vulkan.tar.xz,
# the engine alone.
# The Muse model family's engine (a newer llama.cpp release) has bundles of its own, with -muse after the
# platform: MUSE_LLAMA_DIR and MUSE_LLAMA_OLD_DIR (scripts/build-llama.sh with LLAMA_PIN=muse) give
# aisathome-node-bundle-linux-amd64-muse.tar.xz and -linux-amd64-muse-cuda-old.tar.xz; MUSE_WIN_LLAMA_DIR,
# MUSE_VULKAN_DIR and MUSE_WIN_VULKAN_DIR (fetch-llama -build muse-windows-cuda, muse-linux-vulkan,
# muse-windows-vulkan) give -windows-amd64-muse, -linux-amd64-muse-vulkan and -windows-amd64-muse-vulkan.
# A Muse bundle whose engine is older than the family needs fails the build. Every ELF file in a Linux
# bundle must run on glibc 2.35 and libstdc++ GLIBCXX_3.4.30 (Ubuntu 22.04), or the build fails.
#
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

[[ $# -eq 2 ]] || { sed -n '2,30p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }
version="$1" out="$2"
[[ "$version" =~ ^[A-Za-z0-9._-]+$ ]] || { echo "bad version: $version" >&2; exit 2; }
mkdir -p "$out"
[[ -z "$(ls -A "$out")" ]] || { echo "$out is not empty" >&2; exit 1; }
out="$(cd "$out" && pwd)"
for v in LLAMA_DIR LLAMA_OLD_DIR WIN_LLAMA_DIR VULKAN_DIR WIN_VULKAN_DIR \
  MUSE_LLAMA_DIR MUSE_LLAMA_OLD_DIR MUSE_WIN_LLAMA_DIR MUSE_VULKAN_DIR MUSE_WIN_VULKAN_DIR; do
  if [[ -n "${!v:-}" ]]; then d="$(cd "${!v}" && pwd)"; printf -v "$v" '%s' "$d"; fi
done
cd "$(dirname "$0")/.."
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
# Reproducible archives: sorted, root-owned, timestamps from the last commit.
mtime="$(git log -1 --format=%ct 2>/dev/null || date +%s)"
# The oldest llama.cpp build the Muse family runs on (node/setup/tiers.json, families.muse.min_llama_build;
# drift_test.go keeps the two equal).
muse_min_build=13681
# The newest glibc and libstdc++ symbol versions a Linux bundle may need: Ubuntu 22.04's. MAX_GLIBC and
# MAX_GLIBCXX are for scripts/bundle_test.sh only.
max_glibc="${MAX_GLIBC:-2.35}" max_glibcxx="${MAX_GLIBCXX:-3.4.30}"
newer() { [[ "$1" != "$2" && "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -n1)" = "$1" ]]; }  # newer <a> <b>: a > b
glibc_check() {  # glibc_check <bundle>: no ELF file in $stage/<bundle> needs a newer glibc or libstdc++
  command -v objdump >/dev/null || { echo "objdump (binutils) is needed for the glibc check of $1" >&2; exit 1; }
  local f v
  while IFS= read -r -d '' f; do
    [[ "$(head -c4 "$f" | od -An -tx1 | tr -d ' \n')" = 7f454c46 ]] || continue
    # objdump -p's version references: the symbol versions the file needs of its libraries. A
    # non-numeric one (GLIBC_ABI_DT_RELR, glibc 2.36) is newer than 2.35 too.
    if objdump -p "$f" | grep -qE ' GLIBC_ABI_[A-Z0-9_]+$'; then
      echo "$1: ${f#"$stage/"} needs $(objdump -p "$f" | grep -oE 'GLIBC_ABI_[A-Z0-9_]+$' | head -n1); the bundle must run on glibc $max_glibc (Ubuntu 22.04)" >&2; exit 1
    fi
    v="$(objdump -p "$f" | sed -n 's/.* GLIBC_\([0-9][0-9.]*\)$/\1/p' | sort -V | tail -n1)"
    if [[ -n "$v" ]] && newer "$v" "$max_glibc"; then
      echo "$1: ${f#"$stage/"} needs GLIBC_$v; the bundle must run on glibc $max_glibc (Ubuntu 22.04)" >&2; exit 1
    fi
    v="$(objdump -p "$f" | sed -n 's/.* GLIBCXX_\([0-9][0-9.]*\)$/\1/p' | sort -V | tail -n1)"
    if [[ -n "$v" ]] && newer "$v" "$max_glibcxx"; then
      echo "$1: ${f#"$stage/"} needs GLIBCXX_$v; the bundle must run on libstdc++ GLIBCXX_$max_glibcxx (Ubuntu 22.04)" >&2; exit 1
    fi
  done < <(find "$stage/$1" -type f -print0)
}
muse_check() {  # muse_check <bundle>: its BUILD-INFO names a llama.cpp build the Muse family runs on
  local tag
  tag="$(sed -n 's/^llama_cpp_tag=//p' "$stage/$1/BUILD-INFO" | head -n1)"
  if ! [[ "$tag" =~ ^b([0-9]+)$ ]] || (( 10#${BASH_REMATCH[1]} < muse_min_build )); then
    echo "$1: llama.cpp ${tag:-of no tag}; the Muse family needs b$muse_min_build or newer (LLAMA_PIN=muse)" >&2; exit 1
  fi
}
pack() {  # pack <bundle>: $stage/<bundle> into $out/<bundle>.tar.xz
  [[ "$1" != *-linux-* ]] || glibc_check "$1"
  [[ "$1" != *-muse* ]] || muse_check "$1"
  echo "packing $1.tar.xz ($(du -sh "$stage/$1" | cut -f1) unpacked)"
  tar --sort=name --owner=0 --group=0 --numeric-owner --mode='u+rwX,go+rX,go-w' --mtime="@$mtime" -C "$stage" -cf - "$1" |
    xz -T0 -9 > "$out/$1.tar.xz"
  rm -rf "${stage:?}/$1"  # a release packs many engines of about 1.4 GB each: free the disk as it goes
}

targets=(node/linux/amd64 node/linux/arm64 node/windows/amd64 gateway/linux/amd64 gateway/linux/arm64)
for t in "${targets[@]}"; do
  IFS=/ read -r cmd os arch <<<"$t"
  ext=""; [[ $os = windows ]] && ext=.exe
  name="aisathome-$cmd-$os-$arch$ext"
  echo "building $name ($version)"
  # The node reports node.Version (logs, -version, the gateway's hello, the local UI). The
  # linker ignores -X for a variable that a command does not link.
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X main.version=$version -X github.com/aisathome/aisathome/node.Version=$version" \
    -o "$out/$name" "./$cmd/cmd/aisathome-$cmd"
done
# node_bundle <bundle> <the output of scripts/build-llama.sh> <its variable's name>: the node bundle.
node_bundle() {
  local bundle="$1" dir="$2"
  [[ -x "$dir/bin/llama-server" && -f "$dir/BUILD-INFO" ]] ||
    { echo "$3=$dir: no bin/llama-server and BUILD-INFO (see scripts/build-llama.sh)" >&2; exit 1; }
  mkdir -p "$stage/$bundle"
  cp -a "$dir/." "$stage/$bundle/"
  install -m 0755 "$out/aisathome-node-linux-amd64" "$stage/$bundle/bin/aisathome-node"
  install -m 0755 node/packaging/linux/install.sh node/packaging/linux/uninstall.sh node/packaging/linux/rollback.sh "$stage/$bundle/"
  install -m 0644 LICENSE node/packaging/linux/README.md node/packaging/linux/THIRD_PARTY_NOTICES.md "$stage/$bundle/"
  # One aisathome_version line, also when the folder is an unpacked older bundle (which has one).
  sed -i '/^aisathome_version=/d; /^model_family=/d' "$stage/$bundle/BUILD-INFO"
  echo "aisathome_version=$version" >> "$stage/$bundle/BUILD-INFO"
  # A Muse bundle says so: site/public/node.sh reads it in the installed BUILD-INFO to update such a node
  # from its family's bundle.
  [[ "$bundle" != *-muse* ]] || echo "model_family=muse" >> "$stage/$bundle/BUILD-INFO"
  pack "$bundle"
}
if [[ -n "${LLAMA_DIR:-}" ]]; then
  node_bundle aisathome-node-bundle-linux-amd64 "$LLAMA_DIR" LLAMA_DIR
fi
# The same for the older NVIDIA generations. Its engine must not be the first bundle's under another
# name: its BUILD-INFO has to name a compute capability from 7.0 to 8.0.
if [[ -n "${LLAMA_OLD_DIR:-}" ]]; then
  grep -qE '^compute_caps=(.* )?(7\.[0-9]|8\.0)( |$)' "$LLAMA_OLD_DIR/BUILD-INFO" 2>/dev/null ||
    { echo "LLAMA_OLD_DIR=$LLAMA_OLD_DIR: its BUILD-INFO names no compute capability from 7.0 to 8.0 (CUDA_ARCHS=\"70-real;75-real;80-real\")" >&2; exit 1; }
  node_bundle aisathome-node-bundle-linux-amd64-cuda-old "$LLAMA_OLD_DIR" LLAMA_OLD_DIR
fi
# The Muse family's node bundles, the same way.
if [[ -n "${MUSE_LLAMA_DIR:-}" ]]; then
  node_bundle aisathome-node-bundle-linux-amd64-muse "$MUSE_LLAMA_DIR" MUSE_LLAMA_DIR
fi
if [[ -n "${MUSE_LLAMA_OLD_DIR:-}" ]]; then
  grep -qE '^compute_caps=(.* )?(7\.[0-9]|8\.0)( |$)' "$MUSE_LLAMA_OLD_DIR/BUILD-INFO" 2>/dev/null ||
    { echo "MUSE_LLAMA_OLD_DIR=$MUSE_LLAMA_OLD_DIR: its BUILD-INFO names no compute capability from 7.0 to 8.0 (CUDA_ARCHS=\"70-real;75-real;80-real\")" >&2; exit 1; }
  node_bundle aisathome-node-bundle-linux-amd64-muse-cuda-old "$MUSE_LLAMA_OLD_DIR" MUSE_LLAMA_OLD_DIR
fi
# engine_bundle <bundle> <fetch-llama's folder> <its -build> <program> <notices>: an engine-only bundle.
engine_bundle() {
  [[ -f "$2/$4" ]] || { echo "$2: no $4 (see node/packaging/windows/fetch-llama, -build $3)" >&2; exit 1; }
  mkdir -p "$stage/$1/bin"
  cp -a "$2/." "$stage/$1/bin/"
  install -m 0644 LICENSE "$stage/$1/"
  install -m 0644 "$5" "$stage/$1/THIRD_PARTY_NOTICES.md"
  { go run ./node/packaging/windows/fetch-llama -build "$3" -info; echo "aisathome_version=$version"; } > "$stage/$1/BUILD-INFO"
  pack "$1"
}
if [[ -n "${WIN_LLAMA_DIR:-}" ]]; then
  engine_bundle aisathome-node-bundle-windows-amd64 "$WIN_LLAMA_DIR" windows-cuda llama-server.exe node/packaging/windows/THIRD_PARTY_NOTICES.md
fi
if [[ -n "${VULKAN_DIR:-}" ]]; then
  engine_bundle aisathome-node-bundle-linux-amd64-vulkan "$VULKAN_DIR" linux-vulkan llama-server node/packaging/vulkan/THIRD_PARTY_NOTICES.md
fi
if [[ -n "${WIN_VULKAN_DIR:-}" ]]; then
  engine_bundle aisathome-node-bundle-windows-amd64-vulkan "$WIN_VULKAN_DIR" windows-vulkan llama-server.exe node/packaging/vulkan/THIRD_PARTY_NOTICES.md
fi
if [[ -n "${MUSE_WIN_LLAMA_DIR:-}" ]]; then
  engine_bundle aisathome-node-bundle-windows-amd64-muse "$MUSE_WIN_LLAMA_DIR" muse-windows-cuda llama-server.exe node/packaging/windows/THIRD_PARTY_NOTICES.md
fi
if [[ -n "${MUSE_VULKAN_DIR:-}" ]]; then
  engine_bundle aisathome-node-bundle-linux-amd64-muse-vulkan "$MUSE_VULKAN_DIR" muse-linux-vulkan llama-server node/packaging/vulkan/THIRD_PARTY_NOTICES.md
fi
if [[ -n "${MUSE_WIN_VULKAN_DIR:-}" ]]; then
  engine_bundle aisathome-node-bundle-windows-amd64-muse-vulkan "$MUSE_WIN_VULKAN_DIR" muse-windows-vulkan llama-server.exe node/packaging/vulkan/THIRD_PARTY_NOTICES.md
fi
(cd "$out" && sha256sum aisathome-* > SHA256SUMS)
cat "$out/SHA256SUMS"
