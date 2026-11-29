//go:build !linux && !windows

// SPDX-License-Identifier: Apache-2.0
package main

func landlocked() bool { return false }
