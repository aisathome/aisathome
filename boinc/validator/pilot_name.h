// SPDX-License-Identifier: Apache-2.0
//
// What the pilot app's BOINC programs (pilot_validator, pilot_grant_unreported) take for a pilot's
// work unit.

#ifndef AISATHOME_PILOT_NAME_H
#define AISATHOME_PILOT_NAME_H

#include <cstring>

// pilot_name reports whether a work unit's name is a pilot's ("p-" and 12 lower-case hex digits).
// The work unit's name, not its result's: the transitioner names a result "<work unit>_<n>", but the
// scheduler names one it makes for assigned work (create_work --target_host, the bridge's chat
// pilots) "<work unit>_<pid>_<time>_<seq>" (sched/sched_assign.cpp, send_assigned_job).
inline bool pilot_name(const char* wu) {
    size_t n = strlen(wu);
    if (n != 14 || strncmp(wu, "p-", 2) != 0) return false;
    for (size_t i = 2; i < n; i++) {
        char c = wu[i];
        if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) return false;
    }
    return true;
}

#endif
