// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"runtime"
	"testing"
	"time"
)

// The counters' reading, on ones that every Windows has: one instance per process (a size) and a rate. The rate is
// the processors' (\Processor(_Total)): a rate is the change between two samples, and the processes' sum
// (\Process(_Total)) loses its value when processes that used the CPU exit in between, as other test binaries on a
// busy CI runner do (it read as missing, so 0, once). One process's own rate would need its instance name, which
// two processes of the same program share.
func TestPDH(t *testing.T) {
	q, err := openPDH(`\Process(*)\Working Set`, `\Processor(_Total)\% Processor Time`)
	if err != nil {
		t.Fatal(err)
	}
	defer q.close()
	for end := time.Now().Add(1200 * time.Millisecond); time.Now().Before(end); { // some load to measure
	}
	if err := q.collect(); err != nil {
		t.Fatal(err)
	}
	size, err := q.values(0)
	if err != nil {
		t.Fatal(err)
	}
	if v := size["_Total"]; len(size) < 10 || v < 100<<20 || v > 1<<44 {
		t.Errorf("%d processes, %g bytes in all", len(size), v)
	}
	load, err := q.values(1)
	if err != nil {
		t.Fatal(err)
	}
	// the busy loop kept at least one processor busy: a mean over all of them, from 100/CPUs to 100
	if v, ok := load["_Total"]; !ok || v < 100/float64(runtime.NumCPU())/2 || v > 100.5 {
		t.Errorf("processors: load %g%% (read: %v) after a busy second on one of %d", v, ok, runtime.NumCPU())
	}
	if _, err := openPDH(`\No Such Object(*)\Nothing`); err == nil {
		t.Error("no error for a counter that does not exist")
	}
}

// Without a GPU the watch ends with an error or a summary, never a crash.
func TestWatchGPUWithoutOne(t *testing.T) {
	stop, err := watchGPU(func() int { return 4 })
	if err != nil {
		t.Logf("not counted here: %v", err)
		return
	}
	a, err := stop()
	t.Logf("%v %v", a, err)
}
