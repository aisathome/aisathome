#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Run a wrapper binary in clean distro containers (no BOINC client; the wrapper runs standalone):
#
#   boinc/wrapper/test/run-tests.sh <wrapper> [image ...]
#
# Default images: the node's oldest supported (Ubuntu 22.04, Debian 12), their successors (to Ubuntu 26.04 LTS), and
# Fedora and Arch pinned to a release (Arch has none: a dated base tag), so the check does not move
# under anyone. Move the pins when a new release comes out (the wrapper is built against glibc 2.28,
# so a newer distro is not expected to break it). Each container: --network none, read-only wrapper and fixtures, 2 CPUs.
# Prints one table row per image; full logs in $LOGDIR (default: a temp folder). Exits 1 when a
# check failed in any image (the stock prebuilt fails them all where libzip.so.4 is missing).
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
w="$(realpath "${1:?usage: run-tests.sh <wrapper> [image ...]}")"; shift
images=("$@")
[[ ${#images[@]} -gt 0 ]] || images=(ubuntu:22.04 debian:12 ubuntu:24.04 debian:13 ubuntu:26.04 fedora:45 archlinux:base-20261122.0.629543)
logs="${LOGDIR:-$(mktemp -d)}"; mkdir -p "$logs"
# The commit the wrapper must report (--version): the one the build pins.
commit="$(sed -nE 's/^ARG BOINC_COMMIT=([0-9a-f]{40})$/\1/p' "$here/../Dockerfile")"
[[ -n "$commit" ]] || { echo "no BOINC_COMMIT in ../Dockerfile" >&2; exit 2; }
bad=0
echo "wrapper $(sha256sum "$w" | cut -c1-12)  logs $logs"
printf '| %-18s | %-34s | %-6s | %-22s | %-6s | %s |\n' image distro glibc "libzip on host" checks failed
for img in "${images[@]}"; do
  docker pull -q "$img" >/dev/null
  digest="$(docker image inspect "$img" --format '{{index .RepoDigests 0}}' | sed 's/.*@sha256:/sha256:/' | cut -c1-19)"
  log="$logs/$(tr ':/' '__' <<<"$img").log"
  nice -n 19 docker run --rm --network none --cpus 2 --memory 2g -e WRAPPER_COMMIT="$commit" \
    -v "$w:/w/wrapper:ro" -v "$here:/t:ro" "$img" sh /t/in-container.sh > "$log" 2>&1 || bad=1
  distro="$(sed -n 's/^DISTRO //p' "$log")"
  glibc="$(sed -n 's/^GLIBC //p' "$log" | grep -oE '[0-9]+\.[0-9]+' | head -1)"
  lz="$(sed -n 's/^LIBZIP_ON_HOST //p' "$log" | xargs -n1 basename 2>/dev/null | tr '\n' ' ')"
  pass="$(grep -c 'PASS$' "$log")"; fail="$(grep 'FAIL$' "$log" | awk '{print $2}' | tr '\n' ' ')"
  printf '| %-18s | %-34s | %-6s | %-22s | %2s/%-3s | %s |\n' "$img" "$distro ($digest)" "$glibc" "${lz:-none}" \
    "$pass" "$(grep -c '^RESULT' "$log")" "${fail:-none}"
done
exit "$bad"
