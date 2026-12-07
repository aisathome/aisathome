//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package pilot

// PrepareEnv: on Linux the task's environment is job.xml's <setenv> entries, which set PATH, and
// nothing else is needed (env_windows.go).
func PrepareEnv() []string { return nil }
