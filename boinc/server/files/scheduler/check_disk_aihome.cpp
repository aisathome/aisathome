// SPDX-License-Identifier: LGPL-3.0-or-later
// AIs@home's check_disk() for BOINC's scheduler, a modified copy of the stock function in BOINC's
// sched/sched_check.cpp (server release 1.6.3; BOINC is Copyright University of California, LGPL-3.0-or-later).
// It replaces the stock function, whose text is check_disk_stock.cpp beside this file (boinc/server/README.md,
// "The scheduler patch").
//
// The stock check refuses a job when its rsc_disk_bound is more than g_wreq->disk_available, which is
// max_allowable_disk(): the space the host may use ON TOP of what BOINC holds already. A pilot's model (13-14 GB, a
// sticky file) stays on the host after its first task and counts as used, so the next pilot, which needs that same
// file, was refused for want of the space the file already takes: a host got one pilot, ever. Here the job's sticky
// input files that the host reports as present (the client lists its sticky files in every request:
// client/cs_scheduler.cpp, "report sticky files") do not count against the space it needs.

// Bytes of the job's sticky input files the host has (status FILE_PRESENT, same name), from the work unit's
// <file_info>s (as nfiles_on_host() in sched_send.cpp reads them).
static double aihome_sticky_bytes_on_host(WORKUNIT& wu) {
    if (g_request->file_infos.empty()) return 0;
    MIOFILE mf;
    mf.init_buf_read(wu.xml_doc);
    XML_PARSER xp(&mf);
    double n = 0;
    while (!xp.get_tag()) {
        if (!xp.match_tag("file_info")) continue;
        FILE_INFO fi;
        if (fi.parse(xp)) continue;
        if (!fi.sticky) continue;
        for (const FILE_INFO& hf: g_request->file_infos) {
            if (hf.status == FILE_PRESENT && !strcmp(hf.name, fi.name)) {
                n += fi.nbytes;
                break;
            }
        }
    }
    return n;
}

static inline int check_disk(WORKUNIT& wu) {
    double on_host = aihome_sticky_bytes_on_host(wu);
    double needed = wu.rsc_disk_bound - on_host;
    double diff = needed - g_wreq->disk_available;
    if (diff > 0) {
        char message[256];
        sprintf(message,
            "%s needs %0.2fMB more disk space.  You currently have %0.2f MB available and it needs %0.2f MB.",
            find_user_friendly_name(wu.appid),
            diff/MEGA, g_wreq->disk_available/MEGA, needed/MEGA
        );
        add_no_work_message(message);

        // Always logged, not only with debug_send_job, once per request: the cgi scheduler is one process per
        // request, and a request weighs every job in the shared memory against the same disk.
        static bool aihome_logged = false;
        if (!aihome_logged) {
            aihome_logged = true;
            log_messages.printf(MSG_NORMAL,
                "[aihome_disk] [HOST#%lu] [WU#%lu %s] needs %0.0f MB, %0.0f MB available, %0.0f MB of its sticky files on the host\n",
                g_reply->host.id, wu.id, wu.name, needed/MEGA, g_wreq->disk_available/MEGA, on_host/MEGA
            );
        }
        g_wreq->disk.set_insufficient(diff);
        return INFEASIBLE_DISK;
    }
    return 0;
}
