//go:build unix

package updater

import "syscall"

// openNoWait: open a named pipe without waiting for a writer.
const openNoWait = syscall.O_NONBLOCK
