//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package main

import (
	"fmt"
	"io"
)

// runRollback: on Linux the installer keeps the releases, and its own command rolls back.
func runRollback(_ []string, _, stderr io.Writer) int {
	fmt.Fprintln(stderr, "aisathome-node rollback is for Windows; on Linux: sudo aisathome-node-rollback")
	return 2
}
