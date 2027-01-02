#!/usr/bin/env bash
# Roll an AIs@home node back to the last release before the one that runs which passed its speed test:
#   sudo aisathome-node-rollback [install.sh options, e.g. --keep-token]
# It takes the options an update takes: give the ones you update with (--node-config <file> for a node.json of
# your own, as at an update; without it the node.json is generated again, keeping node id and gateway).
# install.sh keeps a copy here at /usr/local/sbin/aisathome-node-rollback. It runs the previous release's own
# install.sh (in /opt/aisathome-node/releases/, install.sh "Releases and rollback"), which installs that
# release's programs and units as it did and keeps the node's settings, token and model, like any update. The
# release rolled away from becomes the previous one: a second rollback goes forward again.
# A release installed before rollbacks existed, or from your own llama.cpp build, has no installer of its own:
# reinstall it from its bundle instead.
# AISATHOME_OPT (a folder standing in for /opt/aisathome-node) exists for tests only.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
opt="${AISATHOME_OPT:-/opt/aisathome-node}"
die() { echo "aisathome-node-rollback: $1" >&2; exit 1; }
[[ -n "${AISATHOME_OPT:-}" || $EUID -eq 0 ]] || die "run with sudo"
# The installer's writers' lock (install.sh take_lock), before the target is chosen: no update or other rollback
# changes the releases between the choice and the install, which takes the lock over (fd 8).
[[ -d /etc/aisathome-node ]] || mkdir -m 0750 /etc/aisathome-node
exec 8> /etc/aisathome-node/node.lock
flock -w 60 8 || die "an install, update or rollback is changing this node; try again when it is done"
prev="$(readlink "$opt/previous" 2>/dev/null)" || die "no previous release to roll back to ($opt/previous)"
dir="$opt/$prev"
[[ "$prev" =~ ^releases/[A-Za-z0-9._+-]+$ && -d "$dir" ]] || die "the previous release ($prev) is not in $opt/releases"
[[ -f "$dir/install.sh" && -x "$dir/bin/llama-server" && -f "$dir/BUILD-INFO" ]] ||
  die "the previous release (${prev#releases/}) has no installer of its own (installed before rollbacks, or from your own build): reinstall it from its bundle"
[[ "$prev" != "$(readlink "$opt/current" 2>/dev/null)" ]] || die "no previous release to roll back to (previous is the one that runs)"
# A rollback across a model family change goes back to the previous release's family, as its bundle's
# BUILD-INFO names it, unless the options name one: a Muse release's installer is told --family muse; before a
# default-family release the node's other family setting is dropped, so that installer (also one from before
# families) serves the default family, as the node did then.
fam_file=/etc/aisathome-node/model-family
fam="$(sed -n 's/^model_family=//p' "$dir/BUILD-INFO" | head -n 1)"
if [[ " $* " != *" --family "* ]]; then
  if [[ -n "$fam" ]]; then
    set -- "$@" --family "$fam"
  elif [[ -e "$fam_file" && "$(head -c 16 "$fam_file" | tr -dc '[:lower:]')" != qwen ]]; then
    rm -f "$fam_file"
  fi
fi
echo "Rolling back to ${prev#releases/} (now: $(readlink "$opt/current" | sed 's|^releases/||'))."
exec bash "$dir/install.sh" "$@"
