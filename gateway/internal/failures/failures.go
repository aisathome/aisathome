// Package failures holds the gateway's counts of how attempts ended, per node and model, per UTC
// day: the kinds, and when the gateway counts each, are the gateway's (gateway/failures.go); here the
// counts are only strings that add up.
//
// Counts only: no request, prompt, answer, error text, user, key, account or operator; a node's id and
// its model's name and context. In memory, saved in the state dir (failures.json) every few seconds and
// on close, for keepDays days; at most maxRows node rows a day, the rest under "(other)". Names are
// kept to 128 bytes of printable ASCII.
//
// SPDX-License-Identifier: Apache-2.0
package failures

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const (
	// File is the counts' file in the state dir.
	File      = "failures.json"
	keepDays  = 35
	maxRows   = 1000 // per day: nodes x models; pilots come and go
	version   = 1
	otherName = "(other)"
	// NoNode is the node of the requests refused before any node.
	NoNode = "-"
)

// Row is one node's and model's counts on one day, by kind (gateway/failures.go lists them).
type Row struct {
	Node  string         `json:"node"`
	Model string         `json:"model"`
	Ctx   int            `json:"ctx,omitempty"` // the context the node announced for the model
	Kinds map[string]int `json:"kinds"`
}

// Day is one UTC day's rows.
type Day struct {
	Day  string `json:"day"` // 2006-01-02
	Rows []*Row `json:"rows"`
}

type state struct {
	Version int    `json:"version"`
	Days    []*Day `json:"days"`
}

// Counts are the counts in memory; nil-safe, like the gateway's other optional parts.
type Counts struct {
	mu     sync.Mutex
	saveMu sync.Mutex
	path   string // "" = memory only
	dirty  bool
	days   map[string]map[string]*Row // day -> node\x00model -> row
}

// New is empty counts, in memory only until Load gives them a file.
func New() *Counts {
	return &Counts{days: map[string]map[string]*Row{}}
}

// Add counts kinds for node's model (with its context) at now.
func (f *Counts) Add(node, model string, ctx int, now time.Time, kinds ...string) {
	if f == nil || len(kinds) == 0 {
		return
	}
	node, model = printable(node), printable(model)
	day := now.UTC().Format(time.DateOnly)
	f.mu.Lock()
	defer f.mu.Unlock()
	rows := f.days[day]
	if rows == nil {
		rows = map[string]*Row{}
		f.days[day] = rows
		f.pruneLocked(now)
	}
	key := node + "\x00" + model
	r := rows[key]
	if r == nil {
		if len(rows) >= maxRows && node != NoNode {
			node, model, ctx, key = otherName, otherName, 0, otherName+"\x00"+otherName
			r = rows[key]
		}
		if r == nil {
			r = &Row{Node: node, Model: model, Kinds: map[string]int{}}
			rows[key] = r
		}
	}
	r.Ctx = max(r.Ctx, ctx)
	for _, k := range kinds {
		r.Kinds[k]++
	}
	f.dirty = true
}

// pruneLocked drops the days older than keepDays. Caller holds f.mu.
func (f *Counts) pruneLocked(now time.Time) {
	oldest := now.UTC().AddDate(0, 0, -keepDays+1).Format(time.DateOnly)
	for d := range f.days {
		if d < oldest {
			delete(f.days, d)
			f.dirty = true
		}
	}
}

// Snapshot is a copy of the counts, oldest day first, each day's rows by node and model.
func (f *Counts) Snapshot() []*Day {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapshotLocked().Days
}

// snapshotLocked is the counts as saved: days and rows sorted. Caller holds f.mu.
func (f *Counts) snapshotLocked() state {
	st := state{Version: version}
	for d, rows := range f.days {
		day := &Day{Day: d}
		for _, r := range rows {
			c := *r
			c.Kinds = make(map[string]int, len(r.Kinds))
			for k, v := range r.Kinds {
				c.Kinds[k] = v
			}
			day.Rows = append(day.Rows, &c)
		}
		sort.Slice(day.Rows, func(i, j int) bool {
			a, b := day.Rows[i], day.Rows[j]
			return a.Node < b.Node || (a.Node == b.Node && a.Model < b.Model)
		})
		st.Days = append(st.Days, day)
	}
	sort.Slice(st.Days, func(i, j int) bool { return st.Days[i].Day < st.Days[j].Day })
	return st
}

// Save writes the counts to their file, if they changed since the last save.
func (f *Counts) Save() error {
	if f == nil {
		return nil
	}
	f.saveMu.Lock()
	defer f.saveMu.Unlock()
	f.mu.Lock()
	f.pruneLocked(time.Now())
	if f.path == "" || !f.dirty {
		f.mu.Unlock()
		return nil
	}
	raw, err := json.Marshal(f.snapshotLocked())
	f.dirty = false
	f.mu.Unlock()
	if err == nil {
		err = writeFileAtomic(f.path, raw)
	}
	if err != nil {
		f.mu.Lock()
		f.dirty = true
		f.mu.Unlock()
	}
	return err
}

// Load reads the counts saved at path, which later saves write.
func (f *Counts) Load(path string, log *slog.Logger, now time.Time) {
	f.path = path
	st, err := Read(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		log.Warn("failure counts unreadable, setting them aside", "file", f.path, "err", err)
		os.Rename(f.path, f.path+".bad")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, d := range st {
		rows := map[string]*Row{}
		for _, r := range d.Rows {
			if r != nil && r.Kinds != nil {
				rows[r.Node+"\x00"+r.Model] = r
			}
		}
		f.days[d.Day] = rows
	}
	f.pruneLocked(now)
}

// Read reads the saved counts (the state dir's File), oldest day first.
func Read(path string) ([]*Day, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st state
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return st.Days, nil
}

// printable keeps a node's or model's name to 128 bytes of printable ASCII ('?' for anything else), so
// a name cannot carry control characters into the operator's terminal or split a report's rows.
func printable(s string) string {
	if len(s) > 128 {
		s = s[:128]
	}
	b := []byte(s)
	for i, c := range b {
		if c < 0x20 || c > 0x7e {
			b[i] = '?'
		}
	}
	return string(b)
}

// writeFileAtomic replaces path with data so that readers (and a crash) see either the old
// or the new file, never a partial one: write a temporary file next to it, then rename.
// A copy of the gateway's own (gateway/keys.go), so that this package needs nothing from it.
func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp") // mode 0600
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
