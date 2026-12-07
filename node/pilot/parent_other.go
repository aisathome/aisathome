//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package pilot

import "os"

// defaultParent is os.Getppid: an orphan gets a new parent (init or a subreaper), so the pid
// changes when the wrapper is gone.
func defaultParent() func() int { return os.Getppid }
