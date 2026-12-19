// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"testing"
	"time"
)

// The counters' reading, on ones that every Windows has: one instance per process, a size and a rate.
func TestPDH(t *testing.T) {
	q, err := openPDH(`\Process(*)\Working Set`, `\Process(*)\% Processor Time`)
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
	if v := load["_Total"]; v < 50 || v > 100*1024 { // a rate, above 100 with several CPUs
		t.Errorf("load %g%% in all", v)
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
