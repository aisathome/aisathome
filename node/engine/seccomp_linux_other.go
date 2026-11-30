//go:build linux && !amd64

// SPDX-License-Identifier: Apache-2.0
package engine

import "errors"

// installTruncateGuard has no filter for this architecture (the pilot runs on x86_64): on Landlock
// ABI 1 and 2 the sandbox then fails closed rather than leave truncation open.
func installTruncateGuard() error {
	return errors.New("no truncate guard for this architecture")
}
