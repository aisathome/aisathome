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

// A card below the speed floor is not a computation error. On Linux the pilot asks the BOINC client to
// postpone the task instead, as boinc_temporary_exit (api/boinc_api.cpp) does: a file in the task's slot
// folder with the delay in seconds and the reason, then an exit. The client then shows "Postponed: <reason>",
// gives the GPU to other projects and fetches no GPU work from this one until the delay is over
// (client/app_control.cpp, handle_temporary_exit; client/work_fetch.cpp, has_deferred_job).
//
// The stock wrapper ends with the pilot and leaves its own finish file. The Linux client looks for the
// postponement first, the Windows client for the finish file, so there the refusal stays an error (canPostpone).
// The pilot exits 0: a client that restarts meanwhile takes the finish file's code, and postpones again. When the
// delay is over the wrapper, whose checkpoint says that its one task is done, ends without running the pilot
// again: the task completes, and the next one tests the card.
const (
	temporaryExitFile = "boinc_temporary_exit" // lib/app_ipc.h, TEMPORARY_EXIT_FILE
	postponeMax       = 24 * time.Hour         // a longer delay is 5 minutes to the client
	postponeReasonMax = 200                    // the client reads a line of at most 255 bytes
)

var canPostpone = runtime.GOOS == "linux"

// refuseSlow is the exit code of a pilot whose card is below the speed floor (tps after the long prompt at
// its test at p.At): 0 with the task postponed until the card is tested again, else engineExitCode's. A task
// that served before is not postponed: it ends now, for its credit.
func (r *pilotRun) refuseSlow(p speedPass) int {
	served := servedBefore(r.o)
	if served || !canPostpone || r.o.Checkpoint == "" { // no checkpoint file: run by hand, not in a slot
		return engineExitCode(served)
	}
	path := filepath.Join(filepath.Dir(r.o.Checkpoint), temporaryExitFile)
	until := p.At.Add(slowCacheFor)
	// A minute more, so that the refusal is forgotten when the next task runs.
	delay := min(max(until.Sub(r.d.Now()), 0)+time.Minute, postponeMax)
	reason := postponeReason(fmt.Sprintf("this GPU writes %.1f tokens/s after a long prompt, AIs@home needs %g; tested again after %s UTC",
		p.TPS, r.o.MinTPS, until.UTC().Format("2 Jan 15:04")))
	if err := os.WriteFile(path, fmt.Appendf(nil, "%d\n%s\n", int(delay/time.Second), reason), 0o644); err != nil {
		r.log.Warn("cannot ask the BOINC client to postpone the task", "err", pathless(err))
		os.Remove(path) // half a file is no reason
		return engineExitCode(served)
	}
	r.log.Info("asked the BOINC client to postpone the task", "for", delay.Round(time.Second), "why", reason)
	return 0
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
