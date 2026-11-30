//go:build !linux

// SPDX-License-Identifier: Apache-2.0
package engine

import "testing"

func runTests(m *testing.M) int { return m.Run() }
