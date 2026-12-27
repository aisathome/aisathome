// SPDX-License-Identifier: Apache-2.0
//
// Grants a pilot's final credit to its result when it did not come back as a success: the host
// never reported it, because the result timed out (outcome NO_REPLY: the computer went away,
// rebooted into another system, died) or the client detached (CLIENT_DETACHED); or the host reported
// it as failed (CLIENT_ERROR: the task crashed, or was aborted on the host or by the project). The
// pilot served the gateway before that, and the gateway's ledger holds its final credit; BOINC's
// validator framework never looks at such a result (it validates only results that came back as a
// success), so without this the volunteer gets nothing in BOINC for work the gateway counted.
//
// The two kinds differ in the validate state BOINC leaves them with, and each is taken only in its
// own: a result never reported is not validated (INIT); one reported as failed the scheduler writes
// as invalid in the same step as the error (sched/sched_result.cpp, handle_results). A result that
// came back as a success is never taken, whatever its validate state, so a result the validator
// marked invalid for withheld credit stays as it is.
//
// The bridge runs it on one result, once the gateway's credit for that pilot is final, more than 0
// and not withheld, and the gateway's pilot was bound to the result's host and user
// (boinc/docs/bridge.md, "The bridge"):
//
//   pilot_grant_unreported --app pilot --result_id N --host_id H --credit 123.25 --max_granted_credit 150000
//
// H is the BOINC host the bridge checked the pilot against. BOINC moves a result to another host of
// the same user when that host reports it late (sched/sched_result.cpp), so the program takes the
// result only while it is still H's, in its checks and in the claim.
//
// It grants through BOINC's own grant_credit (sched/credit.cpp), as the validator framework does
// for a valid result: the user's, team's and host's total and recent average credit, and the
// per-app credit with <credit_by_app>, so the project's statistics export (db_dump) and the sites
// that read it count it as any other credit. The result is then written as valid, with that granted
// credit; its work unit is left as the transitioner left it (errored for lack of a result, never
// assimilated). The host keeps what BOINC's timeout or the error did to it (its quota and run of
// valid results): it did not finish the task.
//
// At most once, as the validator: it claims the result first, in one conditional statement
// (opaque from 0 to 1, only while the result is over in one of the two states above and granted
// nothing), then grants, then writes the result. A run that finds it claimed grants nothing; a run
// killed after the claim leaves it claimed and not valid, which the bridge never runs again on and
// reports for a person to check the totals. A client that reports a timed-out result after this run
// finds it over: BOINC takes the late report, keeps the result's validate state (valid) and granted
// credit, and never validates it (its work unit has an error), so nothing is granted twice. When
// that late report is of a failure, BOINC writes the paid result as a client error and invalid
// again, with its credit and claim kept: it is refused here for its granted credit. A result
// reported as failed is never taken again by the scheduler (a second report is ignored).
//
// It refuses, changing nothing, any other result: one that came back as a success, was validated,
// granted or claimed; of another app; of another host than --host_id; of a work unit that is not a pilot's or has more than one result; one
// whose host now belongs to another user than the result's; and a credit that is not a positive
// finite number.

#include <cerrno>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>

#include "boinc_db.h"
#include "credit.h"
#include "error_numbers.h"
#include "pilot_name.h"
#include "sched_config.h"
#include "sched_msgs.h"
#include "sched_util.h"

static void usage(const char* name) {
    fprintf(stderr,
        "Usage: %s --app NAME --result_id N --host_id H --credit X --max_granted_credit X [-d LEVEL]\n"
        "Grants a pilot's final credit (X, capped) to its result that the host never reported,\n"
        "or reported as failed, while the result is still host H's.\n"
        "Run in the project directory; the bridge runs it (boinc/README.md).\n",
        name);
}

static bool parse_number(const char* s, double& v) {
    char* end;
    errno = 0;
    v = strtod(s, &end);
    return end != s && *end == 0 && !errno && std::isfinite(v);
}

// grantable reports whether BOINC holds the result in a state this program takes: over and never
// reported (no reply or client detached, not validated), or over and reported as failed (client
// error, which the scheduler writes as invalid). The claim in main repeats this test in SQL.
static bool grantable(const RESULT& r) {
    if (r.server_state != RESULT_SERVER_STATE_OVER) return false;
    switch (r.outcome) {
    case RESULT_OUTCOME_NO_REPLY:
    case RESULT_OUTCOME_CLIENT_DETACHED:
        return r.validate_state == VALIDATE_STATE_INIT;
    case RESULT_OUTCOME_CLIENT_ERROR:
        return r.validate_state == VALIDATE_STATE_INVALID;
    }
    return false;
}

int main(int argc, char** argv) {
    const char* app_name = NULL;
    DB_ID_TYPE result_id = 0, host_id = 0;
    double credit = -1, max_granted_credit = 0;
    for (int i = 1; i < argc; i++) {
        bool last = i + 1 >= argc;
        if (is_arg(argv[i], "app") && !last) {
            app_name = argv[++i];
        } else if (is_arg(argv[i], "result_id") && !last) {
            char* end;
            result_id = strtoul(argv[++i], &end, 10);
            if (*end) result_id = 0;
        } else if (is_arg(argv[i], "host_id") && !last) {
            char* end;
            host_id = strtoul(argv[++i], &end, 10);
            if (*end) host_id = 0;
        } else if (is_arg(argv[i], "credit") && !last) {
            if (!parse_number(argv[++i], credit)) credit = -1;
        } else if (is_arg(argv[i], "max_granted_credit") && !last) {
            if (!parse_number(argv[++i], max_granted_credit)) max_granted_credit = 0;
        } else if (is_arg(argv[i], "d") && !last) {
            log_messages.set_debug_level(atoi(argv[++i]));
        } else {
            usage(argv[0]);
            return 2;
        }
    }
    if (!app_name || !result_id || !host_id || max_granted_credit <= 0) {
        usage(argv[0]);
        return 2;
    }
    if (!(credit > 0)) {
        log_messages.printf(MSG_CRITICAL, "[RESULT#%lu] no credit to grant (--credit must be more than 0)\n", result_id);
        return 1;
    }
    if (credit > max_granted_credit) credit = max_granted_credit;

    int retval = config.parse_file();
    if (retval) {
        log_messages.printf(MSG_CRITICAL, "can't parse config.xml: %s\n", boincerror(retval));
        return 1;
    }
    retval = boinc_db.open(config.db_name, config.db_host, config.db_user, config.db_passwd);
    if (retval) {
        log_messages.printf(MSG_CRITICAL, "boinc_db.open failed: %s\n", boinc_db.error_string());
        return 1;
    }

    char buf[512], name[256];
    strncpy(name, app_name, sizeof(name) - 1);
    name[sizeof(name) - 1] = 0;
    escape_string(name, sizeof(name));
    DB_APP app;
    snprintf(buf, sizeof(buf), "where name='%s'", name);
    if ((retval = app.lookup(buf))) {
        log_messages.printf(MSG_CRITICAL, "no app %s: %s\n", app_name, boincerror(retval));
        return 1;
    }
    DB_RESULT result;
    if ((retval = result.lookup_id(result_id))) {
        log_messages.printf(MSG_CRITICAL, "[RESULT#%lu] lookup failed: %s\n", result_id, boincerror(retval));
        return 1;
    }
    DB_WORKUNIT wu;
    if ((retval = wu.lookup_id(result.workunitid))) {
        log_messages.printf(MSG_CRITICAL, "[RESULT#%lu] lookup of its work unit failed: %s\n", result.id, boincerror(retval));
        return 1;
    }
    const char* refuse = NULL;
    long nresults = 0;
    snprintf(buf, sizeof(buf), "where workunitid=%lu", wu.id);
    if (result.appid != app.id || wu.appid != app.id) {
        refuse = "not of this app";
    } else if (!pilot_name(wu.name)) {
        refuse = "not a pilot's work unit";
    } else if (result.granted_credit != 0 || result.opaque != 0 || result.validate_state == VALIDATE_STATE_VALID) {
        refuse = "already validated, granted or claimed";
    } else if (!grantable(result)) {
        refuse = "not a result its host never reported or reported as failed";
    } else if (!result.hostid || !result.userid) {
        refuse = "no host or user";
    } else if (result.hostid != host_id) {
        refuse = "of another host than the one given";
    } else if ((retval = result.count(nresults, buf)) || nresults != 1 || wu.canonical_resultid) {
        refuse = "its work unit does not have exactly one result";
    }
    if (refuse) {
        log_messages.printf(MSG_CRITICAL, "[RESULT#%lu %s] %s: nothing granted\n", result.id, result.name, refuse);
        return 1;
    }
    DB_HOST host;
    if ((retval = host.lookup_id(result.hostid))) {
        log_messages.printf(MSG_CRITICAL, "[RESULT#%lu %s] lookup of host %lu failed: %s\n", result.id, result.name,
            result.hostid, boincerror(retval));
        return 1;
    }
    if (host.userid != result.userid) {
        // grant_credit credits the host's user: not the one the pilot ran for.
        log_messages.printf(MSG_CRITICAL, "[RESULT#%lu %s] host %lu belongs to another user now: nothing granted\n",
            result.id, result.name, host.id);
        return 1;
    }

    // The claim: one statement that also checks the state and the host again, so a late report or
    // another run in between wins and nothing is granted.
    snprintf(buf, sizeof(buf),
        "opaque=0 and hostid=%lu and server_state=%d and granted_credit=0 and "
        "((outcome in (%d, %d) and validate_state=%d) or (outcome=%d and validate_state=%d))",
        host_id, RESULT_SERVER_STATE_OVER, RESULT_OUTCOME_NO_REPLY, RESULT_OUTCOME_CLIENT_DETACHED, VALIDATE_STATE_INIT,
        RESULT_OUTCOME_CLIENT_ERROR, VALIDATE_STATE_INVALID);
    retval = result.update_field("opaque=1", buf);
    if (retval || result.affected_rows() != 1) {
        log_messages.printf(MSG_CRITICAL, "[RESULT#%lu %s] cannot claim it (%s): nothing granted\n", result.id, result.name,
            retval ? boincerror(retval) : "claimed by another run, or its state changed");
        return 1;
    }

    HOST host_initial = host;
    retval = grant_credit(host, result.sent_time, credit);
    if (retval) {
        log_messages.printf(MSG_CRITICAL,
            "[RESULT#%lu %s] grant_credit failed after the claim: %s (check the user, team and host totals by hand)\n",
            result.id, result.name, boincerror(retval));
        return 1;
    }
    // A partial grant (the user and team totals written, the host's or the per-app ones not) must not
    // look complete: the result stays claimed and not valid, which the bridge reports as stuck and
    // never runs again, so the missing totals are fixed by hand.
    bool partial = false;
    if ((retval = host.update_diff_validator(host_initial))) {
        log_messages.printf(MSG_CRITICAL, "[RESULT#%lu %s] host %lu update failed: %s (check its totals by hand)\n",
            result.id, result.name, host.id, boincerror(retval));
        partial = true;
    }
    if (config.credit_by_app && (retval = grant_credit_by_app(result, credit))) {
        log_messages.printf(MSG_CRITICAL, "[RESULT#%lu %s] grant_credit_by_app failed: %s (check the per-app totals by hand)\n",
            result.id, result.name, boincerror(retval));
        partial = true;
    }
    if (partial) {
        log_messages.printf(MSG_CRITICAL,
            "[RESULT#%lu %s] granted %f only in part: left claimed and not valid, so it is never run again\n",
            result.id, result.name, credit);
        return 1;
    }
    snprintf(buf, sizeof(buf), "granted_credit=%.15e, validate_state=%d", credit, VALIDATE_STATE_VALID);
    retval = result.update_field(buf, "opaque=1");
    if (retval || result.affected_rows() != 1) {
        log_messages.printf(MSG_CRITICAL,
            "[RESULT#%lu %s] granted %f, but writing the result failed: %s (it stays claimed; check by hand)\n",
            result.id, result.name, credit, retval ? boincerror(retval) : "not found");
        return 1;
    }
    log_messages.printf(MSG_NORMAL, "[RESULT#%lu %s] %s; granted %f credit [HOST#%lu]\n", result.id, result.name,
        result.outcome == RESULT_OUTCOME_CLIENT_ERROR ? "failed on its host" : "never reported", credit, host.id);
    return 0;
}
