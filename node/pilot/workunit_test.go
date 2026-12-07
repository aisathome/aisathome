package pilot

import (
	"encoding/xml"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// BOINC's numbers behind a task's runtime estimate (the comment above rsc_fpops_est in
// boinc/templates/pilot_in.xml has the formula and where each comes from).
const (
	defaultFpops = 1e9  // client/cs_benchmark.cpp DEFAULT_FPOPS: p_fpops before or without the benchmark
	fastFpops    = 2e10 // p_fpops well above any CPU's per-core Whetstone today (about 8e9)
	gpuCPURatio  = 10   // sched/sched_version.cpp GPU_CPU_RATIO
	etRatioLimit = 250  // sched/sched_version.cpp ET_RATIO_LIMIT
	planCPUFrac  = 0.1  // the pilot apps' plan classes' cpu_frac (the project's plan_class_spec.xml)
	oldEst       = 5e17 // rsc_fpops_est until 2026-12-07: the scheduler's statistics still hold it for a while
	shortMean    = 60   // seconds: a host whose pilots averaged a minute (refused cards end at once)
	fastCard     = 10   // a card with 10 times the app version's mean peak FLOPS
)

// The work unit's runtime estimate is about a pilot's real wall time and never above its
// max_serve, and its time limit never cuts a pilot short.
func TestRuntimeEstimate(t *testing.T) {
	var wu struct {
		Est   string `xml:"workunit>rsc_fpops_est"`
		Bound string `xml:"workunit>rsc_fpops_bound"`
		Delay string `xml:"workunit>delay_bound"`
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "boinc", "templates", "pilot_in.xml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal(b, &wu); err != nil {
		t.Fatal(err)
	}
	num := func(name, s string) float64 {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || !(v > 0) || math.IsInf(v, 0) {
			t.Fatalf("pilot_in.xml's %s %q", name, s)
		}
		return v
	}
	est, bound, delay := num("rsc_fpops_est", wu.Est), num("rsc_fpops_bound", wu.Bound), num("delay_bound", wu.Delay)
	var o Options
	o.defaults()
	secs := func(d time.Duration) float64 { return d.Seconds() }

	// The client's first estimate: rsc_fpops_est / (p_fpops * (avg_ncpus + 10)), avg_ncpus in [0, 1].
	if most := est / (defaultFpops * gpuCPURatio); most > secs(o.MaxServe) {
		t.Errorf("estimate up to %.0f s at p_fpops %g, above max_serve %v", most, defaultFpops, o.MaxServe)
	}
	if least := est / (defaultFpops * (1 + gpuCPURatio)); least < secs(o.MaxServe)/2 {
		t.Errorf("estimate %.0f s at p_fpops %g, under half of max_serve %v", least, defaultFpops, o.MaxServe)
	}
	if est/(defaultFpops*gpuCPURatio) >= delay {
		t.Errorf("estimate past the deadline (%g s)", delay)
	}

	// The client's time limit, rsc_fpops_bound / flops. Without statistics: 11 * p_fpops. Where
	// the scheduler caps flops: ET_RATIO_LIMIT times the plan class's projection (p_fpops / cpu_frac).
	longest := secs(o.MaxServe + o.DrainWait + o.EngineWait)
	for _, flops := range []float64{fastFpops * (1 + gpuCPURatio), etRatioLimit * fastFpops / planCPUFrac} {
		if limit := bound / flops; limit < 2*longest {
			t.Errorf("time limit %.0f s at %g flops, under twice a pilot's longest run (%.0f s)", limit, flops, longest)
		}
	}
	// With statistics, flops is about the estimate the statistics were gathered with over their mean
	// elapsed time, times the card's peak FLOPS over the version's mean (version statistics, uncapped).
	for _, gathered := range []float64{est, oldEst} {
		if limit := bound / (gathered / shortMean * fastCard); limit < 2*longest {
			t.Errorf("time limit %.0f s with statistics gathered at rsc_fpops_est %g, under twice a pilot's longest run (%.0f s)",
				limit, gathered, longest)
		}
	}
}
