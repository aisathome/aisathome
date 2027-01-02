#!/bin/sh
# AIs@home: start a node without an account (science only), or update the node on this machine.
#
#   curl -fsSL https://aisathome.org/node.sh | sh
#   curl -fsSL https://aisathome.org/node.sh | sh -s -- --family muse    (the Muse-Glimmer model family)
#
# It downloads the latest prebuilt bundle for this machine's NVIDIA card (below) and its SHA256SUMS from
# GitHub, checks the bundle, runs the
# installer's checks (--dry-run), says what it will do, asks before anything is installed (at the
# terminal, not through the pipe), then runs the bundle's install.sh with sudo:
# - A fresh machine: `install.sh --anonymous --enable-at-boot`, a node without an account that starts
#   again after a reboot, as the Windows node does.
# - A machine that has a node already (its systemd unit or its program is there; both are readable
#   without sudo): `install.sh` with no account option, at the terminal, which is how the installer
#   updates a node. It keeps the node's token when it is recorded for the node's gateway (a linked
#   node stays linked, one without an account stays so), and its node id, gateway, model, local
#   password, counters and whether it starts at boot. A token from before v0.6.0 has no record: the
#   installer moves it aside and asks "Link this node to your account? [Y/n]". Never --anonymous here
#   (that would register a node whose token was moved aside without an account), never --keep-token
#   (it refuses such a token instead of linking again), never --enable-at-boot (the node keeps its own
#   choice).
# The same steps by hand, to read before running: https://aisathome.org/node/install/ (a new node) and
# https://aisathome.org/node/update/ (an update).
#
# Which bundle: a release has two, the same node with llama-server compiled for different cards. Cards of
# compute capability 7.0, 7.5 and 8.0 (Tesla V100, TITAN RTX, Quadro RTX, RTX 20, A100) get
# aisathome-node-bundle-linux-amd64-cuda-old, every other card aisathome-node-bundle-linux-amd64 (built
# for the RTX 30, 40 and 50 series; its installer says so to a card it has no code for). nvidia-smi names
# the cards' compute capability; when it cannot (no driver yet, a broken one), an update keeps the
# installed engine's kind and a fresh machine gets the first bundle, whose installer then says what is
# wrong with the driver. A machine with cards of both kinds is refused: one llama-server runs one kind.
# The model family: --family muse takes the Muse family's bundles (-muse after the platform, the same two
# kinds), and the installer gets --family muse; --family qwen the default family's. Without --family, a new
# node gets the default family, and an update keeps the node's own: the installed bundle's BUILD-INFO says
# model_family=muse for a Muse engine, and its installer then gets --family muse as well.
#
# AISATHOME_RELEASE_BASE: where the bundle comes from (default: the latest GitHub release);
# AISATHOME_GATEWAY_URL: the gateway a new node connects to (default: the installer's, aisathome.org's); an
# installed node keeps its own unless this is given when node.sh runs.
# A test site serves this same script with these two defaults changed, nothing else.
# SPDX-License-Identifier: Apache-2.0
set -eu

base="${AISATHOME_RELEASE_BASE:-https://github.com/aisathome/aisathome/releases/latest/download}"
gateway="${AISATHOME_GATEWAY_URL:-}"
bundle=aisathome-node-bundle-linux-amd64
sudo="${AISATHOME_SUDO-sudo}"  # tests: a stand-in
tty="${AISATHOME_TTY:-/dev/tty}" # where the answer comes from: the terminal, never the pipe
root="${AISATHOME_ROOT:-}"       # tests: a stand-in for / (where an installed node is looked for)

die() { echo "node.sh: $1" >&2; exit 1; }

# fetch <url> <file>: a large download with progress: curl's bar at a terminal; piped or logged, a plain
# line every 15 seconds with how much has arrived, then the total.
fetch() {
  if [ -t 2 ]; then curl -fL# -o "$2" "$1"; return; fi
  curl -fsSL -o "$2" "$1" &
  pid=$! n=0
  while kill -0 "$pid" 2>/dev/null; do
    sleep 1; n=$((n + 1))
    if [ $((n % 15)) -eq 0 ] && [ -f "$2" ] && kill -0 "$pid" 2>/dev/null; then
      echo "  $(($(wc -c <"$2") / 1000000)) MB so far" >&2
    fi
  done
  wait "$pid" || return
  echo "  $(($(wc -c <"$2") / 1000000)) MB downloaded" >&2
}

# old_caps <compute capabilities, one a line or space-separated>: "old" when all are 7.0, 7.5 or 8.0 (the
# second bundle's), "new" when none is, "mixed" when some are; nothing when there is none to read.
old_caps() {
  o=0 n=0
  for c in $1; do
    case "$c" in
      7.0 | 7.5 | 8.0) o=$((o + 1)) ;;
      [0-9]*.[0-9]*) n=$((n + 1)) ;;
    esac
  done
  if [ "$o" -gt 0 ] && [ "$n" -gt 0 ]; then echo mixed; elif [ "$o" -gt 0 ]; then echo old; elif [ "$n" -gt 0 ]; then echo new; fi
}

# version <aisathome-node>: the release it says it is ("v0.7.0", "v0.8.0-rc1"), or "an unknown version".
version() {
  v="$("$1" -version 2>/dev/null | sed -n 's/^aisathome-node \(v[0-9][0-9A-Za-z.+-]*\)$/\1/p' | head -n 1)" || v=""
  echo "${v:-an unknown version}"
}

# All in a function, called on the last line: a download cut short runs nothing.
main() {
  # The options, from sh -s -- <options>: --family qwen|muse only.
  family=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --family) [ $# -ge 2 ] || die "--family needs qwen or muse"; family="$2"; shift 2 ;;
      *) die "unknown option $1 (node.sh takes --family qwen|muse)" ;;
    esac
  done
  case "$family" in "" | qwen | muse) ;; *) die "--family must be qwen or muse" ;; esac
  [ "$(uname -s)" = Linux ] || die "this is for Linux; on Windows see https://aisathome.org/node/windows/"
  [ "$(uname -m)" = x86_64 ] || die "the bundle is for x86_64 Linux"
  for c in curl sha256sum tar xz; do command -v "$c" >/dev/null 2>&1 || die "needs $c"; done
  [ -r "$tty" ] || die "needs a terminal to ask before installing; use the steps at https://aisathome.org/node/install/"

  # The family's bundles: --family, else on an update the installed engine's family.
  fam="$family"
  if [ -z "$fam" ] && [ -r "$root/opt/aisathome-node/BUILD-INFO" ]; then
    fam="$(sed -n 's/^model_family=//p' "$root/opt/aisathome-node/BUILD-INFO" | head -n 1)"
    case "$fam" in muse) echo "The installed node serves the $fam model family: taking its bundle" ;; *) fam="" ;; esac
    # Named to its installer too: the dry run, without sudo, cannot read the node's own setting.
    family="$fam"
  fi
  [ "$fam" != muse ] || bundle="$bundle-muse"
  # The bundle for this machine's cards (the header says how).
  kind="" cards=""
  if command -v nvidia-smi >/dev/null 2>&1; then
    cards="$(nvidia-smi --query-gpu=name,compute_cap --format=csv,noheader 2>/dev/null)" || cards=""
    kind="$(old_caps "$(printf '%s\n' "$cards" | sed -n 's/^.*, *\([0-9][0-9]*\.[0-9][0-9]*\) *$/\1/p')")"
  fi
  if [ -z "$kind" ] && [ -r "$root/opt/aisathome-node/BUILD-INFO" ]; then
    kind="$(old_caps "$(sed -n 's/^compute_caps=//p' "$root/opt/aisathome-node/BUILD-INFO" | head -n 1)")"
    [ "$kind" != mixed ] || kind=""
    [ -z "$kind" ] || echo "nvidia-smi does not name this machine's card: taking the bundle of the installed engine's kind"
  fi
  case "$kind" in
    mixed)
      printf '%s\n' "$cards" | sed 's/^/  /' >&2
      die "this machine has NVIDIA cards of two kinds (above: name, compute capability). Cards of 7.0, 7.5 and 8.0 run one bundle's llama-server ($bundle-cuda-old), all others the other's ($bundle), and a node runs one. Nothing was downloaded. To run a node here, build llama.cpp for your cards and use the installer's --llama-build: https://aisathome.org/node/install/" ;;
    old)
      bundle="$bundle-cuda-old"
      echo "This machine's NVIDIA card is of a generation before the RTX 30 series: taking the bundle built for it ($bundle)" ;;
  esac

  dir="$(mktemp -d "${TMPDIR:-/tmp}/aisathome-node.XXXXXX")"
  cd "$dir"
  echo "Downloading the node bundle (about 0.5 GB) into $dir"
  fetch "$base/$bundle.tar.xz" "$bundle.tar.xz" || die "download failed: $base/$bundle.tar.xz"
  curl -fsSL -o SHA256SUMS "$base/SHA256SUMS" || die "download failed: $base/SHA256SUMS"
  grep " $bundle.tar.xz\$" SHA256SUMS | sha256sum -c - || die "the bundle does not match SHA256SUMS: nothing was installed"
  tar -xJf "$bundle.tar.xz"
  cd "$bundle"

  # A node installed already (by any installer release): its unit, or its program.
  update=0 old=""
  if [ -e "$root/etc/systemd/system/aisathome-node.service" ] || [ -x "$root/opt/aisathome-node/bin/aisathome-node" ]; then
    update=1
    old="$(version "$root/opt/aisathome-node/bin/aisathome-node")"
    set --
    [ -z "$family" ] || set -- --family "$family"
    # The node keeps its own gateway: a test site's built-in default (the line above) is for new nodes,
    # and only an AISATHOME_GATEWAY_URL given in this run moves an installed node to another gateway.
    [ -z "${AISATHOME_GATEWAY_URL:-}" ] || set -- "$@" --gateway-url "$AISATHOME_GATEWAY_URL"
  else
    set -- --anonymous --enable-at-boot
    [ -z "$family" ] || set -- "$@" --family "$family"
    [ -z "$gateway" ] || set -- "$@" --gateway-url "$gateway"
  fi

  echo
  if [ "$update" = 1 ]; then
    echo "Existing node found: updating it, keeping its settings ($old -> $(version ./bin/aisathome-node))."
  fi
  echo "Checking this machine (nothing is installed yet):"
  ./install.sh --dry-run "$@" || die "the checks failed (above): nothing was installed"

  if [ "$update" = 1 ]; then
    cat <<'NOTICE'

This updates the AIs@home node on this machine: the node agent, llama-server and their services, and
the model if the release pins another one. It needs sudo. The node keeps its token (linked to an
account, or without one), its node id, gateway, model, local password and counters, and whether it
starts at boot. A node installed before v0.6.0 is linked to your account again: the installer asks.
The node is offline for a few minutes while it restarts and runs its speed test.
NOTICE
    printf 'Update? [y/N] '
  else
    cat <<'NOTICE'

This installs an AIs@home node: the node agent and llama-server as system services, and the model
for your card (13-14 GB; the Muse family's 9-18 GB). It needs sudo. The node starts at boot
(sudo systemctl disable aisathome-llama aisathome-node turns that off).
Without an account this node does science work only, never people's chats, and earns no credit
until you link it to an account (aisathome-node link).
You must be 18 or older; running it means you accept the terms: https://aisathome.org/about/terms/
NOTICE
    printf 'Install? [y/N] '
  fi
  read -r answer <"$tty" || answer=""
  case "$answer" in
    y | Y | yes | Yes | YES) ;;
    *) echo "Nothing was installed. The bundle stays in $dir/$bundle"; exit 0 ;;
  esac
  # At the terminal: the installer's own questions (on an update, the account of a node whose token it
  # cannot keep) are answered there.
  $sudo ./install.sh "$@" <"$tty"
}
main "$@"
