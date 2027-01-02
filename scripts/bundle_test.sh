#!/usr/bin/env bash
# Test the prebuilt node bundle's packaging without CUDA: build a release with a fake
# llama-server (scripts/build-release.sh with LLAMA_DIR), check SHA256SUMS and the archive's
# layout, and dry-run the unpacked install.sh with a fake nvidia-smi. The same release packs the
# Windows engine bundle from a fake Windows build (WIN_LLAMA_DIR); its layout is checked too.
#
#   ./scripts/bundle_test.sh
#
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
cd "$(dirname "$0")/.."
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $1" >&2; exit 1; }

# A stand-in for the output of scripts/build-llama.sh.
llama="$tmp/llama"
mkdir -p "$llama/bin" "$llama/lib" "$llama/licenses/llama.cpp"
printf '#!/bin/sh\necho fake llama-server\n' > "$llama/bin/llama-server"; chmod 0755 "$llama/bin/llama-server"
: > "$llama/lib/libggml-cuda.so"; ln -s libggml-cuda.so "$llama/lib/libggml-cuda.so.0"
echo "MIT" > "$llama/licenses/llama.cpp/LICENSE"
cat > "$llama/BUILD-INFO" <<'INFO'
llama_cpp_tag=b12774
llama_cpp_commit=171527522610996f5f0acf12334e185156ca8f44
cuda_version=12.8
cuda_archs=86-real;89-real;120a-real
compute_caps=8.6 8.9 12.0
min_driver=525.60.13
min_driver_cc12=570.26
INFO
# As in an unpacked older bundle used as LLAMA_DIR: the release must replace this line.
echo "aisathome_version=v0.1.0" >> "$llama/BUILD-INFO"

# The same for the older NVIDIA generations (CUDA_ARCHS="70-real;75-real;80-real").
llamaold="$tmp/llama-old"
cp -a "$llama" "$llamaold"
sed -i 's/^cuda_archs=.*/cuda_archs=70-real;75-real;80-real/; s/^compute_caps=.*/compute_caps=7.0 7.5 8.0/' "$llamaold/BUILD-INFO"

# A stand-in for fetch-llama's llama/ folder: llama-server.exe beside its DLLs.
winllama="$tmp/winllama"
mkdir -p "$winllama"
printf 'MZ' > "$winllama/llama-server.exe"; printf 'MZ' > "$winllama/ggml-cuda.dll"; printf 'MZ' > "$winllama/cudart64_12.dll"

# Stand-ins for fetch-llama's Vulkan builds.
vk="$tmp/vk" winvk="$tmp/winvk"
mkdir -p "$vk" "$winvk"
printf '#!/bin/sh\n' > "$vk/llama-server"; chmod 0755 "$vk/llama-server"; : > "$vk/libllama.so.1.1.0"; ln -s libllama.so.1.1.0 "$vk/libllama.so.1"
printf 'MZ' > "$winvk/llama-server.exe"; printf 'MZ' > "$winvk/ggml-vulkan.dll"

# The Muse family's stand-ins: the same, at its llama.cpp release.
museTag="$(sed -n 's/^MUSE_LLAMA_TAG=//p' scripts/build-llama.sh)"
museCommit="$(sed -n 's/^MUSE_LLAMA_COMMIT=//p' scripts/build-llama.sh)"
museMin="b$(sed -n 's/^muse_min_build=//p' scripts/build-release.sh)"
for d in llama llama-old winllama vk winvk; do cp -a "$tmp/$d" "$tmp/muse-$d"; done
for d in llama llama-old; do
  sed -i "s/^llama_cpp_tag=.*/llama_cpp_tag=$museTag/; s/^llama_cpp_commit=.*/llama_cpp_commit=$museCommit/" "$tmp/muse-$d/BUILD-INFO"
done

LLAMA_DIR="$llama" LLAMA_OLD_DIR="$llamaold" WIN_LLAMA_DIR="$winllama" VULKAN_DIR="$vk" WIN_VULKAN_DIR="$winvk" \
  MUSE_LLAMA_DIR="$tmp/muse-llama" MUSE_LLAMA_OLD_DIR="$tmp/muse-llama-old" MUSE_WIN_LLAMA_DIR="$tmp/muse-winllama" \
  MUSE_VULKAN_DIR="$tmp/muse-vk" MUSE_WIN_VULKAN_DIR="$tmp/muse-winvk" ./scripts/build-release.sh v0.0.0-test "$tmp/dist" >/dev/null
b=aisathome-node-bundle-linux-amd64
(cd "$tmp/dist" && sha256sum -c --quiet SHA256SUMS) || fail "SHA256SUMS does not match"
grep -q " $b.tar.xz\$" "$tmp/dist/SHA256SUMS" || fail "no $b.tar.xz in SHA256SUMS"
listing="$(tar -tvJf "$tmp/dist/$b.tar.xz")"
grep -qv ' 0/0 ' <<<"$listing" && fail "files not owned by 0/0 in the archive"
mkdir "$tmp/x" && tar -xJf "$tmp/dist/$b.tar.xz" -C "$tmp/x"
d="$tmp/x/$b"
for f in install.sh uninstall.sh rollback.sh bin/aisathome-node bin/llama-server; do [[ -x "$d/$f" ]] || fail "$f missing or not executable"; done
for f in LICENSE README.md THIRD_PARTY_NOTICES.md BUILD-INFO licenses/llama.cpp/LICENSE lib/libggml-cuda.so; do [[ -f "$d/$f" ]] || fail "$f missing"; done
[[ -L "$d/lib/libggml-cuda.so.0" ]] || fail "library symlink not kept"
[[ "$(grep '^aisathome_version=' "$d/BUILD-INFO")" = aisathome_version=v0.0.0-test ]] ||
  fail "BUILD-INFO needs one aisathome_version=v0.0.0-test line: $(grep '^aisathome_version=' "$d/BUILD-INFO" | paste -sd' ' -)"
cmp -s "$d/install.sh" node/packaging/linux/install.sh || fail "install.sh differs from the repository's"
if [[ "$(uname -m)" = x86_64 ]]; then
  # -version prints node.Version, which the agent also reports as aisathome-node/0.0.0-test.
  [[ "$("$d/bin/aisathome-node" -version)" = "aisathome-node v0.0.0-test" ]] || fail "bundled aisathome-node is not this build"
fi

# The unpacked installer finds the bundle by itself.
mkdir "$tmp/fake"
printf '#!/bin/sh\ncase "$*" in *memory.total*) echo "0, GPU-fake-0, NVIDIA GeForce RTX 3090, 24576, 24126" ;; *query-compute-apps*) ;; *) echo "0, NVIDIA GeForce RTX 3090, 535.183.01, 8.6" ;; esac\n' > "$tmp/fake/nvidia-smi"
printf '#!/bin/sh\necho "Filesystem 1024-blocks Used Available Capacity Mounted on"\necho "/dev/fake 1 1 100000000 1%% /"\n' > "$tmp/fake/df"
chmod +x "$tmp/fake/"*
if [[ "$(uname -m)" = x86_64 ]] && grep -qw avx2 /proc/cpuinfo; then
  out="$(PATH="$tmp/fake:$PATH" "$d/install.sh" --dry-run --node-id ci 2>&1)" || fail "dry run: $out"
  for want in "llama-server: prebuilt, llama.cpp b12774" "GPU 0: NVIDIA GeForce RTX 3090" '"node_id": "ci"' "tier: big, speculation mtp: 1 x 196608 tokens" "speculation: mtp (the default"; do
    [[ "$out" == *"$want"* ]] || fail "dry run lacks '$want': $out"
  done
fi
# The bundle for the older NVIDIA generations: the same layout under its own name, its own
# BUILD-INFO, and an installer that takes the cards it was built for and no others.
ob=aisathome-node-bundle-linux-amd64-cuda-old
grep -q " $ob.tar.xz\$" "$tmp/dist/SHA256SUMS" || fail "no $ob.tar.xz in SHA256SUMS"
mkdir "$tmp/o" && tar -xJf "$tmp/dist/$ob.tar.xz" -C "$tmp/o"
od="$tmp/o/$ob"
for f in install.sh bin/aisathome-node bin/llama-server; do [[ -x "$od/$f" ]] || fail "$ob: $f missing or not executable"; done
grep -qx "compute_caps=7.0 7.5 8.0" "$od/BUILD-INFO" || fail "$ob: BUILD-INFO lacks compute_caps=7.0 7.5 8.0"
grep -qx "aisathome_version=v0.0.0-test" "$od/BUILD-INFO" || fail "$ob: BUILD-INFO lacks the version"
if [[ "$(uname -m)" = x86_64 ]] && grep -qw avx2 /proc/cpuinfo; then
  ! out="$(PATH="$tmp/fake:$PATH" "$od/install.sh" --dry-run --node-id ci 2>&1)" || fail "$ob took an RTX 3090"
  [[ "$out" == *"has compute capability 8.6; the prebuilt llama-server supports 7.0 7.5 8.0 (Tesla V100, TITAN V; RTX 20, TITAN RTX, Quadro RTX, T4; A100). The release has a bundle for this card: download $b.tar.xz "* ]] ||
    fail "$ob on an RTX 3090: $out"
  printf '#!/bin/sh\ncase "$*" in *memory.total*) echo "0, GPU-fake-0, Tesla V100-SXM2-32GB, 32768, 32500" ;; *query-compute-apps*) ;; *) echo "0, Tesla V100-SXM2-32GB, 535.183.01, 7.0" ;; esac\n' > "$tmp/fake/nvidia-smi"
  out="$(PATH="$tmp/fake:$PATH" "$od/install.sh" --dry-run --node-id ci 2>&1)" || fail "$ob, dry run on a V100: $out"
  [[ "$out" == *"GPU 0: Tesla V100-SXM2-32GB, driver 535.183.01, compute capability 7.0: supported"* ]] || fail "$ob on a V100: $out"
  ! out="$(PATH="$tmp/fake:$PATH" "$d/install.sh" --dry-run --node-id ci 2>&1)" || fail "$b took a V100"
  [[ "$out" == *"has compute capability 7.0; the prebuilt llama-server supports 8.6 8.9 12.0 (RTX 30, RTX 40, RTX 50). The release has a bundle for this card: download $ob.tar.xz "* ]] || fail "$b on a V100: $out"
fi
# The first bundle is the same bytes whether the second one (and the Muse ones) is built or not.
LLAMA_DIR="$llama" ./scripts/build-release.sh v0.0.0-test "$tmp/dist1" >/dev/null
cmp "$tmp/dist/$b.tar.xz" "$tmp/dist1/$b.tar.xz" || fail "$b.tar.xz differs when $ob and the Muse bundles are built too"
[[ -z "$(compgen -G "$tmp/dist1/*-muse*")" ]] || fail "Muse bundles without MUSE_*_DIR"
[[ ! -e "$tmp/dist1/$ob.tar.xz" ]] || fail "$ob.tar.xz without LLAMA_OLD_DIR"
# The second bundle must hold an engine for the older cards, not the first one's again.
! o="$(LLAMA_DIR="$llama" LLAMA_OLD_DIR="$llama" ./scripts/build-release.sh v0.0.0-test "$tmp/dist2" 2>&1)" || fail "LLAMA_OLD_DIR took the first bundle's engine"
[[ "$o" == *"names no compute capability from 7.0 to 8.0"* ]] || fail "LLAMA_OLD_DIR with the first engine: $o"

# The Windows engine bundle (the BOINC pilot's engine.tar.xz on windows_x86_64): bin/ with the
# build as fetch-llama unpacked it, BUILD-INFO from the pins, the licences; root-owned.
wb=aisathome-node-bundle-windows-amd64
grep -q " $wb.tar.xz\$" "$tmp/dist/SHA256SUMS" || fail "no $wb.tar.xz in SHA256SUMS"
wlisting="$(tar -tvJf "$tmp/dist/$wb.tar.xz")"
grep -qv ' 0/0 ' <<<"$wlisting" && fail "files not owned by 0/0 in the Windows archive"
mkdir "$tmp/w" && tar -xJf "$tmp/dist/$wb.tar.xz" -C "$tmp/w"
for f in bin/llama-server.exe bin/ggml-cuda.dll bin/cudart64_12.dll LICENSE THIRD_PARTY_NOTICES.md BUILD-INFO; do
  [[ -f "$tmp/w/$wb/$f" ]] || fail "Windows bundle: $f missing"
done
[[ ! -e "$tmp/w/$wb/lib" ]] || fail "Windows bundle: a lib/ folder (the DLLs belong beside llama-server.exe)"
for want in "llama_cpp_tag=$(sed -n 's/^LLAMA_TAG=//p' scripts/build-llama.sh)" "backend=cuda" "cuda_version=12.4" "aisathome_version=v0.0.0-test"; do
  grep -qx "$want" "$tmp/w/$wb/BUILD-INFO" || fail "Windows bundle BUILD-INFO lacks $want"
done

# The AMD engine bundles: the same layout, backend=vulkan, nothing of NVIDIA's.
for v in linux-amd64-vulkan:llama-server:libllama.so.1.1.0 windows-amd64-vulkan:llama-server.exe:ggml-vulkan.dll; do
  IFS=: read -r p exe lib <<<"$v"
  vb="aisathome-node-bundle-$p"
  grep -q " $vb.tar.xz\$" "$tmp/dist/SHA256SUMS" || fail "no $vb.tar.xz in SHA256SUMS"
  mkdir "$tmp/$p" && tar -xJf "$tmp/dist/$vb.tar.xz" -C "$tmp/$p"
  for f in "bin/$exe" "bin/$lib" LICENSE THIRD_PARTY_NOTICES.md BUILD-INFO; do [[ -f "$tmp/$p/$vb/$f" ]] || fail "$vb: $f missing"; done
  for want in "llama_cpp_tag=$(sed -n 's/^LLAMA_TAG=//p' scripts/build-llama.sh)" backend=vulkan aisathome_version=v0.0.0-test; do
    grep -qx "$want" "$tmp/$p/$vb/BUILD-INFO" || fail "$vb BUILD-INFO lacks $want"
  done
  ! grep -qiE 'cuda|nvidia' "$tmp/$p/$vb/BUILD-INFO" "$tmp/$p/$vb/THIRD_PARTY_NOTICES.md" || fail "$vb names CUDA or NVIDIA"
done
v="$tmp/linux-amd64-vulkan/aisathome-node-bundle-linux-amd64-vulkan/bin"
[[ -x "$v/llama-server" && -L "$v/libllama.so.1" ]] || fail "Linux Vulkan bundle: program not executable or library link not kept"

# boinc/app-version.sh pairs each plan class with its engine: AMD's with Vulkan, the others with CUDA.
appv() {  # appv <plan class> <platform> <node> <bundle>
  ./boinc/app-version.sh --version 1 --wrapper "$tmp/dist/$3" --node "$tmp/dist/$3" --bundle "$tmp/dist/$4" \
    --out "$tmp/apps" --plan-class "$1" --platform "$2" 2>&1
}
nodes=(x86_64-pc-linux-gnu:aisathome-node-linux-amd64:linux-amd64 windows_x86_64:aisathome-node-windows-amd64.exe:windows-amd64)
for n in "${nodes[@]}"; do
  IFS=: read -r plat node os <<<"$n"
  for pc in cuda_big: amd_big:-vulkan amd_std:-vulkan; do
    pcn="${pc%%:*}" sfx="${pc#*:}" wrong=-vulkan; [[ -z "$sfx" ]] || wrong=""
    ! o="$(appv "$pcn" "$plat" "$node" "aisathome-node-bundle-$os$wrong.tar.xz")" || fail "$pcn took the other backend's bundle"
    [[ "$o" == *"--bundle must be aisathome-node-bundle-$os$sfx.tar.xz"* ]] || fail "$pcn, wrong bundle: $o"
    o="$(appv "$pcn" "$plat" "$node" "aisathome-node-bundle-$os$sfx.tar.xz")" || fail "$pcn on $plat: $o"
    compgen -G "$tmp/apps/pilot/1/${plat}__$pcn/aisathome-node-bundle-$os${sfx}_*.tar.xz" >/dev/null || fail "$pcn on $plat: no engine bundle laid out"
  done
done
# The plan classes for the older NVIDIA generations: on Linux their own bundle and no other, and the
# other CUDA plan classes never take it; on Windows plan classes of their own name (a plan class has one
# driver minimum) with the one CUDA bundle, whose PTX those cards run. Each says what its plan class's
# driver minimum must be, from the bundle: CUDA 12's first for native code, the build's own for PTX.
for pcn in cuda_big_old cuda_std_old; do
  ! o="$(appv "$pcn" x86_64-pc-linux-gnu aisathome-node-linux-amd64 "$b.tar.xz")" || fail "$pcn took the first CUDA bundle"
  [[ "$o" == *"--bundle must be $ob.tar.xz"* ]] || fail "$pcn, the first CUDA bundle: $o"
  o="$(appv "$pcn" x86_64-pc-linux-gnu aisathome-node-linux-amd64 "$ob.tar.xz")" || fail "$pcn on Linux: $o"
  compgen -G "$tmp/apps/pilot/1/x86_64-pc-linux-gnu__$pcn/${ob}_*.tar.xz" >/dev/null || fail "$pcn on Linux: no engine bundle laid out"
  [[ "$o" == *"plan class $pcn: min_driver_version 52560 or more (min_driver=525.60.13), min_nvidia_compcap 700, max_nvidia_compcap 800"* ]] || fail "$pcn on Linux, the driver minimum: $o"
  ! o="$(appv "$pcn" windows_x86_64 aisathome-node-windows-amd64.exe "$wb.tar.xz")" || fail "$pcn took a Windows app version"
  [[ "$o" == *"plan class $pcn is Linux's; on windows_x86_64 use ${pcn}_win"* ]] || fail "$pcn on Windows: $o"
  [[ ! -e "$tmp/apps/pilot/1/windows_x86_64__$pcn" ]] || fail "$pcn on Windows: laid out"
  o="$(appv "${pcn}_win" windows_x86_64 aisathome-node-windows-amd64.exe "$wb.tar.xz")" || fail "${pcn}_win on Windows: $o"
  compgen -G "$tmp/apps/pilot/1/windows_x86_64__${pcn}_win/${wb}_*.tar.xz" >/dev/null || fail "${pcn}_win on Windows: no engine bundle laid out"
  [[ "$o" == *"plan class ${pcn}_win: min_driver_version 55178 or more (min_driver_ptx=551.78), min_nvidia_compcap 700, max_nvidia_compcap 800"* ]] || fail "${pcn}_win, the driver minimum: $o"
  for lb in "$ob" "$b"; do
    ! o="$(appv "${pcn}_win" x86_64-pc-linux-gnu aisathome-node-linux-amd64 "$lb.tar.xz")" || fail "${pcn}_win took a Linux app version ($lb)"
    [[ "$o" == *"plan class ${pcn}_win is Windows's; on x86_64-pc-linux-gnu use $pcn"* ]] || fail "${pcn}_win on Linux ($lb): $o"
  done
done
# The release's Windows CUDA bundle is the one the older cards run: its BUILD-INFO says from which compute
# capability its PTX runs and which driver that needs (node/setup WindowsCUDA124, which the Windows node's
# own card check reads), and no modern card's plan class is told a driver minimum.
for want in "ptx_from=5.0" "min_driver_ptx=551.78" "min_driver=527.41" "compute_caps=8.6 8.9"; do
  grep -qx "$want" "$tmp/w/$wb/BUILD-INFO" || fail "Windows bundle BUILD-INFO lacks $want"
done
o="$(./boinc/app-version.sh --version 2 --wrapper "$tmp/dist/aisathome-node-windows-amd64.exe" --node "$tmp/dist/aisathome-node-windows-amd64.exe" \
  --bundle "$tmp/dist/$wb.tar.xz" --out "$tmp/apps" --plan-class cuda_std --platform windows_x86_64 2>&1)" || fail "cuda_std on Windows, version 2: $o"
[[ "$o" != *"min_driver_version"* ]] || fail "cuda_std was told a driver minimum: $o"
# A Windows bundle whose PTX starts above 7.0, or that names no driver for it, is not the older cards'.
for tc in "ptx_from=7.5:has no code for compute capability 7.0" "ptx_from=5.0:no min_driver_ptx in its BUILD-INFO"; do
  rm -rf "$tmp/re" && mkdir -p "$tmp/re/$wb" && printf 'backend=cuda\ncompute_caps=8.6 8.9\n%s\n' "${tc%%:*}" > "$tmp/re/$wb/BUILD-INFO"
  tar -cJf "$tmp/dist/$wb.ptx.tar.xz" -C "$tmp/re" "$wb"
  ! o="$(appv cuda_big_old_win windows_x86_64 aisathome-node-windows-amd64.exe "$wb.ptx.tar.xz")" || fail "cuda_big_old_win took a bundle with ${tc%%:*} only"
  [[ "$o" == *"${tc#*:}"* ]] || fail "cuda_big_old_win, ${tc%%:*}: $o"
done
! o="$(appv cuda_std x86_64-pc-linux-gnu aisathome-node-linux-amd64 "$ob.tar.xz")" || fail "cuda_std took the older generations' bundle"
[[ "$o" == *"--bundle must be $b.tar.xz"* ]] || fail "cuda_std, the older generations' bundle: $o"
# The first engine under the second bundle's name, and the second under the first's.
for pair in "$b:$ob:cuda_std_old:7.0" "$ob:$b:cuda_std:8.6"; do
  IFS=: read -r from to pcn cap <<<"$pair"
  rm -rf "$tmp/re" && mkdir -p "$tmp/re/$to" && tar -xJOf "$tmp/dist/$from.tar.xz" "$from/BUILD-INFO" > "$tmp/re/$to/BUILD-INFO"
  tar -cJf "$tmp/dist/$to.renamed.tar.xz" -C "$tmp/re" "$to"
  ! o="$(appv "$pcn" x86_64-pc-linux-gnu aisathome-node-linux-amd64 "$to.renamed.tar.xz")" || fail "$pcn took $from by its name"
  [[ "$o" == *"has no code for compute capability $cap"* ]] || fail "$pcn, renamed $from: $o"
done
# A bundle that lacks one of the capabilities its plan class lets in: 7.x code does not run on an A100,
# nor 8.x code on an RTX 50. The Windows build's PTX covers them all.
for tc in "$ob:cuda_big_old:7.0 7.5:8.0" "$b:cuda_big_bw:8.6 8.9:12.0"; do
  IFS=: read -r to pcn has cap <<<"$tc"
  rm -rf "$tmp/re" && mkdir -p "$tmp/re/$to" && printf 'backend=cuda\ncompute_caps=%s\n' "$has" > "$tmp/re/$to/BUILD-INFO"
  tar -cJf "$tmp/dist/$to.part.tar.xz" -C "$tmp/re" "$to"
  ! o="$(appv "$pcn" x86_64-pc-linux-gnu aisathome-node-linux-amd64 "$to.part.tar.xz")" || fail "$pcn took a bundle with only $has"
  [[ "$o" == *"has no code for compute capability $cap"* ]] || fail "$pcn, a bundle with only $has: $o"
done
for pcn in cuda_big_bw cuda_std_bw; do
  for n in "${nodes[@]}"; do
    IFS=: read -r plat node os <<<"$n"
    o="$(appv "$pcn" "$plat" "$node" "aisathome-node-bundle-$os.tar.xz")" || fail "$pcn on $plat: $o"
  done
done
rm -rf "$tmp/re"

# A bundle whose name says one backend and its BUILD-INFO another.
t="aisathome-node-bundle-linux-amd64-vulkan"
mkdir -p "$tmp/re/$t" && echo "backend=cuda" > "$tmp/re/$t/BUILD-INFO" && tar -cJf "$tmp/dist/$t.renamed.tar.xz" -C "$tmp/re" "$t"
! o="$(appv amd_std x86_64-pc-linux-gnu aisathome-node-linux-amd64 "$t.renamed.tar.xz")" || fail "amd_std took a CUDA engine by its name"
[[ "$o" == *"holds a cuda engine"* ]] || fail "renamed bundle: $o"

# The Muse family's bundles: -muse after the platform, its llama.cpp release in each BUILD-INFO.
for mb in linux-amd64-muse linux-amd64-muse-cuda-old windows-amd64-muse linux-amd64-muse-vulkan windows-amd64-muse-vulkan; do
  mb="aisathome-node-bundle-$mb"
  grep -q " $mb.tar.xz\$" "$tmp/dist/SHA256SUMS" || fail "no $mb.tar.xz in SHA256SUMS"
  tar -xJOf "$tmp/dist/$mb.tar.xz" "$mb/BUILD-INFO" | grep -qx "llama_cpp_tag=$museTag" || fail "$mb BUILD-INFO lacks llama_cpp_tag=$museTag"
done
# The Linux node bundles name their family (node.sh reads it on an update); the Qwen ones name none.
for mb in linux-amd64-muse linux-amd64-muse-cuda-old; do
  mb="aisathome-node-bundle-$mb"
  [[ "$(tar -xJOf "$tmp/dist/$mb.tar.xz" "$mb/BUILD-INFO" | grep '^model_family=')" = model_family=muse ]] ||
    fail "$mb BUILD-INFO needs one model_family=muse line"
done
! grep -q '^model_family=' "$d/BUILD-INFO" || fail "$b BUILD-INFO names a model family"
# A Muse bundle from the Qwen family's engine fails the build; so does the old one without 7.x code.
! o="$(MUSE_LLAMA_DIR="$llama" ./scripts/build-release.sh v0.0.0-test "$tmp/dist3" 2>&1)" || fail "MUSE_LLAMA_DIR took the Qwen engine"
[[ "$o" == *"the Muse family needs $museMin or newer"* ]] || fail "MUSE_LLAMA_DIR with the Qwen engine: $o"
! o="$(MUSE_LLAMA_OLD_DIR="$tmp/muse-llama" ./scripts/build-release.sh v0.0.0-test "$tmp/dist4" 2>&1)" || fail "MUSE_LLAMA_OLD_DIR took the first Muse engine"
[[ "$o" == *"names no compute capability from 7.0 to 8.0"* ]] || fail "MUSE_LLAMA_OLD_DIR with the first Muse engine: $o"
# A Linux bundle with a program that needs a newer glibc than the floor fails the build (a real ELF file;
# MAX_GLIBC stands in for a newer glibc).
if command -v objdump >/dev/null && [[ "$(head -c4 /bin/true | od -An -tx1 | tr -d ' \n')" = 7f454c46 ]]; then
  cp -a "$vk" "$tmp/vk-elf" && cp /bin/true "$tmp/vk-elf/llama-server"
  ! o="$(MAX_GLIBC=2.1 VULKAN_DIR="$tmp/vk-elf" ./scripts/build-release.sh v0.0.0-test "$tmp/dist5" 2>&1)" || fail "a bundle over the glibc floor was packed"
  [[ "$o" == *"aisathome-node-bundle-linux-amd64-vulkan/bin/llama-server needs GLIBC_"*"must run on glibc 2.1"* ]] || fail "glibc check: $o"
  o="$(VULKAN_DIR="$tmp/vk-elf" MAX_GLIBC=99 ./scripts/build-release.sh v0.0.0-test "$tmp/dist6" 2>&1)" || fail "glibc check, a real ELF file under the floor: $o"
fi
# boinc/app-version.sh: an app named for Muse takes only the Muse bundles, and only with Muse's engine;
# the other apps never take them.
appm() {  # appm <app> <plan class> <platform> <node> <bundle>
  ./boinc/app-version.sh --version 1 --app "$1" --wrapper "$tmp/dist/$4" --node "$tmp/dist/$4" --bundle "$tmp/dist/$5" \
    --out "$tmp/apps" --plan-class "$2" --platform "$3" 2>&1
}
for tc in cuda_big:x86_64-pc-linux-gnu:linux-amd64:linux-amd64-muse cuda_std_old:x86_64-pc-linux-gnu:linux-amd64:linux-amd64-muse-cuda-old \
  amd_std:x86_64-pc-linux-gnu:linux-amd64:linux-amd64-muse-vulkan cuda_big:windows_x86_64:windows-amd64.exe:windows-amd64-muse \
  amd_big:windows_x86_64:windows-amd64.exe:windows-amd64-muse-vulkan; do
  IFS=: read -r pcn plat node mb <<<"$tc"
  qb="${mb/-muse/}"
  o="$(appm pilot_muse_big "$pcn" "$plat" "aisathome-node-$node" "aisathome-node-bundle-$mb.tar.xz")" || fail "pilot_muse_big $pcn on $plat: $o"
  compgen -G "$tmp/apps/pilot_muse_big/1/${plat}__$pcn/aisathome-node-bundle-${mb}_*.tar.xz" >/dev/null || fail "pilot_muse_big $pcn on $plat: no engine bundle laid out"
  ! o="$(appm pilot_muse_std "$pcn" "$plat" "aisathome-node-$node" "aisathome-node-bundle-$qb.tar.xz")" || fail "pilot_muse_std $pcn took $qb"
  [[ "$o" == *"--bundle must be aisathome-node-bundle-$mb.tar.xz"* ]] || fail "pilot_muse_std $pcn, $qb: $o"
  ! o="$(appm pilot_std "$pcn" "$plat" "aisathome-node-$node" "aisathome-node-bundle-$mb.tar.xz")" || fail "pilot_std $pcn took $mb"
  [[ "$o" == *"--bundle must be aisathome-node-bundle-$qb.tar.xz"* ]] || fail "pilot_std $pcn, $mb: $o"
done
# The Qwen engine under a Muse bundle's name.
mb=aisathome-node-bundle-linux-amd64-muse
rm -rf "$tmp/re" && mkdir -p "$tmp/re/$mb" && tar -xJOf "$tmp/dist/$b.tar.xz" "$b/BUILD-INFO" > "$tmp/re/$mb/BUILD-INFO"
tar -cJf "$tmp/dist/$mb.renamed.tar.xz" -C "$tmp/re" "$mb"
! o="$(appm pilot_muse_small cuda_std x86_64-pc-linux-gnu aisathome-node-linux-amd64 "$mb.renamed.tar.xz")" || fail "pilot_muse_small took the Qwen engine by its name"
[[ "$o" == *"needs $museMin or newer"* ]] || fail "pilot_muse_small, the renamed Qwen engine: $o"
rm -rf "$tmp/re"

echo "bundle: all tests passed ($(du -h "$tmp/dist/$b.tar.xz" | cut -f1) with a fake llama-server)"
