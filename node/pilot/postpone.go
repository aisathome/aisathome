// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// A card below the speed floor, or whose memory other programs hold (gpumem.go), is not a computation
// error. The pilot asks the BOINC client to postpone the task instead, as boinc_temporary_exit
// (api/boinc_api.cpp) does: a file in the task's slot folder with the delay in seconds and the reason,
// then an exit with code 0. The client then shows "Postponed: <reason>",
// gives the GPU to other projects and fetches no GPU work from this one until the delay is over
// (client/app_control.cpp, handle_temporary_exit; client/work_fetch.cpp, has_deferred_job). It removes the
// file when it starts the task again (client/app_start.cpp).
//
// Linux: the stock wrapper ends with the pilot (checkpoint: its one task done) and leaves its own finish
// file; the Linux client looks for the postponement first. A client that restarts meanwhile takes the
// finish file's code 0, and postpones again. When the delay is over the wrapper, whose checkpoint says that
// its one task is done, ends without running the pilot again: the task completes, and the next one tests
// the card.
//
// Windows: the client looks for the finish file first and takes a task with one as done, and the wrapper
// writes it once the pilot has exited (samples/wrapper/wrapper.cpp: task.poll, then write_checkpoint and
// boinc_finish). Only an exit with code 0 and no finish file gets to the postponement (handle_exited_app,
// STATUS_SUCCESS: "if another process killed the app, it looks like exit(0)"). So the pilot ends the wrapper
// itself, with code 0 (TerminateProcess, as the wrapper ends its own tasks), before it exits: the wrapper
// writes no finish file, and its checkpoint still says that its task is not done (wrapper_checkpoint.txt,
// "0 ..."). When the delay is over the client starts the wrapper again, which runs the pilot again: that
// pilot tests the card, since the refusal is forgotten by then. Started sooner (the client restarts, or
// another GPU task ends the delay), the pilot refuses at once and postpones the task for the time left.
// The wrapper is ended only while it is the pilot's parent still (parent_windows.go keeps its pid from
// naming another process) and its program is a wrapper's beside the pilot's (endWrapper); otherwise, or when ending it
// fails, the refusal stays an error. Read in BOINC's source: the client at server release 1.6.3 and
// client releases 7.24.1 and 8.2.9 (the same handle_exited_app), wrapper 26019 (the one the Windows app
// versions ship); node/cmd/aisathome-node, wrapper_windows_test.go, runs the real wrapper.
//
// A task that served before is not postponed on either: it ends now, for its credit.
const (
	temporaryExitFile = "boinc_temporary_exit" // lib/app_ipc.h, TEMPORARY_EXIT_FILE
	postponeMax       = 24 * time.Hour         // a longer delay is 5 minutes to the client
	postponeReasonMax = 200                    // the client reads a line of at most 255 bytes
)

// canPostpone: the client here takes a postponement from a task (Linux, and Windows when the pilot ends
// the wrapper first: endsWrapper).
var (
	canPostpone = runtime.GOOS == "linux" || runtime.GOOS == "windows"
	endsWrapper = runtime.GOOS == "windows"
)

// refuse ends a pilot that cannot use its card now, for f (refusal.go): it postpones the task until f.until
// and a minute where it can, writes the summary and logs the volunteer's message for what it did, and returns
// the exit code: 0 when postponed, else engineExitCode's. A task that served before is not postponed: it ends
// now, for its credit. The summary is written before the wrapper is ended (Windows), after which the client
// may end the pilot at any time; when that fails it is written again.
func (r *pilotRun) refuse(f refusal, sum Summary) int { return r.refuseOr(f, sum, true) }

// refuseOr is refuse, postponing only when postpone is set: a pilot that connected has ended its
// credential with its close reason, and a task run again could not connect.
func (r *pilotRun) refuseOr(f refusal, sum Summary, postpone bool) int {
	served := servedBefore(r.o)
	tell := func(how outcome) {
		msg := f.message(how)
		sum.Error = msg
		r.log.Error("pilot cannot serve", append([]any{"reason", sum.Reason, "err", msg}, f.detail...)...)
		writeSummary(r.o.Summary, sum, r.log)
	}
	ended := func() int {
		if served {
			tell(endedServed)
		} else {
			tell(endedError)
		}
		return engineExitCode(served)
	}
	if served || !postpone || !canPostpone || r.o.Checkpoint == "" { // no checkpoint file: run by hand, not in a slot
		return ended()
	}
	wrapper := 0
	if endsWrapper {
		if wrapper = r.d.Parent(); wrapper == 0 || wrapper != r.parent {
			r.log.Warn("cannot postpone the task: the wrapper is gone")
			return ended()
		}
	}
	path := filepath.Join(filepath.Dir(r.o.Checkpoint), temporaryExitFile)
	// A minute more, so that a remembered refusal is forgotten when the next task runs.
	delay := min(max(f.until.Sub(r.d.Now()), 0)+time.Minute, postponeMax)
	reason := postponeReason(f.postponeReason())
	if err := os.WriteFile(path, fmt.Appendf(nil, "%d\n%s\n", int(delay/time.Second), reason), 0o644); err != nil {
		r.log.Warn("cannot ask the BOINC client to postpone the task", "err", pathless(err))
		os.Remove(path) // half a file is no reason
		return ended()
	}
	tell(postponed)
	if endsWrapper {
		if err := r.d.endWrapper(wrapper); err != nil {
			// The wrapper runs on, and writes its finish file after the pilot: the client would take the
			// task as done, and never read the postponement.
			r.log.Warn("cannot end the wrapper to postpone the task", "err", pathless(err))
			os.Remove(path)
			return ended()
		}
		r.log.Info("ended the wrapper, so that the BOINC client postpones the task")
	}
	r.log.Info("asked the BOINC client to postpone the task", "for", delay.Round(time.Second), "why", reason)
	return 0
}

// EndWrapper ends the BOINC wrapper pid with exit code 0, as a slow pilot on Windows does before it exits
// (postpone.go); for the test under the real wrapper (node/cmd/aisathome-node). An error elsewhere.
func EndWrapper(pid int) error { return endWrapper(pid) }

// wrapperProgram tells whether name, a program's file name, is a BOINC wrapper's: wrapper_<hash>.exe in an
// app version (boinc/app-version.sh), wrapper_26019_windows_x86_x64.exe as BOINC releases it.
func wrapperProgram(name string) bool {
	n := strings.ToLower(name)
	return strings.HasPrefix(n, "wrapper") && strings.HasSuffix(n, ".exe")
}

// postponeReason is s as the client can take it: one line, without what its XML would need escaped (it
// writes the reason as it is).
func postponeReason(s string) string {
	s = strings.Map(func(c rune) rune {
		if c < 0x20 || c > 0x7e || strings.ContainsRune("<>&", c) {
			return -1
		}
		return c
	}, s)
	return s[:min(len(s), postponeReasonMax)]
}
