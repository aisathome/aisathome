#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Runs inside a clean distro container (run-tests.sh): the wrapper at /w/wrapper, these files at
# /t (read-only). Four jobs in standalone mode, no BOINC client, each in its own slot folder:
#   1 pilot  - boinc/job.xml's shape: setenv with $GPU_DEVICE_NUM, boinc_resolve() of soft-link
#              files, --passthrough_child args, checkpoint and fraction files, multi_process
#   2 zip    - <zip_output>: the wrapper zips the task's outputs (libzip, write side)
#   3 unzip  - <unzip_input>: job 2's zip unpacked before the task starts (libzip, read side)
#   4 limit  - <time_limit>: the task gets SIGTERM, the wrapper reports success
# Prints one "RESULT <check> PASS|FAIL" line per check and copies the slots to /o if mounted.
# WRAPPER_COMMIT: the BOINC commit the wrapper's --version must name. Exits 1 if a check failed.
# Each check is a condition followed by `res <name> $?`, which records the condition's status.
# shellcheck disable=SC2319
set -u
W=/w/wrapper
C="${WRAPPER_COMMIT:?WRAPPER_COMMIT: the BOINC commit the wrapper was built from}"
fails=0
res() { if [ "$2" = 0 ]; then echo "RESULT $1 PASS"; else echo "RESULT $1 FAIL"; fails=$((fails+1)); fi; }
has() { grep -qF -- "$2" "$1"; }

# shellcheck source=/dev/null # the container's own file
. /etc/os-release
echo "DISTRO $PRETTY_NAME"
echo "GLIBC $(getconf GNU_LIBC_VERSION 2>/dev/null || ldd --version 2>&1 | head -1)"
# shellcheck disable=SC2012 # library paths from a glob, only printed
echo "LIBZIP_ON_HOST $(ls /usr/lib*/libzip.so* /usr/lib/*/libzip.so* 2>/dev/null | tr '\n' ' ')"
if command -v ldd >/dev/null 2>&1; then L="ldd"; else L="/lib64/ld-linux-x86-64.so.2 --list"; fi
$L "$W" > /tmp/ldd.txt 2>&1; rc=$?
sed 's/ (0x[0-9a-f]*)//; s/^/LDD /' /tmp/ldd.txt
! grep -q "not found" /tmp/ldd.txt && [ $rc = 0 ]; res loader $?
! grep -q libzip /tmp/ldd.txt; res no-libzip $?

"$W" --version > /tmp/version.txt 2>&1; rc=$?
echo "VERSION $(head -1 /tmp/version.txt)"
[ $rc = 0 ] && has /tmp/version.txt "$C"; res version $?

run() {  # run <job> [wrapper args...]: copy the slot, run the wrapper in it, keep its stderr
  job="$1"; shift
  rm -rf "/tmp/$job"; cp -r "/t/$job" "/tmp/$job"
  [ "$job" != unzip ] || cp /tmp/zip/results.zip /tmp/unzip/slot/input.zip
  (cd "/tmp/$job/slot" && exec "$W" "$@" > stdout.txt 2> stderr.txt); echo $? > "/tmp/$job/slot/wrapper_exit"
  sed "s/^/STDERR[$job] /" "/tmp/$job/slot/stderr.txt" | tail -n 12
}

# 1. pilot-shaped job
run pilot --device 0 --passthrough_child --gateway wss://gateway.invalid/v1/node/connect
s=/tmp/pilot/slot
[ "$(cat $s/wrapper_exit)" = 0 ]; res pilot-exit-0 $?
has $s/task-args.txt "pilot --model ../project/model_ab12.gguf --credential-file credential --summary ../project/summary_cd34.json --work-unit --gateway wss://gateway.invalid/v1/node/connect"; res pilot-args-resolved-and-passthrough $?
has $s/task-env.txt "CUDA_VISIBLE_DEVICES=0" && has $s/task-env.txt "PATH=/usr/local/bin:/usr/bin:/bin"; res pilot-setenv-macro $?
[ -s $s/task-env.txt ] && ! grep -q '^HOSTNAME=\|^HOME=' $s/task-env.txt; res pilot-env-only-setenv $?
[ "$(cat /tmp/pilot/project/summary_cd34.json 2>/dev/null)" = '{"requests":0}' ]; res pilot-output-via-softlink $?
has $s/stderr.txt "wrapper (8.3.26019): starting" || has $s/stderr.txt ".26019): starting"; res pilot-banner $?
has $s/stderr.txt "exited; CPU time"; res pilot-task-exited $?

# 2. zip_output
run zip
s=/tmp/zip/slot
[ "$(cat $s/wrapper_exit)" = 0 ] && [ -s $s/results.zip ]; res zip-output $?
cp $s/results.zip /tmp/zip/results.zip 2>/dev/null

# 3. unzip_input (the task exits 3 unless both files arrived intact)
run unzip
s=/tmp/unzip/slot
[ "$(cat $s/wrapper_exit)" = 0 ] && has $s/task.txt "unzipped ok" && [ ! -e $s/input.zip ]; res unzip-input $?

# 4. time limit: SIGTERM to the task, wrapper exits 0
start=$(date +%s)
run limit
s=/tmp/limit/slot
took=$(( $(date +%s) - start ))
echo "LIMIT took ${took}s"
[ "$(cat $s/wrapper_exit)" = 0 ] && has $s/task.txt "got TERM" && has $s/stderr.txt "reached time limit" && [ $took -lt 15 ]; res limit-sigterm $?

if [ -d /o ]; then cp -r /tmp/pilot /tmp/zip /tmp/unzip /tmp/limit /o/ 2>/dev/null; fi
echo "FAILS $fails"
[ $fails = 0 ]
