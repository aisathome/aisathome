// SPDX-License-Identifier: Apache-2.0
package main

import "golang.org/x/sys/unix"

// landlocked reports whether this kernel has Landlock, so a sandboxed engine is confined.
func landlocked() bool {
	v, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	return e == 0 && v > 0
}
