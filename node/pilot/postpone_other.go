//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package pilot

import "errors"

// endWrapper is Windows' (postpone_windows.go): elsewhere the client takes the postponement before the
// wrapper's finish file.
func endWrapper(int) error { return errors.New("the wrapper is not ended on this system") }
