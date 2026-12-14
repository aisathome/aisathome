// What the tests of package gateway need inside a Store: they drive the queue through the gateway's
// HTTP endpoints, so they cannot live in this package, and they inject write failures and read what
// is in memory. The gateway itself calls none of these.
//
// SPDX-License-Identifier: Apache-2.0
package taskq

import (
	"encoding/json"
	"time"
)

// SetWrite replaces how the store writes a file, so that a test can fail a write as a full disk
// would; nil puts the real write back.
func (s *Store) SetWrite(write func(path string, raw []byte) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if write == nil {
		write = writeFileAtomic
	}
	s.write = write
}

// SetMaxFull replaces the bytes the finished tasks not yet compacted may hold (maxFullBytes).
func (s *Store) SetMaxFull(bytes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maxFull = bytes
}

// Opened loads, sweeps and compacts a project's queue once, as every call does first (one
// compaction pass), and returns what memory then holds: its tasks by id as JSON, whole, as a task
// file holds them.
func (s *Store) Opened(project string) (map[string]json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, _, err := s.open(project)
	if err != nil {
		return nil, err
	}
	return p.snapshot(), nil
}

// Memory is what the store holds of a project in memory, without reading the disk: whether it is
// loaded, whether a failed write left it stale, and its tasks as Opened returns them.
func (s *Store) Memory(project string) (loaded, stale bool, tasks map[string]json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.byPr[project]
	if p == nil {
		return false, false, nil
	}
	return true, p.stale, p.snapshot()
}

func (p *projectTasks) snapshot() map[string]json.RawMessage {
	tasks := make(map[string]json.RawMessage, len(p.byID))
	for id, t := range p.byID {
		raw, err := json.Marshal(t)
		if err != nil {
			panic(err) // a Task always marshals
		}
		tasks[id] = raw
	}
	return tasks
}

// Forget drops a project's queue from memory, as a restart does; the next call reads it again.
func (s *Store) Forget(project string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byPr, project)
}

// SawWorker records that worker of project was active at now, as its claim or renewal would.
func (s *Store) SawWorker(project, worker string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sawWorker(project, worker, now)
}

// InFlightEntries is the number of tasks the store counts calls in flight for (live.go).
func (s *Store) InFlightEntries() int {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	return len(s.inflight)
}
