// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !windows

package pilot

import "errors"

// watchGPU is Linux's and Windows'.
func watchGPU(func() int) (gpuStop, error) {
	return nil, errors.New("this system does not count it")
}
