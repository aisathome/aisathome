#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# The pilot validator inside BOINC's own validator framework, against a real MariaDB or MySQL with
# BOINC's schema (db/schema.sql and db/constraints.sql of the same tree), run as the bridge runs it:
# on one work unit, after its credit file is there.
#
# - a pilot whose credit file is there: canonical, valid, granted exactly that (capped by
#   --max_granted_credit), credited to its host and user; no other work unit touched;
# - a run before the file is there: the program ends and the work unit is left as it was
#   (need_validate kept, not inconclusive, no extra result asked for, no error); a run once the
#   file is there grants it;
# - a result an earlier run claimed but did not finish (killed between the framework's writes):
#   nothing granted again, nothing changed;
# - a pilot whose credit the gateway withheld ("withheld <reason>" in its file): invalid, nothing
#   granted, no canonical result, the work unit done, and the host's run of valid results reset;
# - pilot_grant_unreported on a result its host never reported (no reply by the deadline, or the
#   client detached): granted once to the host, its user and its team (capped), the result valid
#   with that credit, the host's quota left alone; refused, changing nothing, for a second run, a
#   late report, a result that came back, another app's, another host's, a host of another user, a work unit with
#   two results or not a pilot's, and no credit; a late report after the grant is never validated
#   again;
# - pilot_grant_unreported on a result its host reported as failed (a client error, which BOINC's
#   scheduler writes as invalid): granted once, the result valid with that credit and still a client
#   error, the host's quota left alone; refused, changing nothing, for a second run, for a client
#   error that is not invalid, and for a result that came back as a success and is invalid (one of
#   another validator's, or one the pilot validator marked for withheld credit).
#
#   BOINC=<built tree> MYSQL_HOST=127.0.0.1 MYSQL_PORT=3306 MYSQL_USER=root MYSQL_PASSWORD=... \
#     boinc/validator/integration_test.sh
#
# It drops and creates the database pilot_validator_test.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
: "${BOINC:?BOINC: a built BOINC source tree}" "${MYSQL_HOST:?}" "${MYSQL_USER:?}" "${MYSQL_PASSWORD:?}"
MYSQL_PORT="${MYSQL_PORT:-3306}"
db=pilot_validator_test
my() { MYSQL_PWD="$MYSQL_PASSWORD" mysql -h"$MYSQL_HOST" -P"$MYSQL_PORT" -u"$MYSQL_USER" "$@"; }
q() { my -N -B "$db" -e "$1" | tr '\t' ' '; }
fails=0
expect() { # expect <what> <want> <got>
  if [[ "$2" == "$3" ]]; then echo "ok   $1"; else echo "FAIL $1: got '$3', want '$2'"; fails=$((fails + 1)); fi
}

for _ in $(seq 60); do my -e 'SELECT 1' >/dev/null 2>&1 && break; sleep 1; done
my -e "DROP DATABASE IF EXISTS $db; CREATE DATABASE $db"
my "$db" < "$BOINC/db/schema.sql"
my "$db" < "$BOINC/db/constraints.sql"
# Only the columns that matter; sql_mode '' fills the rest with their implicit defaults.
my "$db" <<'SQL'
SET SESSION sql_mode = '';
INSERT INTO app (id, name, user_friendly_name, create_time) VALUES (1, 'pilot', 'pilot', 1);
INSERT INTO user (id, name, email_addr, authenticator, cross_project_id, passwd_hash, create_time)
  VALUES (1, 'u', 'u@nomail.example', 'auth1', 'cpid1', 'x', 1);
INSERT INTO host (id, userid, create_time) VALUES (1, 1, 1);
INSERT INTO workunit (id, name, appid, need_validate, min_quorum, target_nresults, max_error_results,
    max_total_results, max_success_results, transition_time, create_time, batch)
  VALUES (1, 'p-0123456789ab', 1, 1, 1, 1, 1, 1, 1, 2000000000, 1, 1),
         (2, 'p-00000000000a', 1, 1, 1, 1, 1, 1, 1, 2000000000, 1, 1),
         (3, 'p-00000000000b', 1, 1, 1, 1, 1, 1, 1, 2000000000, 1, 1),
         (4, 'p-00000000000c', 1, 1, 1, 1, 1, 1, 1, 2000000000, 1, 1),
         (5, 'p-0000000000a1', 1, 1, 1, 1, 1, 1, 1, 2000000000, 1, 1);
INSERT INTO result (id, workunitid, name, server_state, outcome, validate_state, hostid, userid, appid,
    create_time, sent_time, received_time)
  VALUES (1, 1, 'p-0123456789ab_0', 5, 1, 0, 1, 1, 1, 1, 1, 1),
         (2, 2, 'p-00000000000a_0', 5, 1, 0, 1, 1, 1, 1, 1, 1),
         (3, 3, 'p-00000000000b_0', 5, 1, 0, 1, 1, 1, 1, 1, 1),
         (4, 4, 'p-00000000000c_0', 5, 1, 0, 1, 1, 1, 1, 1, 1);
-- Result 5 ran app version 1, whose record for host 1 has a run of 5 valid results.
INSERT INTO result (id, workunitid, name, server_state, outcome, validate_state, hostid, userid, appid,
    app_version_id, create_time, sent_time, received_time)
  VALUES (5, 5, 'p-0000000000a1_0', 5, 1, 0, 1, 1, 1, 1, 1, 1, 1);
INSERT INTO host_app_version (host_id, app_version_id, consecutive_valid, max_jobs_per_day) VALUES (1, 1, 5, 10);
-- Result 4: claimed by a run that was killed after the claim (and maybe after the totals).
UPDATE result SET opaque = 1 WHERE id = 4;
SQL

proj="$(mktemp -d)"
trap 'rm -rf "$proj"' EXIT
mkdir -p "$proj/credit" "$proj/upload" "$proj/download" "$proj/cgi-bin" # cgi-bin: BOINC's mark of a project directory
cat > "$proj/config.xml" <<XML
<boinc><config>
  <db_name>$db</db_name>
  <db_host>$MYSQL_HOST:$MYSQL_PORT</db_host>
  <db_user>$MYSQL_USER</db_user>
  <db_passwd>$MYSQL_PASSWORD</db_passwd>
  <upload_dir>$proj/upload</upload_dir>
  <download_dir>$proj/download</download_dir>
  <uldl_dir_fanout>1024</uldl_dir_fanout>
</config></boinc>
XML
echo 123.25 > "$proj/credit/p-0123456789ab"
echo 5000 > "$proj/credit/p-00000000000b" # above the cap
echo 77 > "$proj/credit/p-00000000000c"   # its run was interrupted
echo 'withheld model check' > "$proj/credit/p-0000000000a1"
run() { # run <work unit id>, as the bridge does; a hang (a spinning scan) fails
  timeout 60 env BOINC_PROJECT_DIR="$proj" "$here/pilot_validator" --app pilot --one_pass --one_pass_N_WU 1 \
    --min_wu_id "$1" --max_wu_id "$1" --post_assigned_credit --max_granted_credit 1000 \
    --credit_dir "$proj/credit" -d 3 > "$proj/validator.log" 2>&1 \
    || { st=$?; cat "$proj/validator.log"; echo "FAIL the validator on work unit $1 exited $st"; exit 1; }
}

run 2 # no file yet
expect "a run before the file: the result untouched" "0 0" "$(q 'SELECT validate_state, granted_credit FROM result WHERE id = 2')"
expect "its work unit: still to validate, no extra result, no error" "1 1 0 0" \
  "$(q 'SELECT need_validate, target_nresults, error_mask, canonical_resultid FROM workunit WHERE id = 2')"
run 1
expect "no other work unit touched" "0 1" "$(q 'SELECT validate_state, need_validate FROM result r JOIN workunit w ON w.id = r.workunitid WHERE r.id = 3')"
run 3
expect "pilot with its file: valid, granted its credit, claimed" "1 123.25 1 1" \
  "$(q 'SELECT validate_state, granted_credit, (SELECT canonical_resultid FROM workunit WHERE id = 1), opaque FROM result WHERE id = 1')"
expect "its work unit: done, ready to assimilate" "0 1" "$(q 'SELECT need_validate, assimilate_state FROM workunit WHERE id = 1')"
expect "credit above the cap: granted the cap" "1 1000" "$(q 'SELECT validate_state, granted_credit FROM result WHERE id = 3')"
expect "the waiting work unit still untouched" "0 1 1 0" \
  "$(q 'SELECT r.validate_state, w.need_validate, w.target_nresults, w.error_mask FROM result r JOIN workunit w ON w.id = r.workunitid WHERE r.id = 2')"
expect "host and user credited" "1123.25 1123.25" "$(q 'SELECT h.total_credit, u.total_credit FROM host h, user u WHERE h.id = 1 AND u.id = 1')"
run 4
expect "a result an interrupted run claimed: not granted again" "0 0 1" "$(q 'SELECT validate_state, granted_credit, opaque FROM result WHERE id = 4')"
expect "its work unit untouched" "1 0 0" "$(q 'SELECT need_validate, error_mask, canonical_resultid FROM workunit WHERE id = 4')"
expect "totals unchanged by it" "1123.25 1123.25" "$(q 'SELECT h.total_credit, u.total_credit FROM host h, user u WHERE h.id = 1 AND u.id = 1')"
# shellcheck disable=SC2015 # echo does not fail
grep -q 'claimed by an earlier run' "$proj/validator.log" && echo "ok   and the log says so" || { echo "FAIL no log line for the claimed result"; fails=$((fails + 1)); }

run 5
expect "withheld: invalid, nothing granted, claimed" "2 0 1" "$(q 'SELECT validate_state, granted_credit, opaque FROM result WHERE id = 5')"
expect "its work unit: done, no canonical result, not to assimilate" "0 0 0" \
  "$(q 'SELECT need_validate, canonical_resultid, assimilate_state FROM workunit WHERE id = 5')"
expect "the host's run of valid results reset" "0" "$(q 'SELECT consecutive_valid FROM host_app_version WHERE host_id = 1 AND app_version_id = 1')"
expect "totals unchanged by the withheld result" "1123.25 1123.25" "$(q 'SELECT h.total_credit, u.total_credit FROM host h, user u WHERE h.id = 1 AND u.id = 1')"
# shellcheck disable=SC2015 # echo does not fail
grep -q 'credit withheld by the gateway (model check): invalid' "$proj/validator.log" && echo "ok   and the log gives the reason" || { echo "FAIL no log line for the withheld result"; fails=$((fails + 1)); }

echo 0 > "$proj/credit/p-00000000000a" # final at last: 0 (idle)
run 2
expect "a run once the file is there: valid, granted 0" "1 0" "$(q 'SELECT validate_state, granted_credit FROM result WHERE id = 2')"
expect "and its work unit done" "0 2" \
  "$(q 'SELECT need_validate, canonical_resultid FROM workunit WHERE id = 2')"

# ---- pilot_grant_unreported: results their host never reported.
my "$db" <<'SQL'
SET SESSION sql_mode = '';
INSERT INTO app (id, name, user_friendly_name, create_time) VALUES (2, 'other', 'other', 1);
INSERT INTO team (id, userid, name, name_lc, create_time) VALUES (1, 2, 't', 't', 1);
INSERT INTO user (id, name, email_addr, authenticator, cross_project_id, passwd_hash, create_time, teamid)
  VALUES (2, 'u2', 'u2@nomail.example', 'auth2', 'cpid2', 'x', 1, 1);
INSERT INTO host (id, userid, create_time) VALUES (2, 2, 1), (3, 1, 1);
-- As the transitioner leaves a pilot whose result timed out: errored for too many total results.
INSERT INTO workunit (id, name, appid, need_validate, min_quorum, target_nresults, max_error_results,
    max_total_results, max_success_results, transition_time, create_time, batch, error_mask, assimilate_state)
  VALUES (11, 'p-0000000000b1', 1, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 8, 1),
         (12, 'p-0000000000b2', 1, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 8, 1),
         (13, 'p-0000000000b3', 1, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 0, 0),
         (14, 'p-0000000000b4', 1, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 8, 1),
         (15, 'p-0000000000b5', 1, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 8, 1),
         (16, 'p-0000000000b6', 2, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 8, 1),
         (17, 'p-0000000000b7', 1, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 8, 1),
         (18, 'test-by-hand', 1, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 8, 1),
         (19, 'p-0000000000b9', 1, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 8, 1);
-- Result 23 came back (success, waiting for the validator); 24 ran on host 3, which is user 1's now;
-- 27 and 28 are two results of one work unit.
INSERT INTO result (id, workunitid, name, server_state, outcome, validate_state, hostid, userid, appid,
    create_time, sent_time, received_time, app_version_id)
  VALUES (21, 11, 'p-0000000000b1_0', 5, 4, 0, 2, 2, 1, 1, 1000, 0, 1),
         (22, 12, 'p-0000000000b2_0', 5, 7, 0, 2, 2, 1, 1, 1000, 0, 1),
         (23, 13, 'p-0000000000b3_0', 5, 1, 0, 2, 2, 1, 1, 1000, 1, 1),
         (24, 14, 'p-0000000000b4_0', 5, 4, 0, 3, 2, 1, 1, 1000, 0, 1),
         (25, 15, 'p-0000000000b5_0', 5, 4, 0, 2, 2, 1, 1, 1000, 0, 1),
         (26, 16, 'p-0000000000b6_0', 5, 4, 0, 2, 2, 2, 1, 1000, 0, 1),
         (27, 17, 'p-0000000000b7_0', 5, 4, 0, 2, 2, 1, 1, 1000, 0, 1),
         (28, 17, 'p-0000000000b7_1', 5, 4, 0, 2, 2, 1, 1, 1000, 0, 1),
         (29, 18, 'test-by-hand_0', 5, 4, 0, 2, 2, 1, 1, 1000, 0, 1),
         (30, 19, 'p-0000000000b9_0', 5, 4, 0, 2, 2, 1, 1, 1000, 0, 1);
-- As BOINC's timeout left host 2's record for app version 1: quota cut, run of valid results reset.
INSERT INTO host_app_version (host_id, app_version_id, consecutive_valid, max_jobs_per_day) VALUES (2, 1, 0, 3);
SQL
grant() { # grant <result id> <credit> [app] [host]: as the bridge runs it (host 2's results); its exit status
  local st=0
  timeout 60 env BOINC_PROJECT_DIR="$proj" "$here/pilot_grant_unreported" --app "${3:-pilot}" --result_id "$1" \
    --host_id "${4:-2}" --credit "$2" --max_granted_credit 1000 -d 3 > "$proj/grant.log" 2>&1 || st=$?
  echo "$st"
}
totals2() { q 'SELECT h.total_credit, u.total_credit, t.total_credit FROM host h, user u, team t WHERE h.id = 2 AND u.id = 2 AND t.id = 1'; }

expect "no reply: granted" "0" "$(grant 21 250.5)"
expect "the result: valid, granted its credit, claimed" "5 4 1 250.5 1" \
  "$(q 'SELECT server_state, outcome, validate_state, granted_credit, opaque FROM result WHERE id = 21')"
expect "host, user and team credited" "250.5 250.5 250.5" "$(totals2)"
expect "recent averages too" "1 1 1" \
  "$(q 'SELECT h.expavg_credit > 0, u.expavg_credit > 0, t.expavg_credit > 0 FROM host h, user u, team t WHERE h.id = 2 AND u.id = 2 AND t.id = 1')"
expect "its work unit left as the transitioner left it" "0 8 0 1" \
  "$(q 'SELECT need_validate, error_mask, canonical_resultid, assimilate_state FROM workunit WHERE id = 11')"
expect "the host's quota and run of valid results left alone" "0 3" \
  "$(q 'SELECT consecutive_valid, max_jobs_per_day FROM host_app_version WHERE host_id = 2 AND app_version_id = 1')"
expect "a second run: refused" "1" "$(grant 21 250.5)"
expect "totals unchanged by it" "250.5 250.5 250.5" "$(totals2)"
# shellcheck disable=SC2015 # echo does not fail
grep -q 'already validated, granted or claimed' "$proj/grant.log" && echo "ok   and the log says so" || { echo "FAIL no log line for the second run"; fails=$((fails + 1)); }

# The client reports it late after all: the scheduler takes it (sched_result.cpp keeps a late
# result) and writes outcome success, the validate state it read (valid) and no granted credit.
my "$db" -e "UPDATE result SET outcome = 1, received_time = 3000 WHERE id = 21; UPDATE workunit SET need_validate = 1 WHERE id = 11"
echo 250.5 > "$proj/credit/p-0000000000b1"
expect "a late report: not granted again" "1" "$(grant 21 250.5)"
run 11
# shellcheck disable=SC2015 # echo does not fail
grep -q "claimed by an earlier run" "$proj/validator.log" && echo "ok   the validator refused it as claimed" || { echo "FAIL the validator did not refuse the claimed result"; fails=$((fails + 1)); }
expect "nor by the validator" "250.5 250.5 250.5" "$(totals2)"
expect "the result still valid with its credit" "1 250.5" "$(q 'SELECT validate_state, granted_credit FROM result WHERE id = 21')"

expect "client detached: granted" "0" "$(grant 22 10)"
expect "its result valid with its credit" "1 10 1" "$(q 'SELECT validate_state, granted_credit, opaque FROM result WHERE id = 22')"
expect "credit above the cap: granted the cap" "0" "$(grant 25 5000)"
expect "its result" "1 1000" "$(q 'SELECT validate_state, granted_credit FROM result WHERE id = 25')"
expect "totals" "1260.5 1260.5 1260.5" "$(totals2)"
for c in "23 5 came back" "24 5 a host of another user now" "26 5 another app's" "27 5 two results" "29 5 not a pilot's" "30 0 no credit" "30 -1 a negative credit" "30 nan not a number"; do
  read -r id credit what <<< "$c"
  host=2; [[ "$id" == 24 ]] && host=3 # result 24 is host 3's
  expect "$what: refused" "1" "$(grant "$id" "$credit" pilot "$host")"
  expect "$what: nothing changed" "0 0 0" "$(q "SELECT validate_state, granted_credit, opaque FROM result WHERE id = $id")"
done
# The bridge checked the pilot against another host than the result's (BOINC moved the result to a
# host that reported it late): refused.
expect "another host than the one given: refused" "1" "$(grant 30 5 pilot 3)"
expect "another host: nothing changed" "0 0 0" "$(q 'SELECT validate_state, granted_credit, opaque FROM result WHERE id = 30')"
# shellcheck disable=SC2015 # echo does not fail
grep -q 'of another host than the one given' "$proj/grant.log" && echo "ok   and the log says so" || { echo "FAIL no log line for the other host"; fails=$((fails + 1)); }
expect "totals unchanged by the refusals" "1260.5 1260.5 1260.5" "$(totals2)"
expect "and user 1's (host 3's user now)" "1123.25" "$(q 'SELECT total_credit FROM user WHERE id = 1')"

# ---- pilot_grant_unreported: results their host reported as failed.
my "$db" <<'SQL'
SET SESSION sql_mode = '';
INSERT INTO workunit (id, name, appid, need_validate, min_quorum, target_nresults, max_error_results,
    max_total_results, max_success_results, transition_time, create_time, batch, error_mask, assimilate_state)
  VALUES (31, 'p-0000000000c1', 1, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 8, 1),
         (32, 'p-0000000000c2', 1, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 8, 1),
         (33, 'p-0000000000c3', 1, 0, 1, 1, 1, 1, 1, 2000000000, 1, 1, 0, 0);
-- Result 41 as the scheduler writes a task aborted on the host (sched_result.cpp: client error and
-- invalid in one step; exit status 203); 42 a client error left not validated, which BOINC never
-- writes; 43 came back as a success and was marked invalid.
INSERT INTO result (id, workunitid, name, server_state, outcome, validate_state, hostid, userid, appid,
    create_time, sent_time, received_time, app_version_id, exit_status)
  VALUES (41, 31, 'p-0000000000c1_0', 5, 3, 2, 2, 2, 1, 1, 1000, 2000, 1, 203),
         (42, 32, 'p-0000000000c2_0', 5, 3, 0, 2, 2, 1, 1, 1000, 2000, 1, 203),
         (43, 33, 'p-0000000000c3_0', 5, 1, 2, 2, 2, 1, 1, 1000, 2000, 1, 0);
SQL
expect "failed on its host: granted" "0" "$(grant 41 40)"
expect "the result: still a client error, valid, granted its credit, claimed" "5 3 1 40 1" \
  "$(q 'SELECT server_state, outcome, validate_state, granted_credit, opaque FROM result WHERE id = 41')"
expect "host, user and team credited" "1300.5 1300.5 1300.5" "$(totals2)"
expect "its work unit left as the transitioner left it" "0 8 0 1" \
  "$(q 'SELECT need_validate, error_mask, canonical_resultid, assimilate_state FROM workunit WHERE id = 31')"
expect "the host's quota and run of valid results left alone" "0 3" \
  "$(q 'SELECT consecutive_valid, max_jobs_per_day FROM host_app_version WHERE host_id = 2 AND app_version_id = 1')"
# shellcheck disable=SC2015 # echo does not fail
grep -q 'failed on its host; granted' "$proj/grant.log" && echo "ok   and the log says so" || { echo "FAIL no log line for the failed result"; fails=$((fails + 1)); }
expect "a second run on it: refused" "1" "$(grant 41 40)"
expect "a client error that is not invalid: refused" "1" "$(grant 42 5)"
expect "and nothing changed" "0 0 0" "$(q 'SELECT validate_state, granted_credit, opaque FROM result WHERE id = 42')"
expect "came back and invalid: refused" "1" "$(grant 43 5)"
expect "and nothing changed" "2 0 0" "$(q 'SELECT validate_state, granted_credit, opaque FROM result WHERE id = 43')"
expect "came back, credit withheld by the validator: refused" "1" "$(grant 5 5 pilot 1)"
expect "and nothing changed" "1 2 0 1" "$(q 'SELECT outcome, validate_state, granted_credit, opaque FROM result WHERE id = 5')"
# A result paid after it timed out or detached, then reported late as failed: the scheduler writes
# it as a client error and invalid, and keeps its granted credit and its claim.
my "$db" -e "UPDATE result SET outcome = 3, validate_state = 2, received_time = 3000 WHERE id = 22"
expect "paid, then reported late as failed: refused" "1" "$(grant 22 10)"
expect "and its credit kept" "2 10 1" "$(q 'SELECT validate_state, granted_credit, opaque FROM result WHERE id = 22')"
expect "totals unchanged by the refusals" "1300.5 1300.5 1300.5" "$(totals2)"
expect "and user 1's" "1123.25" "$(q 'SELECT total_credit FROM user WHERE id = 1')"

if (( fails )); then
  echo "--- validator log (last pass)"; cat "$proj/validator.log"
  echo "--- grant log (last run)"; cat "$proj/grant.log"
  echo "$fails failure(s)"; exit 1
fi
echo "all passed"
