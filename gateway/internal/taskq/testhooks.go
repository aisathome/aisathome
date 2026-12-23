// What the tests of package gateway need inside a Store: they drive the queue through the gateway's
// HTTP endpoints, so they cannot live in this package, and they inject write failures, drop a queue
// from memory and read what the store counts. The gateway itself calls none of these. A test of the
// store alone goes in this package and reaches its fields directly, without a hook.
//
// SPDX-License-Identifier: Apache-2.0
package taskq

import "time"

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
