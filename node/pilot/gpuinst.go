// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"errors"
	"math"
	"regexp"
	"strconv"
)

// Windows counts GPU use per process and adapter ("GPU Process Memory", "GPU Engine" in its
// performance counters), one counter instance each: pid_1234_luid_0x00000000_0x0000D503_phys_0, and for
// the load _eng_0_engtype_3D after it. What the instances mean is here, for tests on every system;
// gpuuse_windows.go reads them.
var gpuInstance = regexp.MustCompile(`^pid_(\d+)_luid_(0x[0-9A-Fa-f]+_0x[0-9A-Fa-f]+)_phys_\d+(?:_eng_(\d+)_)?`)

// gpuCounters are the counters' values by instance: bytes, bytes, percent.
type gpuCounters struct{ dedicated, shared, busy map[string]float64 }

// summary is the log attributes for the engine's process pid on the adapter that holds most of its
// memory: its memory on the card and in the machine's RAM ("shared"), the other programs' memory on
// the card, and the load of the engine's and of the others' busiest GPU unit. Nothing names a program.
func (c gpuCounters) summary(pid int) ([]any, error) {
	type key struct {
		luid string
		own  bool
	}
	sum := func(m map[string]float64) map[key]float64 {
		out := map[key]float64{}
		for inst, v := range m {
			if g := gpuInstance.FindStringSubmatch(inst); g != nil {
				out[key{g[2], g[1] == strconv.Itoa(pid)}] += v
			}
		}
		return out
	}
	ded, sha := sum(c.dedicated), sum(c.shared)
	luid, most := "", -1.0
	for _, m := range []map[key]float64{ded, sha} {
		for k := range m {
			if n := ded[k] + sha[k]; k.own && (n > most || n == most && k.luid < luid) {
				luid, most = k.luid, n
			}
		}
	}
	if luid == "" {
		return nil, errors.New("no GPU memory counted for the engine")
	}
	mib := func(b float64) float64 { return math.Round(b / (1 << 20)) }
	a := []any{"engine_vram_mib", mib(ded[key{luid, true}]), "engine_ram_mib", mib(sha[key{luid, true}]),
		"others_vram_mib", mib(ded[key{luid, false}])}
	if len(c.busy) == 0 {
		return a, nil
	}
	type unit struct {
		eng string
		own bool
	}
	// A process without a valid sample on this adapter (the engine restarted during the test) has no
	// load here: none is logged, rather than 0.
	load, top := map[unit]float64{}, map[bool]float64{}
	for inst, v := range c.busy {
		if g := gpuInstance.FindStringSubmatch(inst); g != nil && g[2] == luid {
			u := unit{g[3], g[1] == strconv.Itoa(pid)}
			load[u] += v
			top[u.own] = max(top[u.own], load[u])
		}
	}
	if v, ok := top[true]; ok {
		a = append(a, "engine_busy_pct", math.Round(v))
	}
	if v, ok := top[false]; ok {
		a = append(a, "others_busy_pct", math.Round(v))
	}
	return a, nil
}
