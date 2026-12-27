# The validator (`validator/`)

Part of [BOINC pilot app](../README.md).

BOINC grants a result's credit through the app's validator. The pilot's (`pilot_validator.cpp`) is
BOINC's validator framework (`sched/validator.cpp`) with its own `check_set` and `check_pair`, the
framework's lower-level interface: `check_set` reads `<credit_dir>/<work unit name>`, the file the
bridge writes once the gateway's credit is final, into the result's claimed credit and makes the
result canonical and valid; with `--post_assigned_credit` BOINC grants exactly that, capped by
`--max_granted_credit`. A file that says `withheld` (the gateway withheld the credit) makes the
result invalid instead (below).

**It never runs as a daemon.** The bridge runs it on one work unit right after writing that work
unit's file:

```sh
pilot_validator --app pilot --one_pass --one_pass_N_WU 1 --min_wu_id N --max_wu_id N \
  --post_assigned_credit --max_granted_credit 150000 --credit_dir /home/boincadm/project/credit
```

The gateway holds credit for hours after a pilot ends, and BOINC's framework cannot wait on a work
unit with one result. If a pass finds no canonical result (the usual "transient error, try later"),
it marks the result inconclusive, raises the work unit's `target_nresults` and transitions it at
once: with `max_total_results` 1 that errors the work unit, and the transitioner never asks again for
an inconclusive result. If `check_set` returns an error instead, the work unit is left as it was,
but a daemon's scan reads the same work unit again at once and spins (measured: about 4,300 passes a
second). Run on one work unit, a run without the file ends and leaves the work unit as it was, so
the work unit simply keeps waiting with `need_validate` set until the bridge has its credit. Do not
start the stock validator daemon for the pilot app.

- **At most once.** The framework writes the credit (user, team and host totals), the result and
  the work unit in separate statements, so a run killed in between, run again, would grant again.
  `check_set` therefore claims the result first, in one conditional statement (`result.opaque`
  from 0 to 1; the framework writes the result back with it). A run that finds the result claimed
  grants nothing and logs it, and the bridge never runs the validator again on a claimed result
  that still waits: a person checks whether the interrupted run reached the totals. A run killed
  after writing the result but before the work unit leaves the work unit without its canonical
  result (the credit is right; the work unit is not assimilated): also for a person.
- A file holding 0 (an idle pilot) is valid with no credit.
- A file holding `withheld`, optionally with a space and a reason (one line of printable ASCII), is
  **invalid**: claimed like a grant, nothing granted, no canonical result. The framework then runs
  BOINC's `is_invalid` on the host (its run of valid results, `consecutive_valid`, starts again at 0,
  and a job a day above `daily_result_quota` is taken back), writes the result as invalid and
  transitions the work unit, which errors for lack of another result (`max_total_results` 1): no
  second result is made. The log line gives the reason.
- A file that is neither one non-negative number nor `withheld` is an error, logged: the result waits
  (the bridge's to fix) instead of losing its credit.
- A work unit that is not a pilot's (its name is not `p-` and 12 hex digits), such as a test work unit made by
  hand: valid with no credit.
- A second result of a work unit (there should never be one) is invalid, so a pilot never earns
  twice.

### Results never reported, or failed (`pilot_grant_unreported`)

BOINC's validator framework looks only at results that came back as a success. When a host goes
away after its pilot served (the computer died, was rebooted into another system, or its client
detached), the transitioner times the result out at its deadline (outcome no reply; the client's
detach: client detached), errors the work unit for lack of another result, and BOINC grants nothing,
although the gateway counted the work. The same holds when the task ends on the host without a
success after its pilot served (it crashed, the volunteer aborted it, or the project cancelled it):
the client reports it, and the scheduler writes the result as a client error and, in the same step,
as invalid (`sched/sched_result.cpp`, `handle_results`). `pilot_grant_unreported`, built beside the
validator, grants such a result the gateway's final credit. The bridge runs it on one result:

```sh
pilot_grant_unreported --app pilot --result_id N --host_id H --credit 123.25 --max_granted_credit 150000
```

`H` is the BOINC host the bridge checked the pilot against: BOINC moves a result to another host of
the same user that reports it late, and the program takes the result only while it is still `H`'s.

- **BOINC's own credit path.** It grants with BOINC's `grant_credit` (and `grant_credit_by_app`
  with `<credit_by_app>`), as the framework does for a valid result: the host's, user's and team's
  total and recent average credit, so `db_dump`'s statistics export and the sites that read it
  count it as any other credit. The result is then valid with that granted credit (its status stays
  "Timed out - no response", "Abandoned", or the error BOINC showed, "Error while computing" or
  "Aborted"); the work unit stays as the transitioner left it. The host keeps what BOINC's timeout
  or the error did to it (its daily quota lowered, its run of valid results reset): it did not
  finish the task. The bridge itself still never writes the database.
- **Two states, nothing else.** It takes a result that is over with no reply or detached and not
  validated, or over with a client error and invalid. A result that came back as a success is never
  taken, whatever its validate state: one the validator marked invalid for withheld credit stays
  invalid, and credit the gateway withholds or still holds is never passed to the program at all.
- **At most once.** It claims the result first in one conditional statement (`result.opaque` 0 to 1,
  only while it is in one of those two states and granted nothing), then grants, then writes the
  result. A second run, or one after a late report, finds it claimed or changed and grants nothing.
  A client that reports a timed-out task after the grant: BOINC's scheduler takes the late result
  and writes it as a success, keeping its validate state (valid) and granted credit, and the
  transitioner never asks for validation again (the work unit has an error); a validator run on it
  anyway finds it claimed. A late report of a failure makes the paid result invalid again, with
  its credit and claim kept: the program refuses it for its credit, and the bridge does not list a
  result with granted credit. A result reported as failed is never reported again: the scheduler
  ignores a second report of it. A run killed after the claim leaves it claimed and not valid, which
  the bridge reports for a person and never runs again.
- **Refused**, changing nothing: a result that came back as a success, was validated, granted or
  claimed; of another app; of another host than `--host_id`; of a work unit that is not a pilot's
  or has more than one result; one whose host now belongs to another user than the result's
  (`grant_credit` credits the host's user); and a credit that is not more than 0. The credit is
  capped by `--max_granted_credit`.

The alternatives were worse: the bridge writing the totals itself would make it a database writer
and copy BOINC's averaging; turning the result into a success so that the validator takes it would
rewrite what BOINC saw, and the transitioner has already errored its work unit.

It is built against the BOINC server source the project runs, with its `lib/`, `db/` and `sched/`
libraries built and `svn_version.h` generated, and rebuilt with every server upgrade:

```sh
make -C boinc/validator BOINC=/path/to/boinc test   # pilot_validator, pilot_grant_unreported, then the check_set fixture test
BOINC=/path/to/boinc MYSQL_HOST=127.0.0.1 MYSQL_USER=root MYSQL_PASSWORD=... \
  boinc/validator/integration_test.sh               # in BOINC's framework, against MariaDB
```

CI builds it against server release 1.6.3 (`server_release/1.6/1.6.3`) and runs both: the
integration test loads BOINC's own schema, runs the validator on one work unit at a time as the
bridge does, and checks the grant, the cap, the host and user totals, that a work unit without its
file is left exactly as it was, that a result an interrupted run claimed is not granted again, and
that a withheld result is invalid with nothing granted, its work unit done and the host's run of
valid results reset; and that `pilot_grant_unreported` grants a timed-out or detached result once to
its host, user and team (capped), leaves the host's quota alone, refuses each case above, and that a
late report after the grant is granted nothing more, by it or by the validator.
