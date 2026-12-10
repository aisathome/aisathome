// SPDX-License-Identifier: Apache-2.0
//
// check_set and check_pair of the pilot validator against credit files: a pilot's file makes its
// result canonical and valid with that claimed credit; a file saying "withheld" makes it invalid,
// with no canonical result; no file yet, or a file that is neither, is an error that changes
// nothing (the framework then leaves the work unit for its next scan); a work unit that is not a
// pilot's is valid with no credit; a second result is never valid.

#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <vector>

#include "boinc_db.h"
#include "error_numbers.h"
#include "validate_util2.h"

int validate_handler_init(int argc, char** argv);
extern int (*claim_result)(DB_ID_TYPE);

// The claim without a database: results claimed so far, by id.
static std::vector<DB_ID_TYPE> claimed;
static int fake_claim(DB_ID_TYPE id) {
    for (DB_ID_TYPE c : claimed) {
        if (c == id) return ERR_DB_NOT_UNIQUE;
    }
    claimed.push_back(id);
    return 0;
}

static int failures = 0;
static std::string dir;

static void put(const char* name, const char* content) {
    FILE* f = fopen((dir + "/" + name).c_str(), "w");
    fputs(content, f);
    fclose(f);
}

static RESULT result(DB_ID_TYPE id, const char* name) {
    RESULT r;
    r.clear();
    r.id = id;
    strncpy(r.name, name, sizeof(r.name) - 1);
    r.validate_state = VALIDATE_STATE_INIT;
    r.claimed_credit = -1;
    return r;
}

static void fail(const char* what, const char* name) {
    printf("FAIL %s: %s\n", name, what);
    failures++;
}

// One result: wait (error, nothing changed) or canonical and valid with the credit.
static DB_ID_TYPE next_id = 100;

// workunit: the work unit named wu_name, or, without one, the result name's up to its last '_' (as the
// transitioner names results).
static WORKUNIT workunit(const char* result_name, const char* wu_name = NULL) {
    WORKUNIT wu;
    wu.clear();
    std::string n = wu_name ? wu_name : result_name;
    if (!wu_name) n = n.substr(0, n.rfind('_'));
    strncpy(wu.name, n.c_str(), sizeof(wu.name) - 1);
    return wu;
}

static void check(const char* name, bool wait, double credit, const char* wu_name = NULL) {
    std::vector<RESULT> rs{result(next_id++, name)};
    WORKUNIT wu = workunit(name, wu_name);
    DB_ID_TYPE canonical = 99;
    double dummy = 0;
    bool retry = true;
    int ret = check_set(rs, wu, canonical, dummy, retry);
    if (retry) fail("asked for a retry (the framework would mark it inconclusive)", name);
    if (wait) {
        if (ret == 0) fail("no error while waiting", name);
        if (canonical != 0 || rs[0].validate_state != VALIDATE_STATE_INIT || rs[0].claimed_credit != -1 || rs[0].opaque != 0)
            fail("changed the result while waiting", name);
    } else {
        if (ret != 0) fail("an error", name);
        if (canonical != rs[0].id || rs[0].validate_state != VALIDATE_STATE_VALID || rs[0].claimed_credit != credit ||
            rs[0].opaque != 1) {
            printf("    canonical %lu, state %d, credit %f (want %f)\n", (unsigned long)canonical,
                rs[0].validate_state, rs[0].claimed_credit, credit);
            fail("not canonical and valid with the credit", name);
        }
    }
    if (failures == 0) printf("ok   %s\n", name);
}

// One result whose credit the gateway withheld: claimed, invalid, no canonical result, no credit.
static void check_withheld(const char* name, const char* wu_name = NULL) {
    std::vector<RESULT> rs{result(next_id++, name), result(next_id++, name)};
    WORKUNIT wu = workunit(name, wu_name);
    DB_ID_TYPE canonical = 99;
    double dummy = 0;
    bool retry = true;
    int ret = check_set(rs, wu, canonical, dummy, retry);
    if (retry) fail("asked for a retry", name);
    if (ret != 0) fail("an error", name);
    if (canonical != 0 || rs[0].validate_state != VALIDATE_STATE_INVALID || rs[0].claimed_credit != 0 || rs[0].opaque != 1 ||
        rs[1].validate_state != VALIDATE_STATE_INVALID) {
        printf("    canonical %lu, state %d, credit %f, opaque %d\n", (unsigned long)canonical, rs[0].validate_state,
            rs[0].claimed_credit, (int)rs[0].opaque);
        fail("withheld: not claimed and invalid without a canonical result", name);
    }
    if (failures == 0) printf("ok   %s (withheld)\n", name);
}

int main() {
    char tmpl[] = "/tmp/pilot-validator-XXXXXX";
    if (!mkdtemp(tmpl)) return 2;
    dir = tmpl;

    claim_result = fake_claim;
    const char* noarg[] = {"pilot_validator", NULL};
    if (validate_handler_init(1, (char**)noarg) == 0) fail("started without --credit_dir", "init");
    const char* args[] = {"pilot_validator", "--credit_dir", dir.c_str(), NULL};
    if (validate_handler_init(3, (char**)args) != 0) {
        printf("FAIL: --credit_dir refused\n");
        return 1;
    }

    put("p-0123456789ab", "1234.5\n");
    put("p-00000000000a", "0\n");
    put("p-00000000000b", "-3\n");
    put("p-00000000000c", "lots\n");
    put("p-00000000000d", "12 13\n");
    put("p-00000000000e", "nan\n");
    put("p-00000000000f", "");
    put("p-0000000000a1", "withheld model check\n");
    put("p-0000000000a2", "withheld\n");
    put("p-0000000000a3", "withheld guard: download-and-execute");
    put("p-0000000000a4", "withheldx\n");
    put("p-0000000000a5", "withheld \x01\n");
    put("p-0000000000a6", "withheld a\nb\n");
    put("p-0000000000a7", "0 withheld\n");

    check("p-0123456789ab_0", false, 1234.5);
    check("p-00000000000a_0", false, 0);        // idle (or a bridge from before "withheld"): valid, 0
    check("p-000000000001_0", true, 0);         // no file yet
    check("p-00000000000b_0", true, 0);         // negative
    check("p-00000000000c_0", true, 0);         // not a number
    check("p-00000000000d_0", true, 0);         // two numbers
    check("p-00000000000e_0", true, 0);         // not finite
    check("p-00000000000f_0", true, 0);         // empty
    check("p-test-20261118152746_0", false, 0); // a test work unit made by hand
    check("p-0123456789AB_0", false, 0);        // not a pilot's name
    check_withheld("p-0000000000a1_0");          // withheld, with a reason
    check_withheld("p-0000000000a2_0");          // withheld, no reason
    check_withheld("p-0000000000a3_0");          // no newline at the end
    check("p-0000000000a4_0", true, 0);         // not the word
    check("p-0000000000a5_0", true, 0);         // a control character in the reason
    check("p-0000000000a6_0", true, 0);         // two lines
    check("p-0000000000a7_0", true, 0);         // a number, then more
    // Assigned work (a chat pilot): the scheduler names the result "<work unit>_<pid>_<time>_<seq>".
    check("p-0123456789ab_4242_1765400000_0", false, 1234.5, "p-0123456789ab");
    check_withheld("p-0000000000a1_4242_1765400000_1", "p-0000000000a1");
    check("p-000000000001_4242_1765400000_2", true, 0, "p-000000000001"); // no file yet

    // A result an earlier, interrupted run claimed: nothing granted, nothing changed.
    {
        std::vector<RESULT> rs{result(500, "p-0123456789ab_0")};
        claimed.push_back(500);
        WORKUNIT w = workunit("p-0123456789ab_0");
        DB_ID_TYPE c = 0;
        double d;
        bool rt;
        if (check_set(rs, w, c, d, rt) != ERR_DB_NOT_UNIQUE || c != 0 || rs[0].validate_state != VALIDATE_STATE_INIT ||
            rs[0].claimed_credit != -1)
            fail("an already claimed result was granted again", "claimed");
        else
            printf("ok   claimed by an earlier run\n");
    }

    // Two results (there should never be): the first is canonical, the second invalid.
    std::vector<RESULT> two{result(1, "p-0123456789ab_0"), result(2, "p-0123456789ab_1")};
    WORKUNIT wu = workunit("p-0123456789ab_0");
    DB_ID_TYPE canonical = 0;
    double dummy;
    bool retry;
    if (check_set(two, wu, canonical, dummy, retry) != 0 || canonical != 1 ||
        two[0].validate_state != VALIDATE_STATE_VALID || two[1].validate_state != VALIDATE_STATE_INVALID)
        fail("the second result is not invalid", "two results");
    // A straggler after the canonical result: never valid.
    RESULT late = result(3, "p-0123456789ab_2");
    check_pair(late, two[0], retry);
    if (late.validate_state != VALIDATE_STATE_INVALID || retry) fail("a straggler was not invalid", "check_pair");

    char cmd[256];
    snprintf(cmd, sizeof(cmd), "rm -rf %s", dir.c_str());
    if (system(cmd)) {}
    if (failures) {
        printf("%d failure(s)\n", failures);
        return 1;
    }
    printf("all passed\n");
    return 0;
}
