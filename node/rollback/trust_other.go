//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package rollback

// AdminOnly is for Windows; elsewhere the installer keeps its releases itself.
func AdminOnly(string) error { return nil }
