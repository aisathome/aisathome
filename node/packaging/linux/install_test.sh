#!/usr/bin/env bash
# shellcheck disable=SC2016,SC2030,SC2031,SC2034,SC2329
# (for the whole file: this test loads install.sh's functions with eval and sets the globals and
# stub functions they read, which shellcheck does not see (SC2034, SC2329); each case runs in a
# subshell or $(...) on purpose, so its PATH and variables stay in it (SC2030, SC2031); and the
# single-quoted $ are in the stub scripts it writes and the installer lines it greps for (SC2016).)
# Tests for install.sh that need no root, GPU or network: tiers, overrides, input
# validation, the prebuilt bundle's driver and GPU checks (fake nvidia-smi), the tier's free
# GPU memory check, the speed test (fake llama-server), free disk space
# (fake df), the model download (file:// URLs), through --dry-run and --download-only, and
# the suspend hook (fake cgroups and systemctl, real processes).
#
#   ./node/packaging/linux/install_test.sh
#
# SPDX-License-Identifier: Apache-2.0
set -uo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
installer="$here/install.sh"
fails=0 out="" code=0
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT

# Fakes first on PATH, so no test depends on this machine's GPU or disk.
# df: FAKE_DF_KB KiB free (default 100 GB). nvidia-smi: FAKE_GPUS lines (\n-separated) for the
# driver check, FAKE_MEM lines (index, uuid, name, total MiB, free MiB) for the tier, FAKE_APPS
# lines (gpu uuid, pid, MiB) for compute processes, or fails like a broken driver with
# FAKE_SMI_FAIL=1. systemctl: only "show -p MainPID" (FAKE_MAINPID, default 0: not running).
mkdir "$tmp/fake"
cat > "$tmp/fake/df" <<'FAKE'
#!/bin/sh
echo "Filesystem 1024-blocks Used Available Capacity Mounted on"
echo "/dev/fake 200000000 100000000 ${FAKE_DF_KB:-100000000} 50% /"
FAKE
cat > "$tmp/fake/nvidia-smi" <<'FAKE'
#!/bin/sh
if [ -n "$FAKE_SMI_FAIL" ]; then echo "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver."; exit 9; fi
case "$*" in
  *memory.total*) printf '%b\n' "${FAKE_MEM-0, GPU-fake-0, NVIDIA GeForce RTX 3090, 24576, 24126}" ;;
  *query-compute-apps*) [ -z "$FAKE_APPS" ] || printf '%b\n' "$FAKE_APPS" ;;
  *) printf '%b\n' "${FAKE_GPUS-0, NVIDIA GeForce RTX 3090, 535.183.01, 8.6}" ;;
esac
FAKE
cat > "$tmp/fake/systemctl" <<'FAKE'
#!/bin/sh
case "$*" in *MainPID*) echo "${FAKE_MAINPID:-0}" ;; *) exit 1 ;; esac
FAKE
# curl: no test reaches the network. file:// and loopback addresses go to the real curl; any other address
# is logged in $tmp/net.log and fails as an unreachable host would (exit 7).
real_curl="$(command -v curl)"
cat > "$tmp/fake/curl" <<FAKE
#!/bin/sh
for a in "\$@"; do
  case "\$a" in
    file://*|http://127.0.0.1*|http://localhost*) ;;
    *://*) echo "\$a" >> "$tmp/net.log"; echo "curl: (7) no network in install_test.sh" >&2; exit 7 ;;
  esac
done
# FAKE_CURL_SLOW=1: a file:// download (-o <file> <url>) arrives in four parts, a second apart.
if [ -n "\$FAKE_CURL_SLOW" ]; then
  o="" u=""; while [ \$# -gt 0 ]; do case "\$1" in -o) o="\$2"; shift ;; file://*) u="\${1#file://}" ;; esac; shift; done
  n=\$(stat -c %s "\$u"); q=\$(( n / 4 + 1 )); : > "\$o"
  for i in 0 1 2 3; do dd if="\$u" bs=\$q skip=\$i count=1 2>/dev/null >> "\$o"; sleep 1.2; done
  exit 0
fi
exec "$real_curl" "\$@"
FAKE
chmod +x "$tmp/fake/df" "$tmp/fake/nvidia-smi" "$tmp/fake/systemctl" "$tmp/fake/curl"
PATH="$tmp/fake:$PATH"

# The node binary, built from this repository: a dry run shows node.json and the account plan only with one
# (aisathome-node config preflight decides them). nb: the flag that passes it.
command -v go >/dev/null || { echo "install_test: needs go (to build aisathome-node)" >&2; exit 1; }
(cd "$here/../../.." && CGO_ENABLED=0 go build -o "$tmp/aisathome-node" ./node/cmd/aisathome-node) || { echo "install_test: go build failed" >&2; exit 1; }
nb=(--node-bin "$tmp/aisathome-node")

# run VAR=value... -- args...: runs the installer in a clean environment, sets out and code. What a dry run
# reads of an installed node (the local UI's drop-in, the models folder) is a missing file here unless a test
# names one, so a node installed on the machine that runs the tests changes nothing.
run() {
  local env=()
  while [[ $# -gt 0 && "$1" != "--" ]]; do env+=("$1"); shift; done
  shift
  out="$(env -i PATH="$PATH" AISATHOME_TEST_UI_DROPIN="$tmp/no-dropin" AISATHOME_TEST_MODELS_DIR="$tmp/no-models" "${env[@]}" \
    bash "$installer" "$@" 2>&1)"; code=$?
}
# shellcheck disable=SC2001 # indents every line of $out, which ${out//...} cannot
fail() { echo "FAIL: $1"; echo "$out" | sed 's/^/    /'; fails=$((fails + 1)); }
has() { [[ "$out" == *"$2"* ]] || fail "$1: missing '$2'"; }
lacks() { [[ "$out" != *"$2"* ]] || fail "$1: unexpected '$2'"; }
ok() { [[ $code -eq 0 ]] || fail "$1: exit $code, want 0"; }
# json_is <name> <python expression on c, the dry run's node.json> <want>: e.g. json_is x node_id box-1, or
# json_is x 'c["models"][0]["ctx"]' 196608.
json_is() {
  local got expr="$2"
  [[ "$expr" =~ ^[a-z_]+$ ]] && expr="c[\"$expr\"]"
  got="$(sed -n '/^node.json (/,/^}$/p' <<<"$out" | sed 1d | python3 -c "import json,sys; c=json.load(sys.stdin); v=$expr; print(json.dumps(v) if not isinstance(v, str) else v)" 2>&1)"
  [[ "$got" = "$3" ]] || fail "$1: node.json $2 is '$got', want '$3'"
}
usage_err() { [[ $code -eq 2 ]] || fail "$1: exit $code, want 2"; }

# The tier follows the card's size: big (UD-IQ4_XS, 192k) on 24 GB and more, standard
# (UD-Q3_K_XL, 80k) on 16 GB. Each tier's file answers under its own model name.
# The prompt cache follows this machine's RAM: half of it, at most 16384 MiB (cache_ram_for).
want_cache="$(awk '$1 == "MemTotal:" { h = int($2 / 1024 / 2); print (h < 16384 ? h : 16384) }' /proc/meminfo)"
# card <total MiB> <free MiB> [name]: one fake GPU.
card() { echo "0, GPU-fake-0, ${3:-NVIDIA GeForce RTX 3090}, $1, $2"; }
hf=https://huggingface.co/unsloth/Qwen3.8-27B-GGUF/resolve/4ca720788d1e01f1bff70c033e0d0028fd02e502
q3sha=8c2a45ff85e7674ca185ec8eb6cdeab0e617ed9d8018caed0b64380eb2a67a5e iq4sha=40fac4050e940397dbf13087afd50f4734a11805bf9d65ef8ddd7483470e6199
check_tier() {  # check_tier <FAKE_MEM> <tier> <ctx>
  local file name
  case "$2" in standard) file=UD-Q3_K_XL name=qwen3.8-27b-q3 ;; big) file=UD-IQ4_XS name=qwen3.8-27b ;; esac
  run FAKE_MEM="$1" -- --dry-run "${nb[@]}"
  ok "tier $2 ($1)"
  has "tier $2 ($1)" "tier: $2: 1 x $3 tokens, KV q4_0"
  has "tier $2 ($1)" "the $2 tier ($file, $(( $3 / 1024 ))k context)"
  has "tier $2 ($1)" "model: $hf/Qwen3.8-27B-$file.gguf "
  has "tier $2 ($1)" "--alias $name "
  json_is "tier $2 ($1)" 'c["models"]' '[{"ctx": '"$3"', "name": "'"$name"'", "roles": ["deep", "agent"], "slots": 1}]'
  has "tier $2 ($1)" "-np 1 --kv-unified-per-slot $3 "
  has "tier $2 ($1)" "-ctk q4_0 -ctv q4_0 "
  has "tier $2 ($1)" "--reasoning-budget 8192 "; has "tier $2 ($1)" "--cache-ram $want_cache "; has "tier $2 ($1)" "--host 127.0.0.1 "
  has "tier $2 ($1)" "at least 12 tokens/s after a 32000-token prompt"
}
run -- --dry-run
ok default; has default "GPU 0: NVIDIA GeForce RTX 3090, 24576 MiB: the big tier (UD-IQ4_XS, 192k context)"
has default "memory: 24126 MiB free, the big tier needs 18500: fits"
check_tier "$(card 24576 24126)" big 196608
check_tier "$(card 24564 21979 'NVIDIA GeForce RTX 4090')" big 196608
check_tier "$(card 32607 32100 'NVIDIA GeForce RTX 5090')" big 196608
check_tier "$(card 16303 15841 'NVIDIA GeForce RTX 5070 Ti')" standard 81920
check_tier "$(card 16376 15900 'NVIDIA GeForce RTX 4080')" standard 81920
check_tier "$(card 20475 20000 'NVIDIA RTX 4000 Ada Generation')" standard 81920
# Too small a card, or too little free memory for the tier: a clear stop, never a smaller tier.
run FAKE_MEM="$(card 12282 11900 'NVIDIA GeForce RTX 4070')" -- --dry-run
[[ $code -eq 1 ]] || fail "12 GB card: exit $code, want 1"; has "12 GB card" "has 12282 MiB of memory; the network needs a card with 16 GB or more"
# Standard: 14,300 MiB free (UD-Q3_K_XL at 81,920 peaks at about 14,030): a 16 GB card with a
# desktop of about 1.5 GB passes (15,839 MiB visible to CUDA on an RTX 5070 Ti), 2 GB does not.
run FAKE_MEM="$(card 16303 14299 'NVIDIA GeForce RTX 5070 Ti')" -- --dry-run
[[ $code -eq 1 ]] || fail "16 GB with a heavy desktop: exit $code, want 1"
has "16 GB with a heavy desktop" "has 14299 MiB free; the standard tier (UD-Q3_K_XL, 80k context) needs 14300 MiB free"
has "16 GB with a heavy desktop" "room for a light desktop only (about 1.5 GB"
has "16 GB with a heavy desktop" "connect the monitor to the motherboard's graphics"; lacks "16 GB with a heavy desktop" "tier: big"
run FAKE_MEM="$(card 16303 13791 'NVIDIA GeForce RTX 5070 Ti')" -- --dry-run
[[ $code -eq 1 ]] || fail "16 GB with a 2 GB desktop: exit $code, want 1"
run FAKE_MEM="$(card 16303 14300 'NVIDIA GeForce RTX 5070 Ti')" -- --dry-run
ok "16 GB at the limit"; has "16 GB at the limit" "the standard tier needs 14300: fits"
run FAKE_MEM="$(card 16303 14339 'NVIDIA GeForce RTX 5070 Ti')" -- --dry-run
ok "16 GB with a 1.5 GB desktop"; has "16 GB with a 1.5 GB desktop" "tier: standard: 1 x 81920 tokens"
run FAKE_MEM="$(card 24576 17000)" -- --dry-run
[[ $code -eq 1 ]] || fail "24 GB, busy desktop: exit $code, want 1"
has "24 GB, busy desktop" "has 17000 MiB free; the big tier (UD-IQ4_XS, 192k context) needs 18500 MiB free"; lacks "24 GB, busy desktop" "standard tier"
# An update: the memory this node's own running llama-server holds counts as free.
run FAKE_MEM="$(card 24576 5000)" FAKE_MAINPID=4242 FAKE_APPS="GPU-fake-0, 4242, 18300\nGPU-fake-0, 999, 700" -- --dry-run
ok "update frees own memory"; has "update frees own memory" "memory: 23300 MiB free (incl. 18300 MiB of this node's running llama-server)"
run FAKE_MEM="$(card 24576 5000)" FAKE_MAINPID=4242 FAKE_APPS="GPU-fake-1, 4242, 18300" -- --dry-run
[[ $code -eq 1 ]] || fail "own memory on another GPU: exit $code, want 1"
# Several GPUs: the largest card is used (on a tie, the freer one), and llama-server is pinned to it.
run FAKE_MEM="0, GPU-aaa, NVIDIA GeForce RTX 4080, 16376, 15000\n1, GPU-bbb, NVIDIA GeForce RTX 3090, 24576, 24000" -- --dry-run
ok "two GPUs"; has "two GPUs" "GPU 1: NVIDIA GeForce RTX 3090, 24576 MiB: the big tier (UD-IQ4_XS, 192k context); llama-server uses only this GPU"
has "two GPUs" "Environment=CUDA_VISIBLE_DEVICES=GPU-bbb"
run FAKE_MEM="0, GPU-aaa, NVIDIA GeForce RTX 3090, 24576, 20000\n1, GPU-bbb, NVIDIA GeForce RTX 3090, 24576, 24000" -- --dry-run
ok "two equal GPUs"; has "two equal GPUs" "CUDA_VISIBLE_DEVICES=GPU-bbb"
# An update on two equal cards: the node's own card has little free memory because its running
# llama-server holds it; the other card has a busy desktop. Counted before the cards are
# compared, the node's card is the freer one (23300 MiB against 17000) and is kept.
run FAKE_MEM="0, GPU-aaa, NVIDIA GeForce RTX 3090, 24576, 5000\n1, GPU-bbb, NVIDIA GeForce RTX 3090, 24576, 17000" FAKE_MAINPID=4242 FAKE_APPS="GPU-aaa, 4242, 18300\nGPU-bbb, 777, 7000" -- --dry-run
ok "update, two equal GPUs"; has "update, two equal GPUs" "CUDA_VISIBLE_DEVICES=GPU-aaa"
has "update, two equal GPUs" "memory: 23300 MiB free (incl. 18300 MiB of this node's running llama-server)"
run -- --dry-run
lacks "one GPU, no pin" "CUDA_VISIBLE_DEVICES"
run FAKE_MEM="Field \"uuid\" is not a valid field to query." -- --dry-run
[[ $code -eq 1 ]] || fail "unreadable memory: exit $code, want 1"; has "unreadable memory" "cannot read the GPU memory from nvidia-smi"

# The old presets: long-context (the v0.2.0 setting) is accepted and ignored; others are errors.
run -- --dry-run --preset long-context
ok "--preset long-context"; has "--preset long-context" "tier: big: 1 x 196608 tokens"
run PRESET=long-context -- --dry-run
ok "PRESET env"; has "PRESET env" "-np 1 --kv-unified-per-slot 196608 "
for gone in balanced low-vram long-context-dual turbo; do
  run -- --dry-run --preset "$gone"
  usage_err "removed preset $gone"; has "removed preset $gone" "unknown preset '$gone'; presets are gone"
done

# Speculation (--speculation): on only for the big tier, with a llama.cpp build new enough for the
# mode (from `llama-server --version` for --llama-build, BUILD-INFO for the bundle) and free memory
# for the draft model; otherwise the node runs without it and the installer says why.
fakellama() {  # fakellama <dir> <version line>: a llama.cpp build whose llama-server prints that version
  mkdir -p "$1/bin"
  printf '#!/bin/sh\necho "ggml_cuda_init: found 1 CUDA devices:" >&2\necho "%s" >&2\necho "built with GNU 11.4.0 for Linux x86_64" >&2\n' "$2" > "$1/bin/llama-server"
  chmod +x "$1/bin/llama-server"
}
fakellama "$tmp/llb12774" "version: 1.1.0-dev (build 12774, commit 1715275)"
fakellama "$tmp/llb12342" "version: 0.9.0-dev (build 12342, commit 0fb8f1577)"
fakellama "$tmp/llb12323" "version: 12323 (93cf736a)"
fakellama "$tmp/llb11146" "version: 0.5.0-dev (build 11146, commit 7fe450e19)"
fakellama "$tmp/llbshallow" "version: 0.9.0-dev (build 1, commit 93cf736)"
run -- --dry-run --speculation eagle
usage_err "bad speculation"; has "bad speculation" "--speculation must be off, mtp or dflash2"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb12342" --speculation mtp
ok "spec mtp"; has "spec mtp" "speculation: mtp (llama.cpp b12342, 24000 MiB free, 21000 needed)"
has "spec mtp" "--metrics \\
  --spec-type draft-mtp -md /var/lib/aisathome-node/models/mtp-Qwen3.8-27B-Q4_0.gguf --spec-draft-n-max 2"
has "spec mtp" "tier: big, speculation mtp: 1 x 196608 tokens"; has "spec mtp" "draft model: $hf/MTP/mtp-Qwen3.8-27B-Q4_0.gguf"
has "spec mtp" "AISATHOME_PRESET=big, speculation mtp: 1 x 196608 tokens"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb12774" --speculation mtp
ok "spec mtp, b12774"; has "spec mtp, b12774" "speculation: mtp (llama.cpp b12774, 24000 MiB free, 21000 needed)"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb12774" --speculation dflash2
ok "spec dflash2"; has "spec dflash2" "--spec-type draft-dflash2 -md /var/lib/aisathome-node/models/Qwen3.8-27B-DFlash2-Q4_K_M.gguf --spec-draft-n-max 7"
has "spec dflash2" "21400 needed"
# draft-dflash2 came with b12377 (llama.cpp PR #32016): b12342 has DFlash2's speed-up (#31533) but not the type.
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb12342" --speculation dflash2
ok "spec dflash2, b12342"; has "spec dflash2, b12342" "speculation: off; dflash2 needs llama.cpp b12377 or newer, and this llama-server is b12342"
lacks "spec dflash2, b12342" "--spec-type"; has "spec dflash2, b12342" "tier: big: 1 x 196608"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb12323" --speculation dflash2
ok "spec dflash2, b12323"; has "spec dflash2, b12323" "speculation: off; dflash2 needs llama.cpp b12377 or newer, and this llama-server is b12323"
lacks "spec dflash2, b12323" "--spec-type"; has "spec dflash2, b12323" "tier: big: 1 x 196608"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb12323" --speculation mtp
ok "spec mtp, b12323"; has "spec mtp, b12323" "speculation: mtp (llama.cpp b12323"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb11146" --speculation mtp
ok "spec mtp, b11146"; has "spec mtp, b11146" "speculation: off; mtp needs llama.cpp b12323 or newer, and this llama-server is b11146"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llbshallow" --speculation mtp
ok "spec, shallow build"; has "spec, shallow build" "this llama-server is an unknown build"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --speculation mtp
ok "spec, no build"; has "spec, no build" "this llama-server is an unknown build"; lacks "spec, no build" "--spec-type"
run FAKE_MEM="$(card 24576 20999)" -- --dry-run --llama-build "$tmp/llb12342" --speculation mtp
ok "spec, little free"; has "spec, little free" "speculation: off; mtp needs 21000 MiB free on the card, and it has 20999"
lacks "spec, little free" "--spec-type"
run FAKE_MEM="$(card 16303 15000 'NVIDIA GeForce RTX 5070 Ti')" -- --dry-run --llama-build "$tmp/llb12342" --speculation mtp
ok "spec, standard"; has "spec, standard" "mtp runs on the big tier (24 GB cards) only, and this card is in the standard tier"
lacks "spec, standard" "--spec-type"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb12342" --speculation off
ok "spec off"; lacks "spec off" "--spec-type"; lacks "spec off" "speculation:"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb12342" --speculation none
ok "spec none"; lacks "spec none" "--spec-type"; lacks "spec none" "speculation:"
# Without --speculation: mtp on the big tier (the default), when the build and the free memory allow it;
# a 16 GB card stays off without a word.
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb12342"
ok "spec default"; has "spec default" "speculation: mtp (the default on 24 GB cards; --speculation off turns it off) (llama.cpp b12342"
has "spec default" "--spec-type draft-mtp -md /var/lib/aisathome-node/models/mtp-Qwen3.8-27B-Q4_0.gguf --spec-draft-n-max 2"
has "spec default" "tier: big, speculation mtp: 1 x 196608 tokens"
run FAKE_MEM="$(card 24564 21979 'NVIDIA GeForce RTX 4090')" -- --dry-run --llama-build "$tmp/llb12342"
ok "spec default, RTX 4090 with a desktop"; has "spec default, RTX 4090 with a desktop" "speculation: mtp (the default"
run FAKE_MEM="$(card 24576 20999)" -- --dry-run --llama-build "$tmp/llb12342"
ok "spec default, little free"; has "spec default, little free" "speculation: off; mtp (the default on 24 GB cards; --speculation off turns it off) needs 21000 MiB free on the card, and it has 20999"
lacks "spec default, little free" "--spec-type"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb11146"
ok "spec default, old build"; has "spec default, old build" "speculation: off; mtp (the default"; lacks "spec default, old build" "--spec-type"
run FAKE_MEM="$(card 16303 15000 'NVIDIA GeForce RTX 5070 Ti')" -- --dry-run --llama-build "$tmp/llb12342"
ok "spec default, standard"; lacks "spec default, standard" "speculation:"; lacks "spec default, standard" "--spec-type"
# An earlier install's choice (/etc/aisathome-node/speculation, a copy of the installer pointed at a fake
# one): mtp and dflash2 stay, none (--speculation off) stays off, and "off" (what installers before the
# default wrote for every node) or nothing is the default.
sc="$tmp/spec-etc"; mkdir -p "$sc"
sed "s|^conf=/etc/aisathome-node\$|conf=$sc|" "$installer" > "$tmp/install-spec.sh"
for c in "mtp mtp" "dflash2 dflash2" "none off" "off mtp" "garbage mtp"; do
  read -r stored want <<<"$c"
  echo "$stored" > "$sc/speculation"
  out="$(env -i PATH="$PATH" FAKE_MEM="$(card 24576 24000)" bash "$tmp/install-spec.sh" --dry-run --llama-build "$tmp/llb12774" 2>&1)"; code=$?
  ok "stored speculation $stored"
  if [[ $want = off ]]; then lacks "stored speculation $stored" "--spec-type"; else has "stored speculation $stored" "tier: big, speculation $want:"; fi
done
grep -q 'printf .%s\\n. "$(spec_choice)" > /etc/aisathome-node/speculation' "$installer" || fail "the install does not keep the speculation choice"

# The muse family (--family muse): the Muse tier for the card (muse-small from 12 GB, muse-std from 16 GB,
# muse-big from 24 GB, with its own drafter always on), on a llama.cpp new enough for it (b13681), with the
# tier's model name and roles in node.json. Qwen's speculation does not apply.
fakellama "$tmp/llb13681" "version: 1.2.0-dev (build 13681, commit 5a1d2c3)"
mhf=https://huggingface.co/meta-models/Muse-Glimmer-1.5-30B-GGUF/resolve/916bf4e6737f6e99751310a7d4c569f21da516aa
check_muse() {  # check_muse <FAKE_MEM> <tier> <file> <ctx> <alias>
  run FAKE_MEM="$1" -- --dry-run "${nb[@]}" --llama-build "$tmp/llb13681" --family muse
  ok "muse $2 ($1)"
  has "muse $2 ($1)" "llama.cpp: b13681, new enough for the muse family (b13681)"
  has "muse $2 ($1)" "the $2 tier ($3, $(( $4 / 1024 ))k context)"
  has "muse $2 ($1)" "Muse-Glimmer-1.5-30B-$3.gguf "
  has "muse $2 ($1)" "--alias $5 "; has "muse $2 ($1)" "-np 1 --kv-unified-per-slot $4 "; has "muse $2 ($1)" "-ctk q8_0 -ctv q8_0 "
  json_is "muse $2 ($1)" 'c["models"]' '[{"ctx": '"$4"', "name": "'"$5"'", "roles": ["agent-muse"], "slots": 1}]'
  lacks "muse $2 ($1)" "mtp"
}
check_muse "$(card 24576 24000)" muse-big INT4-Q4_K 196608 muse-glimmer-1.5-30b
has "muse big drafter" "speculation: dflash, the muse-big tier's own drafter dflash-Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf"
has "muse big drafter" "--spec-type draft-dflash -md /var/lib/aisathome-node/models/dflash-Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf --spec-draft-n-max 7"
has "muse big drafter" "draft model: $mhf/dflash-Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf (sha256 f60ab6de"
has "muse big drafter" "tier: muse-big, speculation dflash: 1 x 196608 tokens, KV q8_0"
check_muse "$(card 16303 15000 'NVIDIA GeForce RTX 5070 Ti')" muse-std UD-IQ3_M 81920 muse-glimmer-1.5-30b-iq3
lacks "muse std" "--spec-type"; lacks "muse std" "speculation:"
check_muse "$(card 12282 11900 'NVIDIA GeForce RTX 4070')" muse-small IQ2_XXS 81920 muse-glimmer-1.5-30b-iq2
lacks "muse small" "--spec-type"
# Thresholds and free memory are the family's: below 12 GB, and a tier that does not fit, stop.
run FAKE_MEM="$(card 11264 11000 'NVIDIA GeForce RTX 2080 Ti')" -- --dry-run --llama-build "$tmp/llb13681" --family muse
[[ $code -eq 1 ]] || fail "muse, 11 GB card: exit $code, want 1"; has "muse, 11 GB card" "has 11264 MiB of memory; the muse family needs a card with 12 GB or more"
run FAKE_MEM="$(card 24576 18899)" -- --dry-run --llama-build "$tmp/llb13681" --family muse
[[ $code -eq 1 ]] || fail "muse big, little free: exit $code, want 1"; has "muse big, little free" "the muse-big tier (INT4-Q4_K, 192k context) needs 18900 MiB free"
# An engine too old for the family stops with the way to a -muse bundle; a dry run without one says what it needs.
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --llama-build "$tmp/llb12774" --family muse
[[ $code -eq 1 ]] || fail "muse, old engine: exit $code, want 1"
has "muse, old engine" "the muse family needs llama.cpp b13681 or newer, and this llama-server is b12774"; has "muse, old engine" "aisathome-node-bundle-linux-amd64-muse"
run FAKE_MEM="$(card 24576 24000)" -- --dry-run --family muse
ok "muse, no engine"; has "muse, no engine" "llama.cpp: the muse family needs b13681 or newer"
# --speculation is qwen's; an unknown family, and a --tier of another family, are refused.
run -- --dry-run --family muse --speculation mtp
usage_err "muse with --speculation"; has "muse with --speculation" "--speculation is for the qwen family"
run -- --dry-run --family llama
usage_err "bad family"; has "bad family" "--family must be qwen or muse"
run -- --download-only "$tmp" --family qwen --tier muse-big
usage_err "qwen family, muse tier"; has "qwen family, muse tier" "--tier muse-big is a tier of the muse family, not of --family qwen"
# --family qwen is the default family's install, as without it.
run -- --dry-run "${nb[@]}" --family qwen --llama-build "$tmp/llb12342"
ok "--family qwen"; has "--family qwen" "the big tier (UD-IQ4_XS, 192k context)"; has "--family qwen" "speculation: mtp (the default"
json_is "--family qwen" 'c["models"][0]["roles"]' '["deep", "agent"]'
# --download-only --tier muse-big: its model and its drafter (no real download: too little disk stops it
# after the choice of the model).
mkdir -p "$tmp/dlm0"
run FAKE_DF_KB=1000 -- --download-only "$tmp/dlm0" --tier muse-big
[[ $code -eq 1 ]] || fail "download --tier muse-big: exit $code, want 1"
has "download --tier muse-big" "model: the muse-big tier's Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf"
mkdir -p "$tmp/dlm" "$tmp/hfm"
head -c 30000 /dev/urandom > "$tmp/hfm/muse.gguf"; head -c 20000 /dev/urandom > "$tmp/hfm/draft.gguf"
mm=(MODEL_URL="file://$tmp/hfm/muse.gguf" MODEL_SHA256="$(sha256sum "$tmp/hfm/muse.gguf" | cut -d' ' -f1)" MODEL_SIZE=30000)
dmm=(DRAFT_URL="file://$tmp/hfm/draft.gguf" DRAFT_SHA256="$(sha256sum "$tmp/hfm/draft.gguf" | cut -d' ' -f1)" DRAFT_SIZE=20000)
run "${mm[@]}" "${dmm[@]}" -- --download-only "$tmp/dlm" --tier muse-big
ok "download, muse-big's drafter"; has "download, muse-big's drafter" "Install with --model $tmp/dlm/muse.gguf --family muse (the file is moved)"; cmp -s "$tmp/hfm/draft.gguf" "$tmp/dlm/draft.gguf" || fail "download, muse-big's drafter: not downloaded"
mkdir -p "$tmp/dlm2"
run "${mm[@]}" "${dmm[@]}" -- --download-only "$tmp/dlm2" --tier muse-std
ok "download, muse-std"; [[ ! -e "$tmp/dlm2/draft.gguf" ]] || fail "download, muse-std: a draft model was downloaded"
# An earlier install's family (/etc/aisathome-node/model-family, a copy of the installer pointed at a fake
# one) is kept: an update by hand or by the updater (install.sh --keep-token) stays muse; --family moves it.
fc="$tmp/family-etc"; mkdir -p "$fc"
sed "s|^conf=/etc/aisathome-node\$|conf=$fc|" "$installer" > "$tmp/install-family.sh"
for c in "muse - muse-big" "qwen - big" "garbage - big" "muse qwen big" "qwen muse muse-big"; do
  read -r stored flag want <<<"$c"
  echo "$stored" > "$fc/model-family"
  a=(--dry-run --llama-build "$tmp/llb13681"); [[ $flag = - ]] || a+=(--family "$flag")
  out="$(env -i PATH="$PATH" FAKE_MEM="$(card 24576 24000)" bash "$tmp/install-family.sh" "${a[@]}" 2>&1)"; code=$?
  ok "stored family $stored, --family $flag"; has "stored family $stored, --family $flag" "the $want tier ("
done
grep -q 'printf .%s\\n. "$family_set" > /etc/aisathome-node/model-family' "$installer" || fail "the install does not keep the family"
grep -q 'rm -f /etc/aisathome-node/model-family' "$installer" || fail "the install keeps a stale family file"

# Explicit variables override the tier, one at a time (testing); the free-memory check is skipped.
run SLOTS=3 -- --dry-run
ok "SLOTS override"; has "SLOTS override" "-np 3 --kv-unified-per-slot 196608 "; has "SLOTS override" "check is skipped"
run CTX_PER_SLOT=65536 -- --dry-run
ok "CTX override"; has "CTX override" "-np 1 --kv-unified-per-slot 65536 "
run CTX_PER_SLOT=65536 FAKE_MEM="$(card 16303 14000)" -- --dry-run
ok "CTX override, busy card"; has "CTX override, busy card" "tier: test settings (card: standard): 1 x 65536 tokens"
run KV_TYPE=q8_0 -- --dry-run
ok "KV override"; has "KV override" "-ctk q8_0 -ctv q8_0 "; lacks "KV override" "q4_0"
run REASONING_BUDGET=-1 CACHE_RAM_MIB=0 MODEL_ALIAS=my-model MIN_DECODE_TPS=12.5 -- --dry-run
ok "other overrides"; has "other overrides" "--reasoning-budget -1 "
has "other overrides" "--cache-ram 0 "; has "other overrides" "--alias my-model "; has "other overrides" "at least 12.5 tokens/s"
# cache_ram_for itself, for machines this one is not: 32 GB, 24 GB, 128 GB, unknown (0).
cache_ram_for() { :; }
eval "$(sed -n '/^cache_ram_for() {$/,/^}$/p' "$installer")"
for c in "32768 16384" "24576 12288" "131072 16384" "8192 4096" "0 2048"; do
  read -r total want <<<"$c"; got="$(cache_ram_for "$total")"
  [[ "$got" = "$want" ]] || { out="cache_ram_for $total = $got"; fail "cache for $total MiB of RAM: want $want"; }
done

# Invalid input is rejected with a usage error before anything is installed.
run PRESET=Balanced -- --dry-run
usage_err "preset is case-sensitive"
run KV_TYPE=q5_1 -- --dry-run
usage_err "bad KV_TYPE"; has "bad KV_TYPE" "KV_TYPE must be"
for bad in SLOTS=0 SLOTS=two CTX_PER_SLOT=-5 REASONING_BUDGET=-2 CACHE_RAM_MIB=1.5 "MODEL_ALIAS=a b" "MODEL_ALIAS=x;y" MIN_DECODE_TPS=-1 MIN_DECODE_TPS=fast; do
  run "$bad" -- --dry-run
  usage_err "$bad"
done
run -- --dry-run --frobnicate
usage_err "unknown flag"

# Local node UI: port, drop-in for the agent, and validation.
run -- --dry-run
ok "UI default"; has "UI default" "local UI: 7381"; has "UI default" "Environment=AISATHOME_UI_PORT=7381"
has "UI default" "Environment=AISATHOME_UI_PASSWORD_FILE=/etc/aisathome-node/ui-password"
has "UI default" "Environment=AISATHOME_STATE_FILE=/var/lib/aisathome-node/node-state.json"
has "UI default" "Environment=AISATHOME_RESTART_TRIGGER=/var/lib/aisathome-node/restart-engine"
has "UI default" "Environment=AISATHOME_CONTROL_TRIGGER=/var/lib/aisathome-node/node-control"
has "UI default" 'Environment="AISATHOME_PRESET=big: 1 x 196608 tokens, KV q4_0"'
# GPU access in the rendered units: major 195 is "nvidia-frontend" in /proc/devices up to driver
# 535 and "nvidia" from 545 on; with only the old name, driver 575 ran on the CPU (2026-10-18).
# device_rules <name> <unit text> <rule>...: each rule is a line of the unit.
device_rules() {
  local name="$1" text="$2" rule; shift 2
  for rule in "$@"; do grep -qxF "$rule" <<<"$text" || fail "$name: no line '$rule'"; done
}
dropin="$(sed -n '/^local UI: /,/^aisathome-llama.service:$/p' <<<"$out")"
llama="$(sed -n '/^aisathome-llama.service:$/,$p' <<<"$out")"
device_rules "UI drop-in" "$dropin" "DeviceAllow=char-nvidia-frontend rw" "DeviceAllow=char-nvidia rw"
device_rules "llama unit" "$llama" "DeviceAllow=char-nvidia-frontend rw" "DeviceAllow=char-nvidia rw" \
  "DeviceAllow=char-nvidia-uvm rw" "DeviceAllow=char-nvidia-caps r" "ProtectClock=yes" "User=aisathome-llama" "Group=aisathome-llama" \
  "After=nvidia-resume.service" "Environment=GGML_NO_BACKTRACE=1"
grep -q '^ExecStart=/opt/aisathome-node/bin/llama-server -m /var/lib/aisathome-node/models/model.gguf ' <<<"$llama" ||
  fail "llama unit: no ExecStart"
run UI_PORT=8123 FAKE_MEM="$(card 16303 15841)" -- --dry-run
ok "UI_PORT"; has "UI_PORT" "AISATHOME_UI_PORT=8123"; has "UI_PORT" "AISATHOME_PRESET=standard: 1 x 81920 tokens, KV q4_0"
run UI_PORT=off -- --dry-run
ok "UI off"; has "UI off" "AISATHOME_UI_PORT=off"; lacks "UI off" "AISATHOME_CONTROL_TRIGGER"
# Without UI_PORT, an installed node's setting stays (an update keeps "off" or a port of its own); UI_PORT wins.
printf '[Service]\nEnvironment=AISATHOME_UI_PORT=off\nEnvironment=AISATHOME_UI_PASSWORD_FILE=/x\n' > "$tmp/dropin-off"
printf '[Service]\nEnvironment=AISATHOME_UI_PORT=8124\n' > "$tmp/dropin-8124"
run AISATHOME_TEST_UI_DROPIN="$tmp/dropin-off" -- --dry-run
ok "UI off, kept"; has "UI off, kept" "local UI: off"; lacks "UI off, kept" "AISATHOME_CONTROL_TRIGGER"
run AISATHOME_TEST_UI_DROPIN="$tmp/dropin-8124" -- --dry-run
ok "UI port, kept"; has "UI port, kept" "local UI: 8124"
run AISATHOME_TEST_UI_DROPIN="$tmp/dropin-off" UI_PORT=7390 -- --dry-run
ok "UI_PORT over the installed"; has "UI_PORT over the installed" "local UI: 7390"
for bad in UI_PORT=80 UI_PORT=8000 UI_PORT=70000 UI_PORT=abc "UI_PORT=7381;x" UI_PORT=07381; do
  run "$bad" -- --dry-run
  usage_err "$bad"
done

# --node-release: download, signature and checksum checks against a fake release served over file://,
# signed by test keys made here (the installer trusts the test key through AISATHOME_TEST_ALLOWED_SIGNERS).
case "$(uname -m)" in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) arch="" ;; esac
if [[ -n "$arch" ]] && ! command -v ssh-keygen >/dev/null; then
  [[ -z "${CI:-}" ]] || fail "CI needs ssh-keygen for the --node-release tests"
  echo "skipping --node-release tests: no ssh-keygen"; arch=""
fi
if [[ -n "$arch" ]]; then
  rel="$tmp/rel"; mkdir "$rel" "$rel/keys"
  asset="aisathome-node-linux-$arch"
  for k in release other; do ssh-keygen -q -t ed25519 -N '' -C "test $k" -f "$rel/keys/$k"; done
  printf 'aisathome-release namespaces="aisathome-release" %s\n' "$(cut -d' ' -f1,2 "$rel/keys/release.pub")" > "$rel/keys/allowed_signers"
  # make_release <dir>: a fake binary with a matching SHA256SUMS (plus another asset's line).
  make_release() {
    mkdir -p "$1"
    cp "$tmp/aisathome-node" "$1/$asset"
    (cd "$1" && sha256sum "$asset" > SHA256SUMS && echo "$(printf '0%.0s' {1..64})  aisathome-gateway-linux-$arch" >> SHA256SUMS)
  }
  # sign_release <dir> <version> [expires] [key]: its MANIFEST (naming its SHA256SUMS) and MANIFEST.sig.
  sign_release() {
    local exp="${3:-2999-01-01T00:00:00Z}" z
    z="$(printf '0%.0s' {1..64})"
    { echo "aisathome-release-manifest 1"; echo "version $2"; echo "released 2026-01-01T00:00:00Z"; echo "expires $exp"
      echo "sha256sums $(sha256sum "$1/SHA256SUMS" | cut -d' ' -f1) $(stat -c %s "$1/SHA256SUMS")"
      echo "file linux-amd64 aisathome-node-bundle-linux-amd64.tar.xz $z 1"; echo "file windows-amd64 AIsAtHome-node-setup-$2.exe $z 1"
    } > "$1/MANIFEST"
    rm -f "$1/MANIFEST.sig"
    ssh-keygen -Y sign -q -f "$rel/keys/${4:-release}" -n aisathome-release "$1/MANIFEST"
  }
  make_release "$rel/latest/download"; sign_release "$rel/latest/download" v1.2.3
  make_release "$rel/download/v1.2.3"; sign_release "$rel/download/v1.2.3" v1.2.3
  make_release "$rel/download/v1.2.4"; sign_release "$rel/download/v1.2.4" v1.2.4; echo tampered >> "$rel/download/v1.2.4/$asset"
  make_release "$rel/download/v1.2.5"; sed -i "/ $asset\$/d" "$rel/download/v1.2.5/SHA256SUMS"; sign_release "$rel/download/v1.2.5" v1.2.5
  make_release "$rel/download/v1.2.6"; sign_release "$rel/download/v1.2.6" v1.2.6 "" other
  make_release "$rel/download/v1.2.7"; sign_release "$rel/download/v1.2.7" v1.2.7 2026-01-02T00:00:00Z
  make_release "$rel/download/v1.2.8"; sign_release "$rel/download/v1.2.8" v1.2.8; echo "$(printf '1%.0s' {1..64})  extra" >> "$rel/download/v1.2.8/SHA256SUMS"
  make_release "$rel/download/v1.2.9"; sign_release "$rel/download/v1.2.9" v1.2.3
  make_release "$rel/download/v1.3.0"
  mkdir "$rel/tmp"
  base="AISATHOME_RELEASE_URL=file://$rel"
  keys="AISATHOME_TEST_ALLOWED_SIGNERS=$rel/keys/allowed_signers"

  run "$base" "$keys" TMPDIR="$rel/tmp" -- --dry-run --node-release latest
  ok "release latest"; has "release latest" "$asset from file://$rel/latest/download"
  has "release latest" "MANIFEST signed by a release key, valid until 2999-01-01T00:00:00Z (verified)"
  has "release latest" "(verified)"; has "release latest" "-np 1 --kv-unified-per-slot 196608 "
  run "$base" "$keys" TMPDIR="$rel/tmp" -- --dry-run --node-release v1.2.3
  ok "release tag"; has "release tag" "file://$rel/download/v1.2.3"; has "release tag" "-np 1 "
  run "$base" TMPDIR="$rel/tmp" -- --dry-run --node-release v1.2.3
  [[ $code -eq 1 ]] || fail "built-in keys: exit $code, want 1"; has "built-in keys" "not signed by a release key"
  run "$base" "$keys" TMPDIR="$rel/tmp" -- --dry-run --node-release v1.2.4
  [[ $code -eq 1 ]] || fail "tampered binary: exit $code, want 1"; has "tampered binary" "checksum mismatch"
  run "$base" "$keys" TMPDIR="$rel/tmp" -- --dry-run --node-release v1.2.5
  [[ $code -eq 1 ]] || fail "missing checksum: exit $code, want 1"; has "missing checksum" "no checksum for $asset"
  run "$base" "$keys" TMPDIR="$rel/tmp" -- --dry-run --node-release v1.2.6
  [[ $code -eq 1 ]] || fail "other key: exit $code, want 1"; has "other key" "not signed by a release key"
  run "$base" "$keys" TMPDIR="$rel/tmp" -- --dry-run --node-release v1.2.7
  [[ $code -eq 1 ]] || fail "expired: exit $code, want 1"; has "expired" "expired at 2026-01-02T00:00:00Z"
  run "$base" "$keys" TMPDIR="$rel/tmp" -- --dry-run --node-release v1.2.8
  [[ $code -eq 1 ]] || fail "changed SHA256SUMS: exit $code, want 1"; has "changed SHA256SUMS" "is not the one its signed MANIFEST names"
  run "$base" "$keys" TMPDIR="$rel/tmp" -- --dry-run --node-release v1.2.9
  [[ $code -eq 1 ]] || fail "other version: exit $code, want 1"; has "other version" "is for v1.2.3, not v1.2.9"
  run "$base" "$keys" TMPDIR="$rel/tmp" -- --dry-run --node-release v1.3.0
  [[ $code -eq 1 ]] || fail "unsigned release: exit $code, want 1"; has "unsigned release" "download failed: file://$rel/download/v1.3.0/MANIFEST"
  run "$base" "$keys" TMPDIR="$rel/tmp" -- --node-release v1.2.3
  usage_err "test keys on an install"; has "test keys on an install" "for tests with --dry-run only"
  printf '#!/bin/sh\necho "aisathome-node v1.3.0"\n' > "$rel/newer-node"; chmod +x "$rel/newer-node"
  run "$base" "$keys" AISATHOME_TEST_INSTALLED_NODE="$rel/newer-node" TMPDIR="$rel/tmp" -- --dry-run --node-release latest
  [[ $code -eq 1 ]] || fail "older latest: exit $code, want 1"; has "older latest" "older than the installed v1.3.0"
  run "$base" "$keys" AISATHOME_TEST_INSTALLED_NODE="$rel/newer-node" TMPDIR="$rel/tmp" -- --dry-run --node-release v1.2.3
  ok "older tag by name"
  printf '#!/bin/sh\necho "aisathome-node v1.2.3-rc1"\n' > "$rel/rc-node"; chmod +x "$rel/rc-node"
  run "$base" "$keys" AISATHOME_TEST_INSTALLED_NODE="$rel/rc-node" TMPDIR="$rel/tmp" -- --dry-run --node-release latest
  ok "latest over its release candidate"
  printf '#!/bin/sh\necho "aisathome-node dev"\n' > "$rel/dev-node"; chmod +x "$rel/dev-node"
  run "$base" "$keys" AISATHOME_TEST_INSTALLED_NODE="$rel/dev-node" TMPDIR="$rel/tmp" -- --dry-run --node-release latest
  [[ $code -eq 1 ]] || fail "unknown installed version: exit $code, want 1"; has "unknown installed version" "cannot tell the installed node's version"
  run "$base" AISATHOME_TEST_INSTALLED_NODE="$rel/newer-node" TMPDIR="$rel/tmp" -- --node-release v1.2.3
  usage_err "test node on an install"; has "test node on an install" "AISATHOME_TEST_INSTALLED_NODE is for tests with --dry-run only"
  make_release "$rel/download/v1.3.1"; sign_release "$rel/download/v1.3.1" v1.3.1
  sed -i '2a sha256sums '"$(printf '0%.0s' {1..64})"' 1' "$rel/download/v1.3.1/MANIFEST"; rm "$rel/download/v1.3.1/MANIFEST.sig"
  ssh-keygen -Y sign -q -f "$rel/keys/release" -n aisathome-release "$rel/download/v1.3.1/MANIFEST"
  run "$base" "$keys" TMPDIR="$rel/tmp" -- --dry-run --node-release v1.3.1
  [[ $code -eq 1 ]] || fail "two sha256sums: exit $code, want 1"; has "two sha256sums" "has 2 sha256sums lines"
  run "$base" "$keys" TMPDIR="$rel/tmp" -- --dry-run --node-release v9.9.9
  [[ $code -eq 1 ]] || fail "missing release: exit $code, want 1"; has "missing release" "download failed"
  [[ -z "$(ls -A "$rel/tmp")" ]] || fail "download directory left behind: $(ls "$rel/tmp")"
else
  echo "skipping --node-release tests: no release binary for $(uname -m)"
fi
for bad in 1.2.3 v1.2 "v1.2.3;x" "../v1.2.3"; do
  run -- --dry-run --node-release "$bad"
  usage_err "--node-release $bad"
done
run -- --dry-run --node-release latest --node-bin /bin/true
usage_err "--node-bin and --node-release"
run AISATHOME_RELEASE_URL=http://example.invalid -- --dry-run --node-release latest
usage_err "plain http release URL"

# The pinned model and a generated node.json, from the repository (no bundle): a dry run
# shows the download plan and checks the free disk space.
run -- --dry-run "${nb[@]}" --node-id test-node
ok "model plan"; has "model plan" "model: $hf/Qwen3.8-27B-UD-IQ4_XS.gguf"
has "model plan" "sha256 $iq4sha, 14.3 GB"
has "model plan" "disk: 102.4 GB free"; lacks "model plan" "compute capability"
json_is "model plan" node_id test-node; json_is "model plan" gateway_url wss://api.aisathome.org/v1/node/connect
json_is "model plan" upstream http://127.0.0.1:8000
json_is "model plan" 'c["models"]' '[{"ctx": 196608, "name": "qwen3.8-27b", "roles": ["deep", "agent"], "slots": 1}]'
run FAKE_MEM="$(card 16303 15841 'NVIDIA GeForce RTX 5070 Ti')" -- --dry-run "${nb[@]}" --node-id test-node
ok "model plan, standard"; has "model plan, standard" "model: $hf/Qwen3.8-27B-UD-Q3_K_XL.gguf (sha256 $q3sha, 13.1 GB)"
json_is "model plan, standard" 'c["models"][0]["name"]' qwen3.8-27b-q3; json_is "model plan, standard" 'c["models"][0]["ctx"]' 81920
lacks "model plan, standard" "IQ4_XS.gguf"
# Sizes print with a decimal point in any locale (a comma locale gave "16,5 GB").
comma_locale="$(locale -a 2>/dev/null | grep -m1 -iE '^(nb_NO|de_DE|fr_FR)\.utf-?8$' || true)"
if [[ -n "$comma_locale" ]]; then
  run LC_ALL="$comma_locale" -- --dry-run
  ok "comma locale"; has "comma locale" "14.3 GB) to"; lacks "comma locale" "14,3"
fi
run FAKE_DF_KB=10000000 -- --dry-run
[[ $code -eq 1 ]] || fail "no disk space: exit $code, want 1"; has "no disk space" "not enough disk space"
# A dry run without root cannot see into an installed node's models folder (the model may be there): it leaves
# the disk check to the install, which runs as root.
if [[ $EUID -ne 0 ]]; then
  mkdir -p "$tmp/models-hidden"; chmod 000 "$tmp/models-hidden"
  run FAKE_DF_KB=10000000 AISATHOME_TEST_MODELS_DIR="$tmp/models-hidden" -- --dry-run
  ok "models not readable"; has "models not readable" "not readable without sudo, so its model cannot be counted"
  lacks "models not readable" "not enough disk space"
  chmod 700 "$tmp/models-hidden"
fi
# --model: only the pinned file (checked by size in a dry run, by SHA-256 when installing).
head -c 4096 /dev/urandom > "$tmp/own-model.gguf"
osha="$(sha256sum "$tmp/own-model.gguf" | cut -d' ' -f1)"
run FAKE_DF_KB=10000000 MODEL_URL=https://example.org/m/own-model.gguf MODEL_SHA256="$osha" MODEL_SIZE=4096 -- --dry-run --model "$tmp/own-model.gguf"
ok "--model skips the download"; lacks "--model skips the download" "example.org"
run -- --dry-run --model /etc/hostname
[[ $code -eq 1 ]] || fail "--model, another file: exit $code, want 1"
has "--model, another file" "/etc/hostname is not the network's model"; has "--model, another file" "the pinned Qwen3.8-27B-UD-IQ4_XS.gguf has 14252845984"
run FAKE_MEM="$(card 16303 15841)" -- --dry-run --model /etc/hostname
[[ $code -eq 1 ]] || fail "--model, another file, standard: exit $code, want 1"
has "--model, another file, standard" "the pinned Qwen3.8-27B-UD-Q3_K_XL.gguf has 13146393504"
# The other tier's file (sparse files of the pinned sizes): refused with the tier's own file named.
truncate -s 14252845984 "$tmp/iq4.gguf"; truncate -s 13146393504 "$tmp/q3.gguf"
run FAKE_MEM="$(card 16303 15841)" -- --dry-run --model "$tmp/iq4.gguf"
[[ $code -eq 1 ]] || fail "--model, big tier's file on a 16 GB card: exit $code, want 1"
has "--model, big file, standard card" "$tmp/iq4.gguf is the big tier's model (UD-IQ4_XS, 192k context); this card is in the standard tier, which runs Qwen3.8-27B-UD-Q3_K_XL.gguf"
has "--model, big file, standard card" "--download-only <dir> --tier standard"
run -- --dry-run --model "$tmp/q3.gguf"
[[ $code -eq 1 ]] || fail "--model, standard tier's file on a 24 GB card: exit $code, want 1"
has "--model, standard file, big card" "is the standard tier's model (UD-Q3_K_XL, 80k context); this card is in the big tier, which runs Qwen3.8-27B-UD-IQ4_XS.gguf"
run FAKE_MEM="$(card 16303 15841)" -- --dry-run --model "$tmp/q3.gguf"
ok "--model, the standard tier's file"; has "--model, the standard tier's file" "--alias qwen3.8-27b-q3 "
run -- --dry-run --model "$tmp/iq4.gguf"
ok "--model, the big tier's file"; has "--model, the big tier's file" "--alias qwen3.8-27b "
eval "$(sed -n '/^check_model_file() {/,/^}/p;/^tier_model() {/,/^}/p;/^tier_text() /p;/^tier_ctx() /p' "$installer")"
die() { echo "$1"; exit 1; }
out="$(model_size=4096 model_sha="$osha" model_name=own-model.gguf check_model_file "$tmp/own-model.gguf" 1 2>&1)"; code=$?
ok "check_model_file, the pinned file"; has "check_model_file, the pinned file" "(verified)"
out="$(model_size=4096 model_sha="$(printf 'a%.0s' {1..64})" model_name=own-model.gguf check_model_file "$tmp/own-model.gguf" 1 2>&1)"; code=$?
[[ $code -ne 0 ]] || fail "check_model_file, same size, other hash: accepted"; has "check_model_file, other hash" "is not the network's model: sha256 $osha"
unset -f check_model_file tier_model tier_text tier_ctx die
run -- --dry-run --model /nonexistent.gguf
[[ $code -eq 1 ]] || fail "missing model file: exit $code, want 1"; has "missing model file" "no model file"
run FAKE_MEM="$(card 16303 15841)" -- --dry-run "${nb[@]}" --gateway-url wss://gw.example.org:8443/v1/node/connect --node-id n1
ok "node.json follows the tier"; json_is "node.json follows the tier" 'c["models"][0]["ctx"]' 81920
json_is "node.json follows the tier" gateway_url wss://gw.example.org:8443/v1/node/connect
# --node-config: shown canonical (keys in lower case, no token); not JSON, refused.
printf '{"Node_ID": "mine", "Gateway_URL": "wss://gw.example.org/v1/node/connect", "token": "nt-x"}\n' > "$tmp/own-node.json"
run -- --dry-run "${nb[@]}" --node-config "$tmp/own-node.json"
ok "--node-config"; has "--node-config" "node.json (from --node-config, canonical)"; json_is "--node-config" node_id mine
lacks "--node-config" "nt-x"
# A dry run shows no credentials from it (an upstream's user and password, credential-like keys).
printf '{"gateway_url": "wss://gw.example.org/v1/node/connect", "upstream": "http://admin:hunter2@127.0.0.1:8000", "api_key": "sk-abc"}\n' > "$tmp/cred-node.json"
run -- --dry-run "${nb[@]}" --node-config "$tmp/cred-node.json"
ok "--node-config with credentials"; lacks "--node-config with credentials" "hunter2"; lacks "--node-config with credentials" "sk-abc"
json_is "--node-config with credentials" upstream http://REDACTED@127.0.0.1:8000
run -- --dry-run "${nb[@]}" --node-config /etc/hostname
usage_err "--node-config, not JSON"
# Without the node binary a dry run says it cannot show node.json and the account plan.
run -- --dry-run --node-id n1
ok "dry run without a node binary"; has "dry run without a node binary" "this dry run has no node binary"
for bad in "--node-id a\ b" "--node-id -x" "--gateway-url http://gw.example.org" "--gateway-url wss://gw/x?y" "--node-config $tmp/own-node.json --node-id n1"; do
  eval "run -- --dry-run \"\${nb[@]}\" $bad"
  usage_err "$bad"
done
for bad in "MODEL_URL=file:///x.gguf" "MODEL_URL=http://x/m.gguf MODEL_SHA256=$(printf 'a%.0s' {1..64}) MODEL_SIZE=1" \
           "MODEL_URL=file:///x.gguf MODEL_SHA256=abc MODEL_SIZE=1" "MODEL_URL=file:///x.gguf MODEL_SHA256=$(printf 'a%.0s' {1..64}) MODEL_SIZE=0"; do
  eval "run $bad -- --dry-run"
  usage_err "$bad"
done

# A dry run reads the installed node.json (a copy of the installer pointed at a fake /etc/aisathome-node)
# through config preflight: an update keeps the installed node id and gateway unless the flags give others.
# (The installed token's fate, the account question and the gateway rules are aisathome-node's own:
# node/cmd/aisathome-node/preflight_test.go, and handoff_test.sh end to end.)
etc="$tmp/etc"; mkdir "$etc"
stgw=wss://staging.example.org/v1/node/connect
printf '{"node_id": "box-1", "gateway_url": "%s", "slots": 2}\n' "$stgw" > "$etc/node.json"
sed "s|^conf=/etc/aisathome-node\$|conf=$etc|" "$installer" > "$tmp/install-conf.sh"
grep -q "^conf=$etc\$" "$tmp/install-conf.sh" || fail "no conf= line to point at the fake install"
out="$(env -i PATH="$PATH" bash "$tmp/install-conf.sh" --dry-run "${nb[@]}" 2>&1)"; code=$?
ok "rerun keeps node.json"; json_is "rerun keeps node.json" node_id box-1; json_is "rerun keeps node.json" gateway_url "$stgw"
out="$(env -i PATH="$PATH" bash "$tmp/install-conf.sh" --dry-run "${nb[@]}" --node-id n2 --gateway-url wss://gw.example.org/v1/node/connect 2>&1)"; code=$?
ok "flags over installed"; json_is "flags over installed" node_id n2; json_is "flags over installed" gateway_url wss://gw.example.org/v1/node/connect
# An installed node.json with keys equal in any case is refused, as the agent and aisathome-node link refuse it.
cp "$etc/node.json" "$tmp/node.json.keep"
printf '{"node_id": "box-1", "gateway_url": "%s", "Gateway_URL": "wss://other.example/v1/node/connect"}\n' "$stgw" > "$etc/node.json"
out="$(env -i PATH="$PATH" bash "$tmp/install-conf.sh" --dry-run "${nb[@]}" 2>&1)"; code=$?
usage_err "installed node.json, case variants"; has "installed node.json, case variants" "appears more than once"
cp "$tmp/node.json.keep" "$etc/node.json"
out="$(env -i PATH="$PATH" bash "$tmp/install-conf.sh" --dry-run "${nb[@]}" --anonymous --gateway-url "$stgw" 2>&1)"; code=$?
ok "dry run, --anonymous over a token"; has "dry run, --anonymous over a token" "account: none; the install ends with registering this node without an account"
has "dry run, --anonymous over a token" "an installed token recorded for this gateway is kept instead"

# A gateway change on a node that has a token (linking, or a pasted token for the new gateway): the
# installed token is moved aside and the node stopped BEFORE the new node.json is installed (so the new
# node.json and the old token never sit side by side, and the old token is never sent to the new
# gateway), and comes back with its node.json only if the install stops before its link step.
# (park_token=1: config preflight found the installed token is not this install's gateway's, as on a gateway change.)
# installed_value <node.json> <key>: a string field of a node.json, or "" (a test helper).
installed_value() { python3 -c 'import json,sys
try: v=json.load(open(sys.argv[1])).get(sys.argv[2], "")
except Exception: v=""
print(v if isinstance(v, str) else "")' "$1" "$2"; }
dl_pid=""
eval "$(sed -n '/^set_aside_before_link() {/,/^}/p;/^stop_node() {/,/^}/p;/^restore_unlinked() {/,/^}/p;/^on_exit() { .*; }$/p' "$installer")"
declare -F set_aside_before_link stop_node restore_unlinked on_exit >/dev/null || fail "set_aside_before_link, stop_node, restore_unlinked or on_exit not found"
oldtok="nt-n-0123abcd.$(printf 'O%.0s' {1..43})"
node_was_on=0 park_token=1
# aside_dir <dir> <installed gateway>: a fake /etc/aisathome-node with node.json and token.env, and the
# node's service off.
aside_dir() {
  rm -rf "$1"; mkdir -p "$1"
  printf '{"node_id": "n-0123abcd", "gateway_url": "%s"}\n' "$2" > "$1/node.json"
  printf 'AISATHOME_NODE_TOKEN=%s\n' "$oldtok" > "$1/token.env"; chmod 600 "$1/token.env"
  echo inactive > "$tmp/node.state"
}
# systemctl for the node's service: its ActiveState in $tmp/node.state; stop and start are logged with
# where the token and the gateway are at that moment; stop fails (the node stays on) with fake_stop_fails=1,
# or succeeds but leaves the state fake_stop_leaves; fake_load is the unit's LoadState.
systemctl() {
  case "$*" in
    "show -p ActiveState --value aisathome-node") cat "$tmp/node.state" ;;
    "show -p LoadState --value aisathome-node") echo "${fake_load:-loaded}" ;;
    "stop aisathome-node"|"start aisathome-node")
      echo "systemctl $* token.env:$([[ -e "$aside/token.env" ]] && echo here || echo aside) gw:$(installed_value "$aside/node.json" gateway_url)" >> "$tmp/systemctl.log"
      if [[ $1 = start ]]; then echo active > "$tmp/node.state"
      elif [[ ${fake_stop_fails:-0} = 1 ]]; then return 1
      else echo "${fake_stop_leaves:-inactive}" > "$tmp/node.state"; fi ;;
    *) return 1 ;;
  esac
}
oldgw=wss://gw.example.org/v1/node/connect newgw=wss://api.aisathome.org/v1/node/connect
gateway_url="$newgw" # the gateway config preflight chose for the install
printf '{"gateway_url": "%s"}\n' "$oldgw" > "$tmp/same.json"
printf '{"gateway_url": "%s"}\n' "$newgw" > "$tmp/new.json"
aside="$tmp/aside"
# A token recorded for this gateway (park_token=0): it stays (a link that does not happen leaves the node as it was).
aside_dir "$aside" "$oldgw"; token_aside=0
out="$(park_token=0; gateway_url="$oldgw" set_aside_before_link "$aside"; echo "aside=$token_aside" 2>&1)"
[[ -s "$aside/token.env" && ! -e "$aside/token.env.unlinked" && "$out" = *"aside=0"* ]] || fail "same gateway: the token was moved"
# Another gateway: moved aside, with a copy of the node.json it was made for; never printed.
aside_dir "$aside" "$oldgw"; token_aside=0
set_aside_before_link "$aside" 2>"$tmp/aside.err"; out="$(cat "$tmp/aside.err")"
[[ $token_aside = 1 && ! -e "$aside/token.env" && "$(cat "$aside/token.env.unlinked")" = "AISATHOME_NODE_TOKEN=$oldtok" ]] || fail "another gateway: the token stayed"
[[ "$(installed_value "$aside/node.json.unlinked" gateway_url)" = "$oldgw" ]] || fail "another gateway: no copy of the old node.json"
has "token moved aside" "moved aside"; lacks "token moved aside" "$oldtok"
# The install stops before the link step: the new node.json is replaced by the old one and the token
# comes back with it.
cp "$tmp/new.json" "$aside/node.json"
restore_unlinked "$aside" 2>/dev/null
[[ $token_aside = 0 && "$(cat "$aside/token.env")" = "AISATHOME_NODE_TOKEN=$oldtok" && "$(installed_value "$aside/node.json" gateway_url)" = "$oldgw" &&
   ! -e "$aside/token.env.unlinked" && ! -e "$aside/node.json.unlinked" ]] || fail "abort before linking: the old token and node.json are not back"
[[ "$(stat -c %a "$aside/token.env")" = 600 ]] || fail "abort before linking: token.env mode $(stat -c %a "$aside/token.env")"
# The link step started (token_aside=0): a link that did not happen leaves the token aside.
aside_dir "$aside" "$oldgw"; token_aside=0
set_aside_before_link "$aside" 2>/dev/null; cp "$tmp/new.json" "$aside/node.json"; token_aside=0
restore_unlinked "$aside" 2>/dev/null
[[ ! -e "$aside/token.env" && -s "$aside/token.env.unlinked" && "$(installed_value "$aside/node.json" gateway_url)" = "$newgw" ]] ||
  fail "a link that did not happen: the old token is back beside the new gateway"
# No installed node.json (its gateway unknown): the token goes aside and stays aside.
aside_dir "$aside" "$oldgw"; rm "$aside/node.json"; token_aside=0
set_aside_before_link "$aside" 2>/dev/null; cp "$tmp/new.json" "$aside/node.json"
restore_unlinked "$aside" 2>/dev/null
[[ ! -e "$aside/token.env" && -s "$aside/token.env.unlinked" ]] || fail "no installed node.json: the token came back beside the new gateway"
# The node is stopped once the token is aside, still beside the old node.json: a start already under way
# may have read the old token.env, and must be gone before the new node.json is installed.
aside_dir "$aside" "$oldgw"; token_aside=0
: > "$tmp/systemctl.log"; set_aside_before_link "$aside" 2>/dev/null
[[ "$(cat "$tmp/systemctl.log")" = "systemctl stop aisathome-node token.env:aside gw:$oldgw" ]] ||
  fail "set aside: the node is not stopped after the token went aside: $(cat "$tmp/systemctl.log")"
park_token=0; : > "$tmp/systemctl.log"; aside_dir "$aside" "$oldgw"; gateway_url="$oldgw" set_aside_before_link "$aside" 2>/dev/null
[[ ! -s "$tmp/systemctl.log" ]] || fail "same gateway: the node was stopped"
# Same gateway in node.json, but a token not recorded for it (as on that machine): moved aside and the node
# stopped, before the new node.json.
: > "$tmp/systemctl.log"; aside_dir "$aside" "$oldgw"; echo active > "$tmp/node.state"; park_token=1
gateway_url="$oldgw" set_aside_before_link "$aside" 2>"$tmp/aside.err"
[[ ! -e "$aside/token.env" && -s "$aside/token.env.unlinked" ]] || fail "a token not recorded for this gateway stayed"
[[ "$(cat "$tmp/systemctl.log")" = "systemctl stop aisathome-node token.env:aside gw:$oldgw" ]] || fail "unrecorded token: the node was not stopped: $(cat "$tmp/systemctl.log")"
grep -q "not $oldgw's: moved aside" "$tmp/aside.err" || fail "unrecorded token: no message"
token_aside=0
# install_until <how> [state]: a node that is on (or in state), then an install (with on_exit) that sets the token aside,
# installs the new node.json and ends with <how>; sets out (its messages) and code.
install_until() {
  aside_dir "$aside" "$oldgw"; echo "${2:-active}" > "$tmp/node.state"; : > "$tmp/systemctl.log"
  out="$( ( conf="$aside" work="" token_aside=0 node_was_on=0; die() { echo "$1" >&2; exit "${2:-1}"; }; trap on_exit EXIT
    set_aside_before_link "$conf"; cp "$tmp/new.json" "$conf/node.json"; echo "new node.json installed"
    eval "$1" ) 2>&1)"; code=$?
}
# The node does not stop: the install stops before the new node.json, with the old token back beside its
# own node.json.
fake_stop_fails=1 install_until "exit 0"
[[ $code -ne 0 ]] || fail "the node did not stop: the install went on"
has "the node did not stop" "did not stop"; lacks "the node did not stop" "new node.json installed"
[[ "$(cat "$aside/token.env" 2>/dev/null)" = "AISATHOME_NODE_TOKEN=$oldtok" && "$(installed_value "$aside/node.json" gateway_url)" = "$oldgw" &&
   ! -e "$aside/token.env.unlinked" ]] || fail "the node did not stop: the old token and node.json are not as they were"
# A stop that returns but leaves the node starting counts as not stopped.
fake_stop_leaves=activating install_until "exit 0"
[[ $code -ne 0 && "$out" != *"new node.json installed"* ]] || fail "the node is still starting after the stop: the install went on"
# No node unit (stop fails, LoadState not-found): nothing to stop, the install goes on.
fake_stop_fails=1 fake_load=not-found install_until "exit 0" inactive
[[ $code -eq 0 && "$out" == *"new node.json installed"* ]] || fail "no node unit: the install stopped"
# The install stops before its link step: a node that was on starts again, once its token and node.json
# are back; one that was off stays off.
install_until "exit 1"
[[ "$(tail -n 1 "$tmp/systemctl.log")" = "systemctl start aisathome-node token.env:here gw:$oldgw" ]] ||
  fail "abort before linking: the node that was on did not start again with its old token and node.json: $(cat "$tmp/systemctl.log")"
aside_dir "$aside" "$oldgw"; : > "$tmp/systemctl.log"
( conf="$aside" work="" token_aside=0 node_was_on=0; trap on_exit EXIT
  set_aside_before_link "$conf"; cp "$tmp/new.json" "$conf/node.json"; exit 1 ) 2>/dev/null
! grep -q start "$tmp/systemctl.log" || fail "abort before linking: a node that was off was started"
# Rollback with a pasted token (code review 2026-11-23): the install wrote a new token for the new gateway, then
# stopped: the node is stopped first, the new token removed, then the old node.json and only then the old
# token come back, so at no moment does a token sit beside another gateway's node.json.
aside_dir "$aside" "$oldgw"; echo active > "$tmp/node.state"; : > "$tmp/systemctl.log"
( conf="$aside" work="" token_aside=0 node_was_on=0; trap on_exit EXIT
  set_aside_before_link "$conf"; cp "$tmp/new.json" "$conf/node.json"
  printf 'AISATHOME_NODE_TOKEN=nt-n-0000000c.NEW\nAISATHOME_TOKEN_GATEWAY=%s\n' "$newgw" > "$conf/token.env"
  echo active > "$tmp/node.state" # a start under way picked the new files up
  exit 1 ) 2>/dev/null
[[ "$(sed -n 2p "$tmp/systemctl.log")" = "systemctl stop aisathome-node token.env:here gw:$newgw" ]] ||
  fail "rollback with a pasted token: the node was not stopped before the files went back: $(cat "$tmp/systemctl.log")"
[[ "$(tail -n 1 "$tmp/systemctl.log")" = "systemctl start aisathome-node token.env:here gw:$oldgw" ]] ||
  fail "rollback with a pasted token: the node did not start again with its old files: $(cat "$tmp/systemctl.log")"
[[ "$(cat "$aside/token.env")" = "AISATHOME_NODE_TOKEN=$oldtok" && "$(installed_value "$aside/node.json" gateway_url)" = "$oldgw" ]] ||
  fail "rollback with a pasted token: the old token and node.json are not back"
grep -q -- '-NEW' "$aside/token.env" && fail "rollback with a pasted token: the new token stayed"
sed -n '/^restore_unlinked() {/,/^}/p' "$installer" | awk '/stop_node/{s=NR} /rm -f "\$1\/token.env"/{r=NR} /node.json.unlinked" "\$1\/node.json"/{n=NR} /token.env.unlinked" "\$1\/token.env"/{t=NR} END{exit !(s && s<r && r<n && n<t)}' ||
  fail "restore_unlinked: not stop, remove the new token, old node.json, old token, in that order"
# on_exit puts the token back when the installer ends early: an error exit and a signal (TERM).
for how in "exit 1" "kill -TERM \$BASHPID; sleep 5"; do
  aside_dir "$aside" "$oldgw"
  { ( conf="$aside" work="" token_aside=0; trap on_exit EXIT
    set_aside_before_link "$conf" 2>/dev/null; cp "$tmp/new.json" "$conf/node.json"
    eval "$how" ); } 2>/dev/null
  [[ "$(cat "$aside/token.env" 2>/dev/null)" = "AISATHOME_NODE_TOKEN=$oldtok" && "$(installed_value "$aside/node.json" gateway_url)" = "$oldgw" ]] ||
    fail "on_exit ($how) before linking: the old token and node.json are not back"
done
unset -f installed_value set_aside_before_link stop_node restore_unlinked on_exit aside_dir install_until systemctl
park_token=0

# No command runs inside an unquoted here-document by accident: a `…` in a unit's comment ran
# "aisathome-node link" as root during every install (2026-11-23: the link waited 10 minutes and its output
# went into the unit file). The one $(…) meant to run is listed.
python3 - "$installer" <<'PY' || fail "a command substitution inside an unquoted here-document (above)"
import re, sys
lines = open(sys.argv[1]).read().split("\n")
allowed = ["Start at boot: $(systemctl is-enabled --quiet aisathome-node"]
bad, i = False, 0
while i < len(lines):
    m = re.search(r"<<-?\s*(['\"]?)([A-Za-z_]+)\1", lines[i])
    if m and not lines[i].lstrip().startswith("#"):
        quoted, tag, start = bool(m.group(1)), m.group(2), i
        i += 1
        while i < len(lines) and lines[i].strip() != tag:
            if not quoted and ("`" in lines[i] or ("$(" in lines[i] and not any(a in lines[i] for a in allowed))):
                print(f"install.sh:{i + 1}: {lines[i].strip()}", file=sys.stderr)
                bad = True
            i += 1
    i += 1
sys.exit(1 if bad else 0)
PY

grep -q "^LockFile = \"node.lock\"\|LockFile = \"node.lock\"" "$(dirname "$installer")/../../nodeconf/nodeconf.go" || fail "the installer's lock file is not the Go writers' (nodeconf.LockFile)"
grep -q '^trap on_exit EXIT$' "$installer" || fail "no EXIT trap on_exit"
[[ $(grep -c '^ *trap .* EXIT' "$installer") -eq 1 ]] || fail "another EXIT trap would replace on_exit"
! grep -q 'set_aside_token' "$installer" || fail "the old after-the-fact set_aside_token is still called"

# Linking in the plan: a dry run says how the install ends; --link with --keep-token is refused; the node's
# unit stays off without a token (ConditionFileNotEmpty) instead of failing every few seconds.
run -- --dry-run "${nb[@]}"
ok "dry run, account"; has "dry run, account" 'account: at a terminal the install asks "Link this node to your account? [Y/n]"'
run -- --dry-run "${nb[@]}" --token-stdin
ok "dry run, --token-stdin"; has "dry run, --token-stdin" "account: the node token from stdin (--token-stdin)"
for other in --link --keep-token --anonymous; do
  run -- --dry-run --token-stdin "$other"
  usage_err "--token-stdin with $other"; has "--token-stdin with $other" "use --token-stdin alone"
done
run -- --dry-run "${nb[@]}" --anonymous --gateway-url ws://gw.example.org/v1/node/connect
usage_err "dry run, a ws:// gateway on another machine"; has "dry run, a ws:// gateway on another machine" "ws:// only to this machine"
run -- --dry-run "${nb[@]}" --anonymous --gateway-url ws://127.0.0.1:8080/v1/node/connect
ok "dry run, a ws:// gateway on this machine"
run -- --dry-run "${nb[@]}" --link
ok "dry run, --link"; has "dry run, --link" "account: the install ends with linking this node to your account in the browser"
run -- --dry-run "${nb[@]}" --keep-token
lacks "dry run, --keep-token" "account:"
run -- --dry-run --link --keep-token
usage_err "--link with --keep-token"; has "--link with --keep-token" "use --link or --keep-token, not both"
grep -q '^ConditionFileNotEmpty=/etc/aisathome-node/token.env$' "$installer" || fail "the node unit has no ConditionFileNotEmpty on token.env"
grep -q 'aisathome-node link -config "$conf/node.json" -token-env "$conf/token.env" -no-start' "$installer" || fail "link_node does not run aisathome-node link on the installed files"

# Without an account (--anonymous): the plan says so with the three lines (science only, no credit, 18+ and
# the terms); it goes alone; it registers after the speed test, on the installed files.
run -- --dry-run "${nb[@]}" --anonymous
ok "dry run, --anonymous"; has "dry run, --anonymous" "account: none; the install ends with registering this node without an account"
for want in "does science work only, never people's chats, and earns no credit" "You must be 18 or older" "https://aisathome.org/about/terms/"; do
  has "dry run, --anonymous" "$want"
done
for other in --link --keep-token; do
  run -- --dry-run --anonymous "$other"
  usage_err "--anonymous with $other"; has "--anonymous with $other" "use --anonymous alone"
done
grep -q 'aisathome-node register -accept-terms -config "$conf/node.json" -token-env "$conf/token.env" -no-start' "$installer" || fail "register_node does not run aisathome-node register on the installed files"
[[ "$(grep -n '^speed_check$' "$installer" | cut -d: -f1)" -lt "$(grep -n 'register_node; then' "$installer" | cut -d: -f1)" ]] || fail "the node registers before the speed test"

# install_libs on its own: a bundle unpacked under umask 077 (owner-only files) must still give
# libraries the aisathome service user can read, and keep the version symlinks.
eval "$(sed -n '/^install_libs() {/,/^}/p' "$installer")"
mkdir -p "$tmp/libsrc/lib" "$tmp/libdst"
(umask 077; : > "$tmp/libsrc/lib/libllama.so.0.5.0"; : > "$tmp/libsrc/lib/libllama-server-impl.so"
 chmod 0700 "$tmp/libsrc/lib/libllama.so.0.5.0"; ln -s libllama.so.0.5.0 "$tmp/libsrc/lib/libllama.so.0")
install_libs "$tmp/libsrc" "$tmp/libdst"
for f in libllama.so.0.5.0 libllama-server-impl.so; do
  [[ "$(stat -c %A "$tmp/libdst/$f" 2>/dev/null)" =~ ^-r..r..r.. ]] || fail "install_libs: $f is $(stat -c %A "$tmp/libdst/$f" 2>/dev/null), want readable by all"
done
[[ -L "$tmp/libdst/libllama.so.0" ]] || fail "install_libs: the libllama.so.0 symlink was not kept"
# An update to a build whose libraries have another version (b12774: .so.1) removes llama.cpp's old
# ones and keeps everything else in the folder (the CUDA runtime, for one).
mkdir -p "$tmp/libsrc2/lib"; : > "$tmp/libsrc2/lib/libllama.so.1.1.0"; ln -s libllama.so.1.1.0 "$tmp/libsrc2/lib/libllama.so.1"
: > "$tmp/libsrc2/lib/libggml-cuda.so.1.1.1"; : > "$tmp/libsrc2/lib/libllama-server-impl.so"
: > "$tmp/libdst/libggml-cuda.so.0.29.0"; : > "$tmp/libdst/libmtmd.so.0.9.0"; : > "$tmp/libdst/libcublas.so.12"
install_libs "$tmp/libsrc2" "$tmp/libdst"
for f in libllama.so.0.5.0 libllama.so.0 libggml-cuda.so.0.29.0 libmtmd.so.0.9.0; do
  [[ ! -e "$tmp/libdst/$f" && ! -L "$tmp/libdst/$f" ]] || fail "install_libs: the earlier build's $f was kept"
done
for f in libllama.so.1.1.0 libllama.so.1 libggml-cuda.so.1.1.1 libllama-server-impl.so libcublas.so.12; do
  [[ -e "$tmp/libdst/$f" ]] || fail "install_libs: $f is missing after the update"
done
unset -f install_libs

# The device rules against /proc/devices as two drivers list it. systemd allows, for each
# DeviceAllow=char-<pattern>, the majors whose name under "Character devices:" matches the
# glob <pattern>, and skips a pattern that matches nothing (src/core/bpf-devices.c, systemd
# v249 and main). majors <unit text> <proc devices file>: the majors the unit allows.
majors() {
  local pat line maj name in
  while read -r pat; do
    in=0
    while IFS= read -r line; do
      if [[ "$line" = "Character devices:" ]]; then in=1; continue; fi
      if [[ -z "$line" ]]; then in=0; continue; fi
      [[ $in = 1 ]] || continue
      read -r maj name <<<"$line"
      # a glob, like systemd's fnmatch
      # shellcheck disable=SC2053 # $pat is the glob
      if [[ "$name" == $pat ]]; then echo "$maj"; fi
    done < "$2"
  done < <(sed -n 's/^DeviceAllow=char-\([^ ]*\) .*/\1/p' <<<"$1") | sort -un | paste -sd' ' -
}
# Driver 530 (RTX 4090 desktop) and 575.51.03 (RTX 3090 VM), both read on 2026-10-18.
printf 'Character devices:\n  1 mem\n195 nvidia-frontend\n234 nvidia-caps\n509 nvidia-uvm\n510 nvidia-nvswitch\n511 nvidia-nvlink\n\nBlock devices:\n195 nvidia\n259 blkext\n' > "$tmp/devices-530"
printf 'Character devices:\n  1 mem\n195 nvidia\n195 nvidia-modeset\n195 nvidiactl\n236 nvidia-uvm\n239 nvidia-caps\n\nBlock devices:\n259 blkext\n' > "$tmp/devices-575"
for drv in "530 509" "575 236"; do
  read -r v uvm <<<"$drv"
  got="$(majors "$llama" "$tmp/devices-$v")"
  [[ " $got " == *" 195 "* && " $got " == *" $uvm "* ]] || fail "llama unit, driver $v: allows majors '$got', want 195 (GPU) and $uvm (nvidia-uvm)"
  got="$(majors "$dropin" "$tmp/devices-$v")"
  [[ " $got " == *" 195 "* ]] || fail "UI drop-in, driver $v: allows majors '$got', want 195 (GPU, for nvidia-smi)"
done

# engine_on_gpu on its own (fake journalctl and systemctl): llama-server on the CPU stops
# the install, and the engine is stopped and left disabled rather than running on the CPU.
eval "$(sed -n '/^engine_on_gpu() {/,/^}/p;/^after_failed_check() {/,/^}/p' "$installer")"
opt="$tmp/opt"; mkdir -p "$opt"   # after_failed_check's start-at-boot note goes here, not in /opt
die() { echo "$1"; return 1; }
e="$tmp/engine"; mkdir -p "$e"
printf '#!/bin/sh\nprintf "%%s\\n" "$FAKE_JOURNAL"\nseq "${FAKE_JOURNAL_REPEAT:-0}" | sed "s/^/restarting, line /"\n' > "$e/journalctl"
printf '#!/bin/sh\necho "systemctl $*" >> "%s/systemctl.log"\n' "$e" > "$e/systemctl"
chmod +x "$e/journalctl" "$e/systemctl"
check_engine() {
  : > "$e/systemctl.log"
  out="$(export PATH="$e:$PATH" FAKE_JOURNAL="$1"; engine_on_gpu "2026-10-18 17:40:00")"; code=$?
  out+=$'\n'"$(cat "$e/systemctl.log")"
}
check_engine $'load_backend: loaded CUDA backend\nggml_cuda_init: found 1 CUDA devices:'
ok "engine on the GPU"; lacks "engine on the GPU" "systemctl"
check_engine $'E ggml_cuda_init: failed to initialize CUDA: no CUDA-capable device is detected\nwarning: no usable GPU found, --gpu-layers option will be ignored'
[[ $code -eq 1 ]] || fail "engine on the CPU: exit $code, want 1"
has "engine on the CPU" "ran on the CPU, so the installer stopped it"
has "engine on the CPU" "systemctl disable --now aisathome-node aisathome-llama"
# An update too: the new units would run it on the CPU at every boot.
updating=1 node_on_before=1
check_engine $'warning: no usable GPU found, --gpu-layers option will be ignored'
[[ $code -eq 1 ]] || fail "update, engine on the CPU: exit $code, want 1"
has "update, engine on the CPU" "systemctl disable --now aisathome-node aisathome-llama"
updating=0 node_on_before=0
unset -f engine_on_gpu die check_engine after_failed_check

# engine_fits on its own: llama-server out of GPU memory at start stops the install with the
# tier's advice and leaves the engine disabled (systemd would restart it every 5 s).
eval "$(sed -n '/^engine_fits() {/,/^}/p;/^fit_advice() {/,/^}/p;/^engine_on_gpu() {/,/^}/p;/^after_failed_check() {/,/^}/p' "$installer")"
die() { echo "$1"; return 1; }
: > "$e/systemctl.log"
out="$(export PATH="$e:$PATH" FAKE_JOURNAL=$'llama_kv_cache: CUDA0 KV buffer size = 1440.00 MiB\nggml_backend_cuda_buffer_type_alloc_buffer: allocating 480.00 MiB on device 0: cudaMalloc failed: out of memory'; tier=standard; engine_fits "2026-10-23 10:00:00")"; code=$?
out+=$'\n'"$(cat "$e/systemctl.log")"
[[ $code -eq 1 ]] || fail "engine out of memory: exit $code, want 1"
has "engine out of memory" "ran out of GPU memory while loading the standard tier"; has "engine out of memory" "connect the monitor to the motherboard"
has "engine out of memory" "systemctl disable --now aisathome-node aisathome-llama"
# An update out of GPU memory: both stopped, start at boot left as the node had it.
: > "$e/systemctl.log"
out="$(export PATH="$e:$PATH" FAKE_JOURNAL="cudaMalloc failed: out of memory"; tier=standard updating=1 node_on_before=1; engine_fits "2026-10-23 10:00:00")"; code=$?
out+=$'\n'"$(cat "$e/systemctl.log")"
[[ $code -eq 1 ]] || fail "update, engine out of memory: exit $code, want 1"
has "update, engine out of memory" "so the installer stopped the node (start at boot is unchanged)"
has "update, engine out of memory" "systemctl stop aisathome-node aisathome-llama"; lacks "update, engine out of memory" "disable"
# A long log after the match (systemd restarting the engine for minutes): a "grep -q" would end
# early, journalctl would get SIGPIPE, and under pipefail the check would pass silently
# (2026-10-23, RTX 4080 SUPER VM). FAKE_JOURNAL_REPEAT adds that many lines after the log.
out="$(export PATH="$e:$PATH" FAKE_JOURNAL="cudaMalloc failed: out of memory" FAKE_JOURNAL_REPEAT=50000; tier=standard; engine_fits "2026-10-23 10:00:00")"; code=$?
[[ $code -eq 1 ]] || fail "engine out of memory, long log: exit $code, want 1"
out="$(export PATH="$e:$PATH" FAKE_JOURNAL="warning: no usable GPU found, --gpu-layers option will be ignored" FAKE_JOURNAL_REPEAT=50000; engine_on_gpu "2026-10-23 10:00:00" 2>&1)"; code=$?
[[ $code -eq 1 ]] || fail "engine on the CPU, long log: exit $code, want 1"
: > "$e/systemctl.log"
out="$(export PATH="$e:$PATH" FAKE_JOURNAL="main: model loaded"; tier=big; engine_fits "2026-10-23 10:00:00")"; code=$?
ok "engine not out of memory"; [[ ! -s "$e/systemctl.log" ]] || fail "engine not out of memory: systemctl called"
unset -f engine_fits fit_advice engine_on_gpu die after_failed_check

# The speed test against a fake llama-server: /tokenize, and /completion with llama-server's
# timings. FAKE_TPS sets the decode speed it reports; it records the request it got.
fs="$tmp/fakeserver"; mkdir -p "$fs"
cat > "$fs/server.py" <<'PY'
import json, os, sys
from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path == "/tokenize":
            out = {"tokens": list(range(len(body["content"].split())))}
        else:
            open(os.path.join(sys.argv[2], "req.json"), "w").write(json.dumps({k: v for k, v in body.items() if k != "prompt"} | {"prompt_len": len(body["prompt"])}))
            tps = float(open(os.path.join(sys.argv[2], "tps")).read())
            if tps < 0: self.send_response(500); self.end_headers(); return
            out = {"timings": {"prompt_n": len(body["prompt"]), "prompt_ms": 23456.0, "predicted_per_second": tps}}
        data = json.dumps(out).encode()
        self.send_response(200); self.send_header("Content-Type", "application/json"); self.end_headers(); self.wfile.write(data)
s = HTTPServer(("127.0.0.1", 0), H); open(sys.argv[1], "w").write(str(s.server_port)); s.serve_forever()
PY
echo 30 > "$fs/tps"
python3 "$fs/server.py" "$fs/port" "$fs" & fspid=$!
for _ in $(seq 50); do [[ -s "$fs/port" ]] && break; sleep 0.1; done
eval "$(sed -n '/^speed_probe() {/,/^}/p;/^speed_check() {/,/^}/p;/^after_failed_check() {/,/^}/p' "$installer")"
die() { echo "$1"; return 1; }
speed() {  # speed <tokens/s the fake reports> [min]: runs speed_check, sets out and code (UPD: "updating node_on_before llama_on_before")
  echo "$1" > "$fs/tps"; : > "$e/systemctl.log"
  # die ends the run here, as in the installer (the "return 1" stand-in would run on past a failed probe).
  out="$(die() { echo "$1"; exit 1; }; export PATH="$e:$PATH"; read -r updating node_on_before llama_on_before <<<"${UPD:-0 0 0}"; engine_url="http://127.0.0.1:$(cat "$fs/port")" speed_ctx=32000 min_tps="${2:-12}" \
    gpu_idx=0 gpu_name="NVIDIA GeForce RTX 4060 Ti" speed_check 2>&1)"; code=$?
  out+=$'\n'"$(cat "$e/systemctl.log")"
}
speed 28.9
ok "speed fast enough"; has "speed fast enough" "speed: 28.9 tokens/s after a 32000-token prompt (read in 23 s); the network needs at least 12"
lacks "speed fast enough" "systemctl disable"
python3 -c 'import json,sys; r=json.load(open(sys.argv[1])); sys.exit(0 if r["prompt_len"] == 32000 and r["n_predict"] == 256 and r["ignore_eos"] and r["cache_prompt"] is False else 1)' "$fs/req.json" ||
  fail "speed test request: $(cat "$fs/req.json")"
speed 11.8
[[ $code -eq 1 ]] || fail "speed too slow: exit $code, want 1"
has "speed too slow" "GPU 0 (NVIDIA GeForce RTX 4060 Ti) writes 11.8 tokens/s after a 32000-token prompt; the network needs at least 12"
has "speed too slow" "systemctl disable --now aisathome-node aisathome-llama"
speed 12.0
ok "speed at the floor"
speed 11.8 0
ok "MIN_DECODE_TPS=0 never refuses"
speed -1
[[ $code -eq 1 ]] || fail "speed test error: exit $code, want 1"; has "speed test error" "the speed test failed (HTTPError"
has "speed test error" "systemctl disable --now"
# An update: start at boot is left alone, and each service goes back to how it was before the install.
UPD="1 1 1" speed 11.8
[[ $code -eq 1 ]] || fail "update, speed too slow: exit $code, want 1"; has "update, speed too slow" "the node runs again as before it"
has "update, speed too slow" "systemctl start aisathome-node"; lacks "update, speed too slow" "disable"
UPD="1 0 0" speed 11.8
has "update of a stopped node, speed too slow" "the node is stopped as it was before it"
has "update of a stopped node, speed too slow" "systemctl stop aisathome-node"$'\n'"systemctl stop aisathome-llama"; lacks "update of a stopped node, speed too slow" "disable"
# A speed test that failed (the engine answers /health but not a generation): stopped and disabled on an
# update too, never put back in front of the gateway.
UPD="1 1 1" speed -1
[[ $code -eq 1 ]] || fail "update, speed test error: exit $code, want 1"
has "update, speed test error" "the speed test failed (HTTPError"; has "update, speed test error" "so the installer stopped the node"
has "update, speed test error" "systemctl disable --now aisathome-node aisathome-llama"; lacks "update, speed test error" "systemctl start"
kill "$fspid" 2>/dev/null; wait "$fspid" 2>/dev/null
unset -f speed_probe speed_check speed die after_failed_check

# uninstall.sh in a fake root (fake systemctl and userdel): removes the units, their drop-ins
# (also one made with "systemctl edit"), binaries and config; keeps the model unless --purge.
u="$tmp/uninstall"; mkdir -p "$u/bin"
for c in systemctl userdel; do printf '#!/bin/sh\necho "%s $*" >> "%s/log"\n' "$c" "$u" > "$u/bin/$c"; chmod +x "$u/bin/$c"; done
uninstall() {
  : > "$u/log"
  out="$(env -i PATH="$u/bin:$PATH" AISATHOME_UNINSTALL_ROOT="$u/root" bash "$here/uninstall.sh" "$@" 2>&1)"; code=$?
  out+=$'\n'"$(cat "$u/log")"
}
fake_install() {
  local sd="$u/root/etc/systemd/system"
  mkdir -p "$sd/aisathome-node.service.d" "$sd/aisathome-llama.service.d" "$sd/other.service.d" \
    "$u/root/opt/aisathome-node/bin" "$u/root/etc/aisathome-node" "$u/root/var/lib/aisathome-node/models" \
    "$u/root/usr/local/bin" "$u/root/usr/local/libexec" "$u/root/usr/local/sbin" "$u/root/var/lib/aisathome-node-updater"
  : > "$u/root/var/lib/aisathome-node-updater/state.json"
  for f in aisathome-node-updater.service aisathome-node.service aisathome-llama.service aisathome-gpu-init.service aisathome-node-sleep.service \
           aisathome-node-watchdog.service aisathome-node-watchdog.timer aisathome-node-restart.path \
           aisathome-node-restart.service aisathome-node-control.path aisathome-node-control.service aisathome-node.service.d/local-ui.conf \
           aisathome-llama.service.d/override.conf other.service.d/keep.conf; do : > "$sd/$f"; done
  : > "$u/root/usr/local/bin/aisathome-node"; : > "$u/root/var/lib/aisathome-node/models/model.gguf"
  : > "$u/root/usr/local/libexec/aisathome-node-control"
  install -m 0755 "$here/uninstall.sh" "$u/root/usr/local/sbin/aisathome-node-uninstall"
}
fake_install
uninstall
ok "uninstall"; has "uninstall" "kept /var/lib/aisathome-node"; lacks "uninstall" "userdel"
has "uninstall" "systemctl disable --now aisathome-node-watchdog.timer aisathome-node aisathome-llama"
has "uninstall" "systemctl disable --now aisathome-node-updater.service"
[[ ! -e "$u/root/var/lib/aisathome-node-updater" ]] || fail "uninstall: left the updater's folder"
left="$(cd "$u/root" && find etc opt usr -name '*aisathome*')"
[[ -z "$left" ]] || fail "uninstall: left behind: $left"
[[ -e "$u/root/etc/systemd/system/other.service.d/keep.conf" ]] || fail "uninstall: removed another unit's drop-in"
[[ -e "$u/root/var/lib/aisathome-node/models/model.gguf" ]] || fail "uninstall: removed the model without --purge"
# The permanent copy (what `sudo aisathome-node-uninstall` and the local UI run) does the same and removes
# itself last.
fake_install
: > "$u/log"
out="$(env -i PATH="$u/bin:$PATH" AISATHOME_UNINSTALL_ROOT="$u/root" bash "$u/root/usr/local/sbin/aisathome-node-uninstall" 2>&1)"; code=$?
ok "the permanent uninstaller"; has "the permanent uninstaller" "kept /var/lib/aisathome-node"
[[ ! -e "$u/root/usr/local/sbin/aisathome-node-uninstall" ]] || fail "the permanent uninstaller did not remove itself"
[[ -z "$(cd "$u/root" && find etc opt usr -name '*aisathome*')" ]] || fail "the permanent uninstaller left: $(cd "$u/root" && find etc opt usr -name '*aisathome*')"
fake_install
uninstall --purge
ok "uninstall --purge"; has "uninstall --purge" "userdel aisathome"; has "uninstall --purge" "userdel aisathome-llama"
[[ ! -e "$u/root/var/lib/aisathome-node" ]] || fail "uninstall --purge: kept /var/lib/aisathome-node"
[[ -z "$(cd "$u/root" && find etc opt usr -name '*aisathome*')" ]] || fail "uninstall --purge: left files behind"

# --download-only: a fake model served over file://, checked against its SHA-256.
mkdir -p "$tmp/hf" "$tmp/dl1" "$tmp/dl2" "$tmp/dl3" "$tmp/dl4"
head -c 300000 /dev/urandom > "$tmp/hf/test-model.gguf"
msha="$(sha256sum "$tmp/hf/test-model.gguf" | cut -d' ' -f1)"
m=(MODEL_URL="file://$tmp/hf/test-model.gguf" MODEL_SHA256="$msha" MODEL_SIZE=300000)
run "${m[@]}" -- --download-only "$tmp/dl1" --speculation off
ok "download"; has "download" "(verified)"; has "download" "Install with --model $tmp/dl1/test-model.gguf"
# Progress without a terminal: plain lines, the last one at 100%, no carriage returns.
has "download" "test-model.gguf: 0.0 of 0.0 GB (100%)"; [[ "$out" != *$'\r'* ]] || fail "download: a carriage return in piped output"
cmp -s "$tmp/hf/test-model.gguf" "$tmp/dl1/test-model.gguf" || fail "download: file differs"
# A slower download: a line at each further 10% when piped; at a terminal one line updated in place.
mkdir -p "$tmp/dl7" "$tmp/dl8"
run "${m[@]}" FAKE_CURL_SLOW=1 -- --download-only "$tmp/dl7" --speculation off
ok "slow download"; has "slow download" "test-model.gguf: 0.0 of 0.0 GB (25%)"; has "slow download" "(50%)"; has "slow download" "(100%)"
[[ $(grep -c '^test-model.gguf: ' <<<"$out") -le 11 ]] || fail "slow download: too many progress lines"
if command -v script >/dev/null; then
  printf -v cmd '%q ' env -i PATH="$PATH" FAKE_CURL_SLOW=1 "${m[@]}" bash "$installer" --download-only "$tmp/dl8" --speculation off
  out="$(script -qefc "$cmd" /dev/null </dev/null 2>&1)"; code=$?
  ok "slow download at a terminal"; has "slow download at a terminal" $'\rtest-model.gguf: 0.0 of 0.0 GB ('
  has "slow download at a terminal" "(100%)"; has "slow download at a terminal" " MB/s"
fi
# The installer stopped during a download (TERM; Ctrl+C the same): the download stops with it.
mkdir -p "$tmp/dl9"
(env -i PATH="$PATH" FAKE_CURL_SLOW=1 "${m[@]}" bash "$installer" --download-only "$tmp/dl9" --speculation off >/dev/null 2>&1 & echo $! > "$tmp/dl9.pid"; wait) &
sleep 1.6; kill -TERM "$(cat "$tmp/dl9.pid")"; sleep 4
[[ "$(stat -c %s "$tmp/dl9/test-model.gguf.part" 2>/dev/null || echo 0)" -lt 300000 && ! -e "$tmp/dl9/test-model.gguf" ]] ||
  { out="$(ls -l "$tmp/dl9")"; fail "a stopped install's download went on"; }
# A complete file is checked, not downloaded again (the URL now points nowhere).
run MODEL_URL="file://$tmp/gone/test-model.gguf" MODEL_SHA256="$msha" MODEL_SIZE=300000 -- --download-only "$tmp/dl1" --speculation off
ok "existing model"; has "existing model" "checking the existing"; lacks "existing model" "downloading"
# Resume: an interrupted download continues from the .part file.
head -c 120000 "$tmp/hf/test-model.gguf" > "$tmp/dl2/test-model.gguf.part"
run "${m[@]}" -- --download-only "$tmp/dl2" --speculation off
ok "resume"; has "resume" "resuming at 0.0 of 0.0 GB"; has "resume" "(verified)"
cmp -s "$tmp/hf/test-model.gguf" "$tmp/dl2/test-model.gguf" || fail "resume: file differs"
[[ ! -e "$tmp/dl2/test-model.gguf.part" ]] || fail "resume: .part left behind"
# Verification failure: wrong hash, and a corrupt .part (resumed into a bad file). Both
# delete the download, so the next run starts clean.
run MODEL_URL="file://$tmp/hf/test-model.gguf" MODEL_SHA256="$(printf '0%.0s' {1..64})" MODEL_SIZE=300000 -- --download-only "$tmp/dl3" --speculation off
[[ $code -eq 1 ]] || fail "bad checksum: exit $code, want 1"; has "bad checksum" "model checksum mismatch: got $msha"
[[ -z "$(ls -A "$tmp/dl3")" ]] || fail "bad checksum: files left behind: $(ls "$tmp/dl3")"
head -c 120000 /dev/zero > "$tmp/dl4/test-model.gguf.part"
run "${m[@]}" -- --download-only "$tmp/dl4" --speculation off
[[ $code -eq 1 ]] || fail "corrupt part: exit $code, want 1"; has "corrupt part" "model checksum mismatch"
[[ -z "$(ls -A "$tmp/dl4")" ]] || fail "corrupt part: files left behind: $(ls "$tmp/dl4")"
run "${m[@]}" -- --download-only "$tmp/dl4" --speculation off
ok "after corrupt part"; has "after corrupt part" "(verified)"
# A complete file with the wrong content is replaced.
head -c 300000 /dev/zero > "$tmp/dl4/test-model.gguf"
run "${m[@]}" -- --download-only "$tmp/dl4" --speculation off
ok "wrong existing model"; has "wrong existing model" "is not the pinned model"
cmp -s "$tmp/hf/test-model.gguf" "$tmp/dl4/test-model.gguf" || fail "wrong existing model: not replaced"
run MODEL_URL="file://$tmp/hf/gone.gguf" MODEL_SHA256="$msha" MODEL_SIZE=300000 -- --download-only "$tmp/dl3" --speculation off
[[ $code -eq 1 ]] || fail "missing download: exit $code, want 1"; has "missing download" "model download failed"
run "${m[@]}" FAKE_DF_KB=1000 -- --download-only "$tmp/dl3" --speculation off
[[ $code -eq 1 ]] || fail "download, no disk space: exit $code, want 1"; has "download, no disk space" "not enough disk space on $tmp/dl3"
run "${m[@]}" -- --download-only "$tmp/nonexistent"
usage_err "--download-only without a directory"
# On the big tier the draft model for the default speculation (mtp) comes along; --speculation off leaves it.
head -c 50000 /dev/urandom > "$tmp/hf/draft.gguf"
dm=(DRAFT_URL="file://$tmp/hf/draft.gguf" DRAFT_SHA256="$(sha256sum "$tmp/hf/draft.gguf" | cut -d' ' -f1)" DRAFT_SIZE=50000)
mkdir -p "$tmp/dl5" "$tmp/dl6"
run "${m[@]}" "${dm[@]}" -- --download-only "$tmp/dl5"
ok "download, the default draft"; cmp -s "$tmp/hf/draft.gguf" "$tmp/dl5/draft.gguf" || fail "download, the default draft: not downloaded"
run "${m[@]}" "${dm[@]}" FAKE_MEM="$(card 16303 15841)" -- --download-only "$tmp/dl6"
ok "download, standard tier"; [[ ! -e "$tmp/dl6/draft.gguf" ]] || fail "download, standard tier: a draft model was downloaded"
run "${m[@]}" "${dm[@]}" -- --download-only "$tmp/dl6" --speculation none
ok "download, --speculation none"; [[ ! -e "$tmp/dl6/draft.gguf" ]] || fail "download, --speculation none: a draft model was downloaded"
run DRAFT_URL=file:///x.gguf -- --dry-run
usage_err "DRAFT_URL alone"
# --download-only picks the tier's file: --tier, else this machine's card. (No real download:
# too little disk space stops it after the choice.)
run FAKE_DF_KB=1000 -- --download-only "$tmp/dl3" --tier standard
[[ $code -eq 1 ]] || fail "download --tier standard: exit $code, want 1"
has "download --tier standard" "model: the standard tier's Qwen3.8-27B-UD-Q3_K_XL.gguf"; has "download --tier standard" "need 17.4 GB"
lacks "download --tier standard" "GPU 0:"
run FAKE_DF_KB=1000 -- --download-only "$tmp/dl3" --tier big
has "download --tier big" "model: the big tier's Qwen3.8-27B-UD-IQ4_XS.gguf"
run FAKE_DF_KB=1000 FAKE_MEM="$(card 16303 15841)" -- --download-only "$tmp/dl3"
has "download, 16 GB card" "the standard tier (UD-Q3_K_XL, 80k context)"; has "download, 16 GB card" "model: the standard tier's Qwen3.8-27B-UD-Q3_K_XL.gguf"
run FAKE_DF_KB=1000 FAKE_MEM="$(card 16303 1000)" -- --download-only "$tmp/dl3"
has "download, busy 16 GB card" "model: the standard tier's"  # free memory matters at install, not for the download
# Without a card and without --tier there is nothing to choose by.
ns="$tmp/nosmi"; mkdir "$ns"
for c in bash dirname env python3 hostname; do ln -s "$(command -v "$c")" "$ns/$c"; done
out="$(env -i PATH="$ns" bash "$installer" --download-only "$tmp/dl3" 2>&1)"; code=$?
usage_err "download without a card"; has "download without a card" "add --tier standard (16 GB cards) or --tier big (24 GB and more)"
run -- --dry-run --tier standard
usage_err "--tier without --download-only"; has "--tier without --download-only" "--tier is for --download-only"
run -- --download-only "$tmp/dl3" --tier huge
usage_err "--tier huge"; has "--tier huge" "--tier must be standard"

# The prebuilt bundle: install.sh next to bin/llama-server, lib/ and BUILD-INFO (fakes).
b="$tmp/bundle"
mkdir -p "$b/bin" "$b/lib"
cp "$installer" "$b/install.sh"
printf '#!/bin/sh\necho fake llama-server\n' > "$b/bin/llama-server"
cp "$tmp/aisathome-node" "$b/bin/aisathome-node"
chmod +x "$b/bin/"*
: > "$b/lib/libggml-cuda.so"
cat > "$b/BUILD-INFO" <<'INFO'
llama_cpp_tag=b12342
llama_cpp_commit=0fb8f157702702f33f4e018de8701b2569a1bc28
cuda_version=12.8
cuda_archs=86-real;89-real;120a-real
compute_caps=8.6 8.9 12.0
min_driver=525.60.13
min_driver_cc12=570.26
INFO
repo_installer="$installer" installer="$b/install.sh"
if [[ "$(uname -m)" = x86_64 ]] && grep -qw avx2 /proc/cpuinfo; then
  run -- --dry-run --node-id test-node
  ok "bundle"; has "bundle" "llama-server: prebuilt, llama.cpp b12342 (0fb8f1577027), CUDA 12.8"
  has "bundle" "GPU 0: NVIDIA GeForce RTX 3090, driver 535.183.01, compute capability 8.6: supported"
  has "bundle" "model: https://huggingface.co/unsloth/"; has "bundle" '"node_id": "test-node"'
  has "bundle" "-np 1 --kv-unified-per-slot 196608 "
  # gpu "lines" expect: ok or the error text.
  check_gpus() {
    run FAKE_GPUS="$1" -- --dry-run --node-id t
    if [[ "$2" = ok ]]; then ok "GPUs '$1'"; else [[ $code -eq 1 ]] || fail "GPUs '$1': exit $code, want 1"; has "GPUs '$1'" "$2"; fi
  }
  check_gpus "0, NVIDIA GeForce RTX 3090, 525.60.13, 8.6" ok
  check_gpus "0, NVIDIA GeForce RTX 3090, 520.61.05, 8.6" "NVIDIA driver 520.61.05 is too old for the prebuilt llama-server (CUDA 12.8): it needs 525.60.13 or newer"
  check_gpus "0, NVIDIA GeForce RTX 3090, 470.256.02, 8.6" "is too old"
  check_gpus "0, NVIDIA GeForce RTX 4090, 580.95.05, 8.9" ok
  check_gpus "0, NVIDIA GeForce RTX 5090, 570.26, 12.0" ok
  check_gpus "0, NVIDIA GeForce RTX 5090, 565.57.01, 12.0" "needs NVIDIA driver 570.26 or newer; this machine has 565.57.01"
  # A card of the release's other bundle is told which one; a card of neither, to build its own.
  check_gpus "0, NVIDIA GeForce RTX 2080 Ti, 550.54.15, 7.5" "has compute capability 7.5; the prebuilt llama-server supports 8.6 8.9 12.0 (RTX 30, RTX 40, RTX 50). The release has a bundle for this card: download aisathome-node-bundle-linux-amd64-cuda-old.tar.xz and run its install.sh in place of this one"
  check_gpus "0, NVIDIA GeForce GTX 1080, 550.54.15, 6.1" "supports 8.6 8.9 12.0 (RTX 30, RTX 40, RTX 50). Build llama.cpp for this GPU and use --llama-build."
  # The other bundle is named only when it has code for every card of the machine.
  check_gpus "0, NVIDIA TITAN RTX, 550.54.15, 7.5\n1, Quadro RTX 8000, 550.54.15, 7.5" "download aisathome-node-bundle-linux-amd64-cuda-old.tar.xz"
  check_gpus "0, NVIDIA TITAN RTX, 550.54.15, 7.5\n1, NVIDIA GeForce GTX 1080, 550.54.15, 6.1" "GPU 0 (NVIDIA TITAN RTX) has compute capability 7.5"
  has "an older card and one of neither bundle" "No bundle of the release has code for all of this machine's cards."; lacks "an older card and one of neither bundle" "cuda-old"
  check_gpus "0, NVIDIA H100 80GB HBM3, 550.54.15, 9.0" "compute capability 9.0"
  # A machine with a card the bundle supports and one it does not is refused as a whole, whichever comes
  # first and whether or not the other bundle has code for the second: no bundle is offered.
  check_gpus "0, NVIDIA GeForce RTX 3090, 550.54.15, 8.6\n1, NVIDIA GeForce GTX 1080, 550.54.15, 6.1" "GPU 1 (NVIDIA GeForce GTX 1080) has compute capability 6.1"
  has "mixed" "This machine also has a card it supports (GPU 0), and the installer does not set up a node on a machine with both kinds. Build llama.cpp for these GPUs and use --llama-build."
  check_gpus "0, NVIDIA TITAN RTX, 550.54.15, 7.5\n1, NVIDIA GeForce RTX 3090, 550.54.15, 8.6" "GPU 0 (NVIDIA TITAN RTX) has compute capability 7.5"
  has "mixed, the older card first" "This machine also has a card it supports (GPU 1)"; lacks "mixed, the older card first" "cuda-old"
  check_gpus "" "nvidia-smi lists no GPU"
  check_gpus "Field \"compute_cap\" is not a valid field to query." "cannot read nvidia-smi's output"
  run FAKE_SMI_FAIL=1 -- --dry-run --node-id t
  [[ $code -eq 1 ]] || fail "broken driver: exit $code, want 1"; has "broken driver" "nvidia-smi failed"
  run FAKE_DF_KB=1000 -- --dry-run --node-id t
  [[ $code -eq 1 ]] || fail "bundle, no disk space: exit $code, want 1"; has "bundle, no disk space" "not enough disk space"
  # An explicit --llama-build skips the bundle's checks (the manual path is unchanged).
  # (A GPU the bundle was not built for; the tier still needs nvidia-smi.)
  run FAKE_GPUS="0, NVIDIA GeForce RTX 2080 Ti, 550.54.15, 7.5" -- --dry-run --node-id t --llama-build "$b"
  ok "bundle dir as --llama-build"; lacks "bundle dir as --llama-build" "prebuilt"
  # The message names the cards of the bundle's own compute capabilities: a bundle built for the older
  # generations takes those and says so to the others.
  sed -i 's/^cuda_archs=.*/cuda_archs=70-real;75-real;80-real/; s/^compute_caps=.*/compute_caps=7.0 7.5 8.0/' "$b/BUILD-INFO"
  check_gpus "0, Tesla V100-SXM2-32GB, 535.183.01, 7.0" ok
  check_gpus "0, NVIDIA TITAN RTX, 550.54.15, 7.5" ok
  check_gpus "0, NVIDIA A100-SXM4-40GB, 550.54.15, 8.0" ok
  check_gpus "0, NVIDIA GeForce RTX 3090, 550.54.15, 8.6" "has compute capability 8.6; the prebuilt llama-server supports 7.0 7.5 8.0 (Tesla V100, TITAN V; RTX 20, TITAN RTX, Quadro RTX, T4; A100). The release has a bundle for this card: download aisathome-node-bundle-linux-amd64.tar.xz and"
  check_gpus "0, NVIDIA TITAN RTX, 550.54.15, 7.5\n1, NVIDIA GeForce RTX 3090, 550.54.15, 8.6" "GPU 1 (NVIDIA GeForce RTX 3090) has compute capability 8.6"
  has "mixed, the older bundle" "This machine also has a card it supports (GPU 0)"
  check_gpus "0, NVIDIA GeForce GTX 1080, 550.54.15, 6.1" "has compute capability 6.1; the prebuilt llama-server supports 7.0 7.5 8.0"
  has "the older bundle, a card of neither" "Build llama.cpp for this GPU and use --llama-build."
  sed -i 's/^compute_caps=.*/compute_caps=9.0/' "$b/BUILD-INFO"
  check_gpus "0, NVIDIA GeForce RTX 3090, 550.54.15, 8.6" "the prebuilt llama-server supports 9.0. The release has"
  sed -i 's/^compute_caps=.*/compute_caps=8.6 8.9 12.0/' "$b/BUILD-INFO"
  sed -i '/^min_driver=/d' "$b/BUILD-INFO"
  run -- --dry-run --node-id t
  [[ $code -eq 1 ]] || fail "broken BUILD-INFO: exit $code, want 1"; has "broken BUILD-INFO" "BUILD-INFO is incomplete"
else
  echo "skipping bundle tests: not x86_64 with AVX2"
fi
installer="$repo_installer"

# The suspend hook (aisathome-node-sleep), taken from install.sh and run with sh against fake
# cgroups, a fake systemctl and real processes: before suspend it must return only once no
# node process is left (SIGKILL after a while, give up after a bound).
s="$tmp/sleep"; mkdir -p "$s/bin" "$s/run"
sed -n "/^cat > \/usr\/local\/libexec\/aisathome-node-sleep <<'SL'\$/,/^SL\$/p" "$installer" | sed '1d;$d' > "$s/hook"
grep -q '^#!/bin/sh' "$s/hook" || fail "sleep hook: not found in install.sh"
procs="$s/sys/fs/cgroup/system.slice/aisathome-llama.service/cgroup.procs"
mkdir -p "${procs%/*}"
# systemctl: logs its arguments; is-active prints FAKE_LLAMA's and FAKE_NODE's state (active
# by default) and succeeds only for active, as systemd's does; list-jobs prints FAKE_JOBS; stop
# sends SIGTERM to the PIDs in the fake cgroup, as systemd would. kill does nothing, so the
# hook's own kill is tested.
cat > "$s/bin/systemctl" <<'FAKE'
#!/bin/sh
echo "systemctl $*" >> "$AISATHOME_SLEEP_ROOT/systemctl.log"
case "$1" in
  is-active)
    for u; do :; done  # the unit, after any option
    case "$u" in aisathome-llama*) st="${FAKE_LLAMA:-active}" ;; *) st="${FAKE_NODE:-active}" ;; esac
    echo "$st"; [ "$st" = active ]; exit ;;
  list-jobs) [ -z "${FAKE_JOBS:-}" ] || printf '%s\n' "$FAKE_JOBS" ;;
  stop) for p in $(cat "$AISATHOME_SLEEP_ROOT"/sys/fs/cgroup/system.slice/*/cgroup.procs); do kill -TERM "$p" 2>/dev/null; done ;;
esac
exit 0
FAKE
# nvidia-smi that hangs: the hook must not depend on it (a stuck driver hangs it too).
printf '#!/bin/sh\nsleep 1000\n' > "$s/bin/nvidia-smi"
chmod +x "$s/bin/"*
# spawn <script>: starts a detached bash process (reaped by init, as systemd reaps a
# service's processes) and prints its PID.
spawned=()
spawn() { ( bash -c "$1" </dev/null >/dev/null 2>&1 & echo $! ); }
alive() { [[ -d "/proc/$1" ]]; }
# hook <pre|post> [VAR=value...]: runs the hook; sets out, code and secs (elapsed seconds).
hook() {
  local arg="$1" t0; shift
  : > "$s/systemctl.log"; t0="$(date +%s)"
  out="$(env -i PATH="$s/bin:$PATH" AISATHOME_SLEEP_ROOT="$s" "$@" sh "$s/hook" "$arg" 2>&1)"; code=$?
  secs=$(( $(date +%s) - t0 ))
  out+=$'\n'"$(cat "$s/systemctl.log")"
}
# A process that needs 2 s to exit after SIGTERM (like llama-server freeing GPU memory),
# and one that exits at once.
slow="$(spawn 'trap "sleep 2; exit 0" TERM; while :; do sleep 0.1; done')"
quick="$(spawn 'exec sleep 1000')"
spawned+=("$slow" "$quick")
sleep 0.3
printf '%s\n%s\n' "$slow" "$quick" > "$procs"
hook pre
ok "sleep pre"; has "sleep pre" "systemctl stop --no-block aisathome-node.service aisathome-llama.service"
alive "$slow" && fail "sleep pre: returned while a node process (slow to exit) still ran"
alive "$quick" && fail "sleep pre: returned while a node process still ran"
[[ $secs -ge 1 ]] || fail "sleep pre: returned after $secs s, before the slow process could exit"
lacks "sleep pre" "SIGKILL"; lacks "sleep pre" "systemctl kill"
[[ -e "$s/run/aisathome-node-was-running" ]] || fail "sleep pre: running node not marked for resume"
# Resume restarts what the hook stopped, once.
hook post
ok "sleep post"; has "sleep post" "systemctl start aisathome-llama aisathome-node"
[[ ! -e "$s/run/aisathome-node-was-running" ]] || fail "sleep post: mark left behind"
hook post
lacks "sleep post, nothing stopped" "systemctl start"
# A node stopped by hand stays stopped after resume; the hook still stops and checks.
: > "$procs"
hook pre FAKE_LLAMA=inactive FAKE_NODE=inactive
ok "sleep pre, node stopped"; has "sleep pre, node stopped" "systemctl stop --no-block"
[[ $secs -le 2 ]] || fail "sleep pre, node stopped: took $secs s"
[[ ! -e "$s/run/aisathome-node-was-running" ]] || fail "sleep pre, node stopped: marked for resume"
hook post
lacks "sleep post, node stopped by hand" "systemctl start"
# sleep_cycle <name> <VAR=value...>: pre with the units in that state, then post; sets
# restarted to 1 if post started the node again, else 0.
sleep_cycle() {
  local name="$1"; shift
  rm -f "$s/run/aisathome-node-was-running"
  hook pre "$@"; ok "sleep pre, $name"
  hook post; ok "sleep post, $name"
  restarted=0; [[ "$out" == *"systemctl start aisathome-llama aisathome-node"* ]] && restarted=1
  [[ ! -e "$s/run/aisathome-node-was-running" ]] || fail "sleep post, $name: mark left behind"
}
# Up, or on its way up: resume starts it again. llama-server starting (2026-11-29: a suspend
# 50 s after a resume, while it started, left the node down after the next resume), restarting
# after a crash, the agent alone up, a restart still stopping llama-server, or a start of the
# agent waiting for llama-server.
for c in "llama starting|FAKE_LLAMA=activating FAKE_NODE=inactive" \
         "llama reloading|FAKE_LLAMA=reloading FAKE_NODE=inactive" \
         "agent alone up|FAKE_LLAMA=failed FAKE_NODE=active" \
         "agent starting|FAKE_LLAMA=inactive FAKE_NODE=activating" \
         "restart in progress|FAKE_LLAMA=deactivating FAKE_NODE=inactive|FAKE_JOBS=7 aisathome-llama.service restart running" \
         "start queued|FAKE_LLAMA=inactive FAKE_NODE=inactive|FAKE_JOBS=8 aisathome-node.service start waiting"; do
  IFS='|' read -r name states job <<<"$c"
  # shellcheck disable=SC2086 # $states is a list of VAR=value words
  sleep_cycle "$name" $states ${job:+"$job"}
  [[ $restarted -eq 1 ]] || fail "sleep, $name: node not started again after resume"
done
# Stopped by hand: inactive or failed, or still stopping with no job to start it again.
for c in "failed|FAKE_LLAMA=failed FAKE_NODE=inactive" \
         "stop by hand in progress|FAKE_LLAMA=deactivating FAKE_NODE=deactivating|FAKE_JOBS=9 aisathome-llama.service stop running" \
         "stopped, unknown job|FAKE_LLAMA=inactive FAKE_NODE=inactive|FAKE_JOBS=No jobs running."; do
  IFS='|' read -r name states job <<<"$c"
  # shellcheck disable=SC2086 # $states is a list of VAR=value words
  sleep_cycle "$name" $states ${job:+"$job"}
  [[ $restarted -eq 0 ]] || fail "sleep, $name: node stopped by hand started after resume"
done
# Two pre's before one post (a second suspend attempt finds the units stopped by the first):
# the mark stays, and resume starts the node once.
rm -f "$s/run/aisathome-node-was-running"
hook pre; ok "sleep pre, first of two"
hook pre FAKE_LLAMA=inactive FAKE_NODE=inactive; ok "sleep pre, second of two"
[[ -e "$s/run/aisathome-node-was-running" ]] || fail "sleep pre, second of two: mark lost"
hook post; has "sleep post, after two pre's" "systemctl start aisathome-llama aisathome-node"
[[ "$(grep -c 'systemctl start' "$s/systemctl.log")" -eq 1 ]] || fail "sleep post, after two pre's: started more than once"
hook post; lacks "sleep post, after two pre's, again" "systemctl start"
# A process that ignores SIGTERM is killed after AISATHOME_SLEEP_TERM_WAIT seconds.
stubborn="$(spawn "trap '' TERM; exec sleep 1000")"
spawned+=("$stubborn")
sleep 0.3
echo "$stubborn" > "$procs"
hook pre AISATHOME_SLEEP_TERM_WAIT=1
ok "sleep pre, SIGTERM ignored"; has "sleep pre, SIGTERM ignored" "sending SIGKILL: $stubborn"
has "sleep pre, SIGTERM ignored" "systemctl kill --signal=KILL aisathome-node.service aisathome-llama.service"
alive "$stubborn" && fail "sleep pre: returned while a process that ignores SIGTERM still ran"
[[ $secs -le 4 ]] || fail "sleep pre, SIGTERM ignored: took $secs s"
# A process that survives SIGKILL (stuck in the kernel, like the nvidia_uvm teardown): the
# hook gives up after the bound, says so, and exits 0 so that resume still works. PID 1
# stands in for it (a kill from a non-root user cannot touch it).
if [[ $EUID -ne 0 ]]; then
  echo 1 > "$procs"
  hook pre AISATHOME_SLEEP_TERM_WAIT=1 AISATHOME_SLEEP_KILL_WAIT=1
  ok "sleep pre, unkillable"; has "sleep pre, unkillable" "still running after SIGKILL; suspend will probably fail"
  [[ $secs -le 5 ]] || fail "sleep pre, unkillable: took $secs s"
fi
: > "$procs"
kill -KILL "${spawned[@]}" 2>/dev/null
# The units: the hook runs before sleep and before the NVIDIA driver suspends the GPU, and
# llama-server starts only after the driver's resume.
unit="$(sed -n '/^cat > \/etc\/systemd\/system\/aisathome-node-sleep.service <<UNIT$/,/^UNIT$/p' "$installer")"
for want in "Before=sleep.target" "WantedBy=sleep.target" \
            "Before=nvidia-suspend.service nvidia-hibernate.service nvidia-suspend-then-hibernate.service"; do
  [[ "$unit" == *"$want"* ]] || fail "sleep unit: missing $want"
done
# The updater's unit: root (it runs a release's install.sh), restarted after an update; an install that the
# updater itself runs does not restart it (it checks the new release first, then restarts itself).
unit="$(sed -n '/^cat > \/etc\/systemd\/system\/aisathome-node-updater.service <<UNIT$/,/^UNIT$/p' "$installer")"
for want in "aisathome-node -features | grep -qx updater && exec /opt/aisathome-node/bin/aisathome-node updater run" "RestartPreventExitStatus=75" "Restart=always" "StateDirectory=aisathome-node-updater" \
            "StateDirectoryMode=0700" "WantedBy=multi-user.target"; do
  [[ "$unit" == *"$want"* ]] || fail "updater unit: missing $want"
done
[[ "$unit" != *"User="* ]] || fail "updater unit: not root"
grep -qF '[[ "${AISATHOME_UPDATER:-}" = 1 ]] || systemctl restart aisathome-node-updater.service' "$installer" ||
  fail "install.sh restarts the updater also when the updater runs it"
grep -qF 'systemctl enable aisathome-node-updater.service' "$installer" || fail "install.sh does not enable the updater"

# Without --dry-run and without root, nothing is installed.
if [[ $EUID -ne 0 ]]; then
  run --
  [[ $code -ne 0 ]] || fail "non-root install: exit 0"
  has "non-root install" "run with sudo"
fi

# Nothing went to the network but the addresses the tests meant to (none).
[[ ! -s "$tmp/net.log" ]] || { out="$(sort -u "$tmp/net.log")"; fail "a test tried the network"; }

if [[ $fails -gt 0 ]]; then echo "$fails failure(s)"; exit 1; fi
echo "install.sh: all tests passed"
