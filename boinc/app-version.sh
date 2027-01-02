#!/usr/bin/env bash
# Lay out one BOINC app version of the pilot app, unsigned, for a project's apps/ folder:
#
#   boinc/app-version.sh --version 1 --wrapper <BOINC wrapper, x86_64 Linux> \
#     --node <aisathome-node, linux/amd64> --bundle <aisathome-node-bundle-linux-amd64.tar.xz> \
#     --out <dir> [--app pilot] [--plan-class cuda_big] [--beta] [--staging] [--platform P]
#
# It writes <out>/<app>/<version>/<platform>__<plan class>/ with the four files and
# version.xml, and lists the files to sign. --platform is x86_64-pc-linux-gnu (the default) or
# windows_x86_64: BOINC's Windows wrapper (.exe), aisathome-node built for windows/amd64 (.exe), the
# Windows engine bundle (aisathome-node-bundle-windows-amd64.tar.xz) and job-windows.xml (or
# job-windows-staging.xml); the two programs' physical names end in .exe, which Windows needs.
# An AMD plan class (amd_big, amd_std) takes the Vulkan engine bundle of its platform
# (aisathome-node-bundle-linux-amd64-vulkan.tar.xz, -windows-amd64-vulkan.tar.xz), any other the CUDA
# one; the other three files are the same. The NVIDIA generations before the RTX 30 series (compute
# capability 7.0 to 8.0) have plan classes per platform, because a plan class has one driver minimum:
# cuda_big_old and cuda_std_old are Linux's and take the bundle built for those cards
# (aisathome-node-bundle-linux-amd64-cuda-old.tar.xz: native code, any CUDA 12 driver); cuda_big_old_win
# and cuda_std_old_win are Windows's and take the one Windows CUDA bundle, whose engine those cards run
# from PTX, which needs the driver of the build's own CUDA version (min_driver_ptx in its BUILD-INFO; the
# script prints it as the plan class's min_driver_version). Either name on the other platform is refused.
# Signing is offline, with the project's code-signing
# key (BOINC's sign_executable on the offline machine; a <file>.sig beside each file): this
# script never sees a key. Each file's physical name carries the first 12 hex digits of its
# SHA-256, because BOINC never lets a physical name change content, and the pilot unpacks the
# bundle into a folder named after it. The apps pilot (24 GB cards) and pilot_std (16 GB cards)
# take the same four files: the pilot picks its tier from the model file its task brings.
# The gateway the pilots serve is in the job file, which is signed with the rest: job.xml names the
# production gateway; --staging takes job-staging.xml instead (the staging gateway), for the
# staging apps, which must never be the production ones (a work unit cannot choose its app version).
# The wrapper is the one boinc/wrapper/build.sh builds; the script says on stderr whether the
# given file matches that build's pinned SHA-256 (boinc/wrapper/expected.sha256). On Windows it is
# BOINC's own release asset, which boinc/wrapper/fetch-windows.sh fetches and checks
# (expected-windows.sha256).
# An app whose name has "muse" in it (pilot_muse_big) serves the Muse model family and takes the
# Muse bundles, the same names with -muse after the platform (aisathome-node-bundle-linux-amd64-muse.tar.xz,
# -linux-amd64-muse-cuda-old, -linux-amd64-muse-vulkan, -windows-amd64-muse, -windows-amd64-muse-vulkan),
# whose engine must be a llama.cpp build the family runs on; any other app never takes them.
set -euo pipefail

usage() { sed -n '2,38p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }
version="" wrapper="" node="" bundle="" out="" app=pilot plan=cuda_big beta=0 staging=0
platform=x86_64-pc-linux-gnu
while [[ $# -gt 0 ]]; do
  case "$1" in
    --version) version="${2:-}"; shift 2 ;;
    --wrapper) wrapper="${2:-}"; shift 2 ;;
    --node) node="${2:-}"; shift 2 ;;
    --bundle) bundle="${2:-}"; shift 2 ;;
    --out) out="${2:-}"; shift 2 ;;
    --app) app="${2:-}"; shift 2 ;;
    --plan-class) plan="${2:-}"; shift 2 ;;
    --beta) beta=1; shift ;;
    --staging) staging=1; shift ;;
    --platform) platform="${2:-}"; shift 2 ;;
    *) usage ;;
  esac
done
[[ -n "$version" && -n "$wrapper" && -n "$node" && -n "$bundle" && -n "$out" ]] || usage
# BOINC's version folders: an integer, or MAJOR.MINOR with MINOR < 100.
[[ "$version" =~ ^[0-9]+(\.[0-9]{1,2})?$ ]] || { echo "--version must be N or N.M (M < 100)" >&2; exit 2; }
# An app name as BOINC and the bridge take it (boinc/bridge config.go, appNameRe).
[[ "$app" =~ ^[A-Za-z0-9_]{1,64}$ ]] || { echo "--app: letters, digits and _ (at most 64)" >&2; exit 2; }
[[ "$plan" =~ ^[a-z0-9_]+$ ]] || { echo "--plan-class: lower-case letters, digits and _" >&2; exit 2; }
for f in "$wrapper" "$node" "$bundle"; do [[ -f "$f" ]] || { echo "no such file: $f" >&2; exit 1; }; done
[[ "$bundle" == *.tar.xz ]] || { echo "--bundle must be the node's .tar.xz bundle" >&2; exit 2; }
here="$(cd "$(dirname "$0")" && pwd)"
# magic <file>: its first two bytes as hex (7f45: ELF, 4d5a: a Windows program).
magic() { head -c2 "$1" | od -An -tx1 | tr -d ' \n'; }
case "$platform" in
  x86_64-pc-linux-gnu)
    job="job.xml"; [[ $staging = 0 ]] || job="job-staging.xml"
    exe="" stem="aisathome-node-bundle-linux-amd64" want=7f45
    "$here/wrapper/build.sh" --verify "$wrapper" >&2 \
      || echo "note: --wrapper is not the pinned build of boinc/wrapper/build.sh" >&2 ;;
  windows_x86_64)
    job="job-windows.xml"; [[ $staging = 0 ]] || job="job-windows-staging.xml"
    exe=".exe" stem="aisathome-node-bundle-windows-amd64" want=4d5a
    "$here/wrapper/fetch-windows.sh" --verify "$wrapper" >&2 \
      || echo "note: --wrapper is not BOINC's pinned Windows wrapper (boinc/wrapper/fetch-windows.sh)" >&2 ;;
  *) echo "--platform: x86_64-pc-linux-gnu or windows_x86_64" >&2; exit 2 ;;
esac
# The programs must be built for the platform: a Linux node in a Windows app version would fail on
# every host, after the download.
for f in "$wrapper" "$node"; do
  [[ "$(magic "$f")" == "$want" ]] || { echo "$f is not a program for $platform" >&2; exit 2; }
done
# The engine must be the plan class's: the wrong one would fail on every host, after the download.
# Its BUILD-INFO says which it is, as the pilot reads it (bundles from before the field are CUDA's).
# The Muse family's bundles, and the oldest llama.cpp build it runs on (node/setup/tiers.json,
# families.muse.min_llama_build; drift_test.go keeps the two equal).
muse=0 muse_min_build=13681
[[ "$app" != *muse* ]] || { muse=1; stem="$stem-muse"; }
backend=cuda old=0
[[ "$plan" != amd_* ]] || { stem="$stem-vulkan"; backend=vulkan; }
# The older generations' plan classes are one platform's each (the header says why): a Windows app
# version under Linux's name would reach hosts whose driver cannot compile the engine's PTX.
if [[ "$plan" =~ ^cuda_.*_old$ ]]; then
  [[ "$platform" = x86_64-pc-linux-gnu ]] ||
    { echo "plan class $plan is Linux's; on $platform use ${plan}_win, whose driver minimum is the Windows engine's for PTX" >&2; exit 2; }
  old=1 stem="$stem-cuda-old"
elif [[ "$plan" =~ ^cuda_.*_old_win$ ]]; then
  [[ "$platform" = windows_x86_64 ]] ||
    { echo "plan class $plan is Windows's; on $platform use ${plan%_win}, which takes the bundle built for those cards" >&2; exit 2; }
  old=1
fi
base="$(basename "$bundle")"
# The name must be the stem's and no longer one's (-muse, -vulkan, -cuda-old): the first CUDA bundle's
# name starts the others'.
[[ "$base" == "$stem"* && "${base#"$stem"}" != -* ]] ||
  { echo "--bundle must be $stem.tar.xz for $platform and plan class $plan" >&2; exit 2; }
info="$(tar -xJOf "$bundle" --occurrence=1 "$stem/BUILD-INFO")" || { echo "$bundle: no $stem/BUILD-INFO in it" >&2; exit 2; }
is="$(sed -n 's/^backend=//p' <<<"$info")"
[[ "${is:-cuda}" = "$backend" ]] || { echo "$bundle holds a ${is:-cuda} engine; plan class $plan needs $backend" >&2; exit 2; }
if [[ $muse = 1 ]]; then
  tag="$(sed -n 's/^llama_cpp_tag=//p' <<<"$info" | head -n1)"
  if ! [[ "$tag" =~ ^b([0-9]+)$ ]] || (( 10#${BASH_REMATCH[1]} < muse_min_build )); then
    echo "$bundle holds llama.cpp ${tag:-of no tag}; app $app (the Muse family) needs b$muse_min_build or newer" >&2; exit 2
  fi
fi
# The compute capabilities too: the engine has code for those its BUILD-INFO names (compute_caps), and
# PTX, which the driver compiles, for those from ptx_from up (the Windows build). Every capability the
# plan class lets in must be there: code for 7.x does not run on an 8.0 card, nor 8.x on a 12.0 one.
if [[ $backend = cuda ]]; then
  caps=" $(sed -n 's/^compute_caps=//p' <<<"$info" | head -n1) " ptx="$(sed -n 's/^ptx_from=//p' <<<"$info" | head -n1)"
  need="8.6" from_ptx=0
  if [[ $old = 1 ]]; then need="7.0 7.5 8.0"; elif [[ "$plan" == *_bw ]]; then need="12.0"; fi
  # A bundle from before the field says nothing: only the older generations' classes insist on it.
  if [[ "$caps" != "  " || $old = 1 ]]; then
    for c in $need; do
      [[ "$caps" != *" $c "* ]] || continue
      { [[ "$ptx" =~ ^[0-9]+\.[0-9]+$ ]] && [[ "$(printf '%s\n%s\n' "$ptx" "$c" | sort -V | head -n1)" = "$ptx" ]]; } ||
        { echo "$bundle has no code for compute capability $c (compute_caps=${caps# }ptx_from=$ptx); plan class $plan needs it" >&2; exit 2; }
      from_ptx=1
    done
  fi
  # The older generations' driver minimum comes from the bundle, in BOINC's units (551.78 -> 55178): PTX
  # needs the driver of the build's CUDA version, native code only CUDA 12's first.
  if [[ $old = 1 ]]; then
    key=min_driver; [[ $from_ptx = 0 ]] || key=min_driver_ptx
    drv="$(sed -n "s/^$key=//p" <<<"$info" | head -n1)"
    [[ "$drv" =~ ^([0-9]+)\.([0-9]+)(\.[0-9]+)*$ ]] || { echo "$bundle: no $key in its BUILD-INFO; plan class $plan needs it" >&2; exit 2; }
    min_driver_note="plan class $plan: min_driver_version $((10#${BASH_REMATCH[1]} * 100 + 10#${BASH_REMATCH[2]})) or more ($key=$drv), min_nvidia_compcap 700, max_nvidia_compcap 800"
  fi
fi

dir="$out/$app/$version/${platform}__$plan"
[[ ! -e "$dir" ]] || { echo "$dir exists; a published app version never changes" >&2; exit 1; }
mkdir -p "$dir"

h() { sha256sum "$1" | cut -c1-12; }
# name <file> <stem> <ext>: the file's physical name.
name() { echo "$2_$(h "$1")$3"; }
w="$(name "$wrapper" wrapper "$exe")"
n="$(name "$node" aisathome-node "$exe")"
j="$(name "$here/$job" job .xml)"
b="$(name "$bundle" "$stem" .tar.xz)"
install -m 0755 "$wrapper" "$dir/$w"
install -m 0755 "$node" "$dir/$n"
install -m 0644 "$here/$job" "$dir/$j"
install -m 0644 "$bundle" "$dir/$b"

{
  echo "<version>"
  echo "    <file>"
  echo "        <physical_name>$w</physical_name>"
  echo "        <main_program/>"
  echo "    </file>"
  for pair in "$n aisathome-node" "$j job.xml" "$b engine.tar.xz"; do
    read -r p l <<<"$pair"
    echo "    <file>"
    echo "        <physical_name>$p</physical_name>"
    echo "        <logical_name>$l</logical_name>"
    echo "    </file>"
  done
  echo "    <is_wrapper/>"
  echo "    <needs_network/>"
  [[ $beta = 0 ]] || echo "    <beta/>"
  echo "</version>"
} > "$dir/version.xml"

echo "$dir"
echo "gateway: $(grep -o -- '--gateway [^ ]*' "$here/$job" | cut -d' ' -f2) ($job)"
[[ -z "${min_driver_note:-}" ]] || echo "$min_driver_note"
echo "sign these offline (a .sig beside each):"
printf '  %s\n' "$w" "$n" "$j" "$b"
