#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Build BOINC's wrapper 26019 with libzip and zlib linked statically, reproducibly, in Docker,
# and check the result against the pinned SHA-256 in expected.sha256:
#
#   boinc/wrapper/build.sh [--no-cache] [out-dir]
#   boinc/wrapper/build.sh --verify <wrapper>   # only compare a binary with the pin
#
# out-dir defaults to ~/.cache/aisathome-boinc/wrapper/26019-static and must be new or empty.
# The image only downloads pinned sources; the compile runs with --network none, at most 6 CPUs
# and 16 GB, niced, with a fixed host name and path (BOINC's svn_version.h records both).
# --no-cache rebuilds the image from scratch. Exits 1 when the binary differs from the pin: a
# change to the recipe that changes the binary updates expected.sha256 in the same commit.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
pin="$(cut -d' ' -f1 "$here/expected.sha256")"
name="$(awk '{print $2}' "$here/expected.sha256")"

verify() {  # verify <file>: 0 when the file is the pinned build
  local got
  got="$(sha256sum "$1" | cut -d' ' -f1)"
  if [[ "$got" == "$pin" ]]; then echo "sha256 $got: matches expected.sha256"
  else echo "sha256 $got: differs from expected.sha256 ($pin)" >&2; return 1; fi
}

if [[ "${1:-}" == --verify ]]; then
  [[ -f "${2:-}" ]] || { echo "usage: build.sh --verify <wrapper>" >&2; exit 2; }
  verify "$2"; exit
fi
nocache=()
if [[ "${1:-}" == --no-cache ]]; then nocache=(--no-cache); shift; fi
out="${1:-$HOME/.cache/aisathome-boinc/wrapper/26019-static}"
tag="aisathome-boinc-wrapper-build:$(cat "$here/Dockerfile" "$here/build-inside.sh" | sha256sum | cut -c1-12)"
# docker refuses --cpus above the host's count (a 4-CPU CI runner).
cpus="$(nproc)"; (( cpus <= 6 )) || cpus=6

mkdir -p "$out"
[[ -z "$(ls -A "$out")" ]] || { echo "$out is not empty; give a new folder" >&2; exit 1; }
# The context is only what the image needs (not test/).
tar -C "$here" -c Dockerfile build-inside.sh \
  | nice -n 19 docker build -q "${nocache[@]}" -t "$tag" - >/dev/null
nice -n 19 docker run --rm --network none --cpus "$cpus" --memory 16g --memory-swap 16g \
  --hostname boinc-build -e OUT_OWNER="$(id -u):$(id -g)" -e JOBS="$cpus" \
  -v "$out:/out" "$tag" bash /build-inside.sh \
  || { echo "build failed" >&2; exit 1; }
echo "image $tag"
sed -n '1,4p' "$out/BUILDINFO.txt"
verify "$out/$name"
