#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Fetch BOINC's prebuilt Windows wrapper 26019 (the same tag as the Linux build) and check it against
# the pinned SHA-256 in expected-windows.sha256:
#
#   boinc/wrapper/fetch-windows.sh [out-dir]
#   boinc/wrapper/fetch-windows.sh --verify <wrapper.exe>   # only compare a file with the pin
#
# out-dir defaults to ~/.cache/aisathome-boinc/wrapper/26019-windows and must be new or empty.
# The Linux wrapper is rebuilt because BOINC's prebuilt one links libzip dynamically; the Windows one
# links its C runtime and libraries statically (it imports only KERNEL32, USER32 and ADVAPI32), so
# BOINC's own release asset is used as it is, pinned by SHA-256 (GitHub release wrapper/26019,
# published 2025-10-14; the digest GitHub lists for the asset, checked 2026-12-07).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
# tr: a Windows checkout may have given the file CRLF line ends.
pin="$(tr -d '\r' < "$here/expected-windows.sha256" | cut -d' ' -f1)"
name="$(tr -d '\r' < "$here/expected-windows.sha256" | awk '{print $2}')"
url="https://github.com/BOINC/boinc/releases/download/wrapper/26019/$name"

verify() {  # verify <file>: 0 when the file is the pinned wrapper
  local got
  got="$(sha256sum < "$1" | cut -d' ' -f1)"  # from stdin: Git Bash escapes a Windows path in the output
  if [[ "$got" == "$pin" ]]; then echo "sha256 $got: matches expected-windows.sha256"
  else echo "sha256 $got: differs from expected-windows.sha256 ($pin)" >&2; return 1; fi
}

if [[ "${1:-}" == --verify ]]; then
  [[ -f "${2:-}" ]] || { echo "usage: fetch-windows.sh --verify <wrapper.exe>" >&2; exit 2; }
  verify "$2"; exit
fi
out="${1:-$HOME/.cache/aisathome-boinc/wrapper/26019-windows}"
mkdir -p "$out"
[[ -z "$(ls -A "$out")" ]] || { echo "$out is not empty; give a new folder" >&2; exit 1; }
curl -fsSL --retry 3 -o "$out/$name.part" "$url"
if ! verify "$out/$name.part"; then rm -f "$out/$name.part"; exit 1; fi
mv "$out/$name.part" "$out/$name"
echo "$out/$name"
