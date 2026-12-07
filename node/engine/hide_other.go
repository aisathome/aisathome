//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package engine

// Hide does nothing but on Windows (sandbox_windows.go): elsewhere the sandbox allows reads only
// of what it lists.
func Hide(paths []string) (hidden int, failed []string) { return len(paths), nil }
