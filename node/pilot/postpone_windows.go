// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// endWrapperWait bounds the wait for the wrapper to be gone once it is told to end.
const endWrapperWait = 10 * time.Second

// endWrapper ends the wrapper, the process pid, with exit code 0 (postpone.go), and waits until it is gone.
// The caller has checked that pid is the pilot's parent and still runs: the pilot's handle on it
// (parent_windows.go) keeps the pid from naming another process. Its program must be a wrapper's
// (wrapperProgram) in the pilot's own folder (the project folder, where the client runs the app version's
// files from), so that a pilot run by hand with a checkpoint file never ends its shell or launcher. An error
// means the wrapper was not told to end: it runs on.
func endWrapper(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("open the wrapper's process: %w", err)
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return fmt.Errorf("the parent's program: %w", err)
	}
	// Only the file's name: the folders above it may name the volunteer, and the log is public.
	prog := windows.UTF16ToString(buf[:n])
	if name := filepath.Base(prog); !wrapperProgram(name) {
		return fmt.Errorf("the parent (%s) is not a BOINC wrapper", name)
	}
	// The client runs the app version's files from the project folder: the wrapper is beside the pilot.
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("the pilot's own program: %w", pathless(err))
	}
	if !strings.EqualFold(filepath.Clean(filepath.Dir(prog)), filepath.Clean(filepath.Dir(self))) {
		return errors.New("the parent wrapper is not in the pilot's folder")
	}
	if err := windows.TerminateProcess(h, 0); err != nil {
		return fmt.Errorf("end the wrapper: %w", err)
	}
	// It is ending: whatever follows, it writes no finish file now. The wait is so that the pilot exits
	// after it, as the client sees it.
	if ev, err := windows.WaitForSingleObject(h, uint32(endWrapperWait/time.Millisecond)); err != nil || ev != windows.WAIT_OBJECT_0 {
		return nil
	}
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err == nil && code != 0 {
		// It ended on its own first, with another code (TerminateProcess then fails, so this is rare).
		return errors.New("the wrapper ended with code " + fmt.Sprint(code))
	}
	return nil
}
