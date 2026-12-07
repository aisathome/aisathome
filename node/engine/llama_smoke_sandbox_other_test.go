//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package engine

import "testing"

// sandboxedSmoke is Windows' (llama_smoke_sandbox_windows_test.go).
func sandboxedSmoke(t *testing.T, _, _ string) { t.Skip("Windows only") }
