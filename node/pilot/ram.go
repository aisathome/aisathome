// The pilot's prompt cache in RAM (llama-server --cache-ram), sized by the BOINC client's memory
// limit rather than by the machine's RAM: the client lets all its tasks together use only a share of
// the RAM (by default half while the computer is in use), and a pilot that fills a cache sized for
// the whole machine takes all of that share, so the client stops the volunteer's other projects'
// tasks instead.
//
// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/aisathome/aisathome/node/setup"
)

// The BOINC client's memory preferences: the share of the RAM its tasks may use while the computer is
// in use and while it is not (lib/prefs.cpp; the defaults on desktops, 50 and 90 per cent). It reads
// them from global_prefs.xml (the account's preferences, which may hold one set per venue) with
// global_prefs_override.xml (the volunteer's local settings) on top; 0 means no limit.
const (
	clientPrefsFile        = "global_prefs.xml"
	clientPrefsOverride    = "global_prefs_override.xml"
	clientDefaultBusyPct   = 50
	clientDefaultIdlePct   = 90
	clientPrefsMaxBytes    = 1 << 20
	tagRAMBusy, tagRAMIdle = "ram_max_used_busy_pct", "ram_max_used_idle_pct"
)

// pilotBaseRAMMiB is what a pilot holds in RAM besides its prompt cache: the agent, the engine and
// the model file's pages it keeps (the model itself is on the card). Measured: 3.0 GB just after a
// big-tier pilot started serving, before its cache filled (RTX 3090, 32 GB host, 2026-11-28).
const pilotBaseRAMMiB = 3072

// pilotMemoryBoundMiB is the memory a pilot declares to BOINC: the work unit's rsc_memory_bound in
// boinc/templates/pilot_in.xml (6 GiB, 6442450944 bytes; a test keeps the two the same). The project's
// scheduler sends a work unit only to a host whose usable RAM (the RAM times the client's higher
// limit, 90 % by default) is at least this, and the client, before it has seen this app version run,
// starts a task only while this much is left under its current limit. The pilot keeps itself under it
// (maxCacheRAMMiB), so the bound is what it really uses at most, and a 16 GB machine (about 7.8 GiB
// under the default 50 % while in use) can start one.
const pilotMemoryBoundMiB = 6144

// maxCacheRAMMiB is the largest prompt cache the pilot gives the engine, whatever the client's limit
// or --cache-ram (which a work unit may set too) says: with pilotBaseRAMMiB it stays within
// pilotMemoryBoundMiB. 3 GiB holds two or three agent conversations (1-1.5 GiB each).
const maxCacheRAMMiB = pilotMemoryBoundMiB - pilotBaseRAMMiB

// minCacheRAMMiB: a smaller cache holds no agent conversation (one is 1-1.5 GiB, and llama-server
// drops an entry larger than its cache), so the pilot runs without one rather than keep RAM for
// nothing.
const minCacheRAMMiB = 512

// clientRAMPct is the share of the machine's RAM, in per cent, that the BOINC client in dir (its
// data folder) lets its tasks use: the lower of its in-use and not-in-use limits, since the pilot
// sizes its cache once for the whole run. A preference set for any venue counts (the host's venue is
// in client_state.xml, which holds account keys and is never read). It says where the number came
// from. Only the two preference files are read; never init_data.xml or the account files.
func clientRAMPct(dir string) (float64, string) {
	busy, idle := float64(clientDefaultBusyPct), float64(clientDefaultIdlePct)
	from := "the client's defaults"
	if dir == "" {
		return min(busy, idle), from + " (no BOINC folder)"
	}
	var read []string
	for _, f := range []string{clientPrefsFile, clientPrefsOverride} {
		b, gotBusy, gotIdle, err := ramPrefs(filepath.Join(dir, f))
		if err != nil {
			continue
		}
		read = append(read, f)
		// The override replaces what it sets; global_prefs.xml replaces the defaults.
		if gotBusy {
			busy = b.busy
		}
		if gotIdle {
			idle = b.idle
		}
	}
	if len(read) > 0 {
		from = strings.Join(read, " and ")
	}
	return min(busy, idle), from
}

type ramPct struct{ busy, idle float64 }

// ramPrefs reads the RAM limits from one preferences file: the lowest value of each tag among the
// preferences' own elements, the children of the <global_preferences> root and of a <venue> among
// them (lib/prefs.cpp's layout); the same tag nested anywhere else does not count. A value of 0 is
// the client's "no limit", 100.
func ramPrefs(path string) (ramPct, bool, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return ramPct{}, false, false, err
	}
	defer f.Close()
	// One byte past the limit tells a file that is too large from one that just fits: a file cut at
	// the limit could still parse, and a part of the preferences is not the client's preferences.
	b, err := io.ReadAll(io.LimitReader(f, clientPrefsMaxBytes+1))
	if err != nil {
		return ramPct{}, false, false, err
	}
	if len(b) > clientPrefsMaxBytes {
		return ramPct{}, false, false, fmt.Errorf("%s: larger than %d bytes", filepath.Base(path), clientPrefsMaxBytes)
	}
	p := ramPct{busy: 100, idle: 100}
	gotBusy, gotIdle := false, false
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = false
	var open []string // the open elements, outermost first
	// own reports whether the innermost open element is one of the preferences' own.
	own := func() bool {
		switch {
		case len(open) == 2:
			return open[0] == "global_preferences" && open[1] != "venue"
		case len(open) == 3:
			return open[0] == "global_preferences" && open[1] == "venue"
		}
		return false
	}
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ramPct{}, false, false, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			open = append(open, t.Name.Local)
		case xml.EndElement:
			if len(open) > 0 {
				open = open[:len(open)-1]
			}
		case xml.CharData:
			if len(open) == 0 || !own() {
				continue
			}
			tag := open[len(open)-1]
			if tag != tagRAMBusy && tag != tagRAMIdle {
				continue
			}
			v, err := strconv.ParseFloat(strings.TrimSpace(string(t)), 64)
			if err != nil || v < 0 {
				continue
			}
			if v == 0 || v > 100 {
				v = 100
			}
			if tag == tagRAMBusy {
				p.busy, gotBusy = min(p.busy, v), true
			} else {
				p.idle, gotIdle = min(p.idle, v), true
			}
		}
	}
	return p, gotBusy, gotIdle, nil
}

// boincCacheRAM is the prompt cache for a pilot on a machine with ramMiB of RAM whose BOINC client
// lets its tasks use pct per cent of it: the whole pilot (pilotBaseRAMMiB and the cache) within half
// of that, so the volunteer's other projects keep the other half; at most maxCacheRAMMiB, so the
// pilot stays within the memory it declares (pilotMemoryBoundMiB); none below minCacheRAMMiB. With
// the RAM unknown, the installer's fallback (setup.CacheRAMUnknownMiB, below the cap). On a 16 GB
// machine with the client's defaults (50 % while in use): about 0.9 GiB; from about 24 GB on, the
// cap, against the installer's 16 GiB.
func boincCacheRAM(ramMiB int, pct float64) int {
	if ramMiB <= 0 {
		return min(setup.CacheRAMUnknownMiB, maxCacheRAMMiB)
	}
	limit := float64(ramMiB) * pct / 100
	c := min(int(limit/2)-pilotBaseRAMMiB, maxCacheRAMMiB)
	if c < minCacheRAMMiB {
		return 0
	}
	return c
}

// clientDir is the BOINC client's data folder for a task running in dir, its slot folder
// (<data>/slots/<n>), or "" when dir is not one.
func clientDir(dir string) string {
	if dir == "" {
		return ""
	}
	slots := filepath.Dir(dir)
	if filepath.Base(slots) != "slots" {
		return ""
	}
	return filepath.Dir(slots)
}
