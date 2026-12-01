//go:build !linux

// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"fmt"
	"os"
)

// RunLauncher: the sandbox, and with it the launcher, is Linux-only.
func RunLauncher([]string) int {
	fmt.Fprintln(os.Stderr, LauncherCommand+" runs only on Linux")
	return 2
}
