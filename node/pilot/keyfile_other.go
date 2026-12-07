//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package pilot

// ownerOnly: the key file's 0600 mode already keeps it to its owner (keyfile_windows.go).
func ownerOnly(string) error { return nil }
