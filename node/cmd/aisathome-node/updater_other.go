//go:build !linux && !windows

// SPDX-License-Identifier: Apache-2.0
package main

import (
	"errors"
	"io"
)

func updaterLocations() (updaterPaths, error) {
	return updaterPaths{}, errors.New("the updater runs only on Linux and Windows")
}

func updaterMayChange() error { return errors.New("the updater runs only on Linux and Windows") }

func runUpdaterService(updaterPaths, io.Writer) int { return 1 }

func restartUpdater() error { return errors.New("the updater runs only on Linux and Windows") }

// installerKeepsFamily: no updater here.
const installerKeepsFamily = false
