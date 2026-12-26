// SPDX-License-Identifier: Apache-2.0
package updater

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/aisathome/aisathome/internal/atomicfile"
)

// The files the updater and the agent share, in the agent's data folder (the folder of its state.json).
// The updater runs as root (Linux) or LocalSystem (Windows) and writes the requests; the agent, which
// runs unprivileged, answers in AgentFile. The updater never runs or trusts anything from this folder:
// it reads the agent's answer only to decide whether the new release works, and writes by renaming a
// new file into place (so a link planted there is replaced, never followed).
const (
	// HoldFile asks the agent to take no new requests until Until (the gateway sends them elsewhere);
	// requests in flight finish. It is not the volunteer's pause switch and is not saved with it.
	HoldFile = "update-hold.json"
	// VerifyFile asks the agent of Version, once it starts, to run the speed test on its engine.
	VerifyFile = "update-verify.json"
	// AgentFile is the agent's answer while HoldFile or VerifyFile exists (AgentReport).
	AgentFile = "update-agent.json"
	// StatusFile is the updater's state for the local page (Status).
	StatusFile = "update-status.json"
)

// Hold is HoldFile.
type Hold struct {
	To    string    `json:"to"`    // the release being installed
	Until time.Time `json:"until"` // the agent ignores a hold after this (an updater that died)
}

// Verify is VerifyFile.
type Verify struct {
	Version   string    `json:"version"`
	Requested time.Time `json:"requested"`
	// MinTPS raises the speed test's bar above the agent's own (a test of the rollback); never lowers it.
	MinTPS float64 `json:"min_tps,omitempty"`
}

// AgentReport is AgentFile.
type AgentReport struct {
	At        time.Time    `json:"at"`
	Version   string       `json:"version"`
	Holding   bool         `json:"holding"`
	InFlight  int          `json:"in_flight"`
	Connected bool         `json:"connected"`
	Speed     *SpeedResult `json:"speed,omitempty"`
}

// SpeedResult is the agent's speed test for a VerifyFile.
type SpeedResult struct {
	Version string    `json:"version"`
	At      time.Time `json:"at"`
	OK      bool      `json:"ok"`
	TPS     float64   `json:"tps,omitempty"`
	Error   string    `json:"error,omitempty"`
}

// Status is StatusFile: what the local page shows about updates.
type Status struct {
	Enabled   bool       `json:"enabled"`
	Off       string     `json:"off,omitempty"` // why updates are off
	Installed string     `json:"installed"`
	LastCheck *time.Time `json:"last_check,omitempty"`
	Latest    string     `json:"latest,omitempty"`
	// Scheduled: a newer release this node installs at At (a random time, so that the network's nodes
	// do not all update at once).
	Scheduled *Scheduled `json:"scheduled,omitempty"`
	// Waiting: why a newer release is not installed on its own (update by hand).
	Waiting string  `json:"waiting,omitempty"`
	Busy    string  `json:"busy,omitempty"` // an update in progress
	Last    *Result `json:"last,omitempty"`
}

// Scheduled is a planned update.
type Scheduled struct {
	Version string    `json:"version"`
	At      time.Time `json:"at"`
}

// Result is the last update's outcome.
type Result struct {
	From string    `json:"from"`
	To   string    `json:"to"`
	At   time.Time `json:"at"`
	OK   bool      `json:"ok"`
	Text string    `json:"text"`
}

// maxShared bounds what is read from the shared folder.
const maxShared = 64 << 10

// readJSON reads a small JSON file into v; os.ErrNotExist when it is missing.
// The agent's folder is the agent's to write: only a regular file is read, opened without waiting (a named
// pipe there must not hold the updater past its deadlines).
func readJSON(path string, v any) error {
	f, err := os.OpenFile(path, os.O_RDONLY|openNoWait, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return err
	} else if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", filepath.Base(path))
	}
	b, err := io.ReadAll(io.LimitReader(f, maxShared+1))
	if err != nil {
		return err
	}
	if len(b) > maxShared {
		return fmt.Errorf("%s: larger than %d bytes", filepath.Base(path), maxShared)
	}
	return json.Unmarshal(b, v)
}

// writeJSON writes v to path by renaming a new file into place.
func writeJSON(path string, v any, perm os.FileMode) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(b, '\n'), perm)
}

// remove deletes path; a missing file is not an error.
func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ReadStatus reads the updater's StatusFile in the agent's folder dir (the local page).
func ReadStatus(dir string) (Status, error) {
	var s Status
	err := readJSON(filepath.Join(dir, StatusFile), &s)
	return s, err
}
