#!/usr/bin/env bash
# Build static release binaries and their SHA256SUMS into an empty directory.
#
#   [LLAMA_DIR=<dir>] [WIN_LLAMA_DIR=<dir>] ./scripts/build-release.sh <version> <outdir>
#
# Assets are named aisathome-<command>-<os>-<arch>[.exe]; install.sh relies on that.
# With LLAMA_DIR (the output of scripts/build-llama.sh) it also packs the prebuilt node
# bundle aisathome-node-bundle-linux-amd64.tar.xz: install.sh, aisathome-node, llama-server
# and its libraries, ready for `sudo ./install.sh`. With WIN_LLAMA_DIR (fetch-llama's llama/
# folder: the pinned upstream Windows build, llama-server.exe beside its DLLs) it packs the
# Windows engine bundle aisathome-node-bundle-windows-amd64.tar.xz for the BOINC pilot's Windows
# app versions: bin/ with that folder, BUILD-INFO (fetch-llama -info), the licences.
#
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

[[ $# -eq 2 ]] || { sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }
version="$1" out="$2"
[[ "$version" =~ ^[A-Za-z0-9._-]+$ ]] || { echo "bad version: $version" >&2; exit 2; }
mkdir -p "$out"
[[ -z "$(ls -A "$out")" ]] || { echo "$out is not empty" >&2; exit 1; }
out="$(cd "$out" && pwd)"
if [[ -n "${LLAMA_DIR:-}" ]]; then LLAMA_DIR="$(cd "$LLAMA_DIR" && pwd)"; fi
if [[ -n "${WIN_LLAMA_DIR:-}" ]]; then WIN_LLAMA_DIR="$(cd "$WIN_LLAMA_DIR" && pwd)"; fi
cd "$(dirname "$0")/.."
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
# Reproducible archives: sorted, root-owned, timestamps from the last commit.
mtime="$(git log -1 --format=%ct 2>/dev/null || date +%s)"
pack() {  # pack <bundle>: $stage/<bundle> into $out/<bundle>.tar.xz
  echo "packing $1.tar.xz ($(du -sh "$stage/$1" | cut -f1) unpacked)"
  tar --sort=name --owner=0 --group=0 --numeric-owner --mode='u+rwX,go+rX,go-w' --mtime="@$mtime" -C "$stage" -cf - "$1" |
    xz -T0 -9 > "$out/$1.tar.xz"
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
if [[ -n "${LLAMA_DIR:-}" ]]; then
  [[ -x "$LLAMA_DIR/bin/llama-server" && -f "$LLAMA_DIR/BUILD-INFO" ]] ||
    { echo "LLAMA_DIR=$LLAMA_DIR: no bin/llama-server and BUILD-INFO (see scripts/build-llama.sh)" >&2; exit 1; }
  bundle=aisathome-node-bundle-linux-amd64
  mkdir -p "$stage/$bundle"
  cp -a "$LLAMA_DIR/." "$stage/$bundle/"
  install -m 0755 "$out/aisathome-node-linux-amd64" "$stage/$bundle/bin/aisathome-node"
  install -m 0755 node/packaging/linux/install.sh node/packaging/linux/uninstall.sh "$stage/$bundle/"
  install -m 0644 LICENSE node/packaging/linux/README.md node/packaging/linux/THIRD_PARTY_NOTICES.md "$stage/$bundle/"
  # One aisathome_version line, also when LLAMA_DIR is an unpacked older bundle (which has one).
  sed -i '/^aisathome_version=/d' "$stage/$bundle/BUILD-INFO"
  echo "aisathome_version=$version" >> "$stage/$bundle/BUILD-INFO"
  pack "$bundle"
fi
if [[ -n "${WIN_LLAMA_DIR:-}" ]]; then
  [[ -f "$WIN_LLAMA_DIR/llama-server.exe" ]] ||
    { echo "WIN_LLAMA_DIR=$WIN_LLAMA_DIR: no llama-server.exe (see node/packaging/windows/fetch-llama)" >&2; exit 1; }
  wbundle=aisathome-node-bundle-windows-amd64
  mkdir -p "$stage/$wbundle/bin"
  cp -a "$WIN_LLAMA_DIR/." "$stage/$wbundle/bin/"
  install -m 0644 LICENSE node/packaging/windows/THIRD_PARTY_NOTICES.md "$stage/$wbundle/"
  { go run ./node/packaging/windows/fetch-llama -info; echo "aisathome_version=$version"; } > "$stage/$wbundle/BUILD-INFO"
  pack "$wbundle"
fi
(cd "$out" && sha256sum aisathome-* > SHA256SUMS)
cat "$out/SHA256SUMS"
