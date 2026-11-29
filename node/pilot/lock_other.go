//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package pilot

// lockBusyOS: no error beyond those lockBusy checks means a busy lock here.
func lockBusyOS(error) bool { return false }
