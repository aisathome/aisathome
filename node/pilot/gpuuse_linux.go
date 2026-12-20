// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// watchGPU samples the AMD card in sysfs until the returned function is called.
func watchGPU(func() int) (gpuStop, error) {
	t := time.NewTicker(watchEvery)
	stop, err := watchSysfs("/sys/class/drm", t.C)
	if err != nil {
		t.Stop()
		return nil, err
	}
	return func() ([]any, error) {
		defer t.Stop()
		return stop()
	}, nil
}

// amdCard is the folder of the engine's card below root (<root>/card<n>/device), "" without one: among the
// AMD devices with at least half the memory of the largest, which leaves integrated graphics out, the one
// whose memory is used most, since the engine has loaded its model there; of equals the largest. cards is
// how many there are: with a task on each, it may be another task's.
func amdCard(root string) (dir string, cards int) {
	type device struct {
		dir         string
		total, used int // used is 0 when the driver does not say
	}
	var devs []device
	largest := 0
	dirs, _ := filepath.Glob(filepath.Join(root, "card*", "device"))
	for _, d := range dirs {
		if v, _ := os.ReadFile(filepath.Join(d, "vendor")); strings.TrimSpace(string(v)) != "0x1002" {
			continue
		}
		if total, ok := sysfsInt(d, "mem_info_vram_total"); ok {
			used, _ := sysfsInt(d, "mem_info_vram_used")
			devs = append(devs, device{d, total, used})
			largest = max(largest, total)
		}
	}
	devs = slices.DeleteFunc(devs, func(d device) bool { return d.total < largest/2 })
	if len(devs) == 0 {
		return "", 0
	}
	best := slices.MaxFunc(devs, func(a, b device) int {
		return cmp.Or(cmp.Compare(a.used, b.used), cmp.Compare(a.total, b.total))
	})
	return best.dir, len(devs)
}

func sysfsInt(dir, name string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return n, err == nil
}

// coreMHz is the card's clock now: the line of pp_dpm_sclk with the star ("2: 2400Mhz *").
func coreMHz(dir string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(dir, "pp_dpm_sclk"))
	if err != nil {
		return 0, false
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) == 3 && f[2] == "*" {
			n, err := strconv.Atoi(strings.TrimSuffix(strings.ToLower(f[1]), "mhz"))
			return n, err == nil
		}
	}
	return 0, false
}

// watchSysfs is watchGPU on the sysfs at root, with a sample at each tick. The kernel counts per card here, not per process: the
// load before the test (the engine is idle then) is other programs', and memory in "gtt" is the
// machine's RAM that the card uses.
func watchSysfs(root string, tick <-chan time.Time) (gpuStop, error) {
	dir, cards := amdCard(root)
	if dir == "" {
		return nil, errors.New("no amdgpu card in sysfs")
	}
	before, hasBefore := sysfsInt(dir, "gpu_busy_percent")
	var busy, clocks []int
	done, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-done:
				return
			case <-tick:
				if n, ok := sysfsInt(dir, "gpu_busy_percent"); ok {
					busy = append(busy, n)
				}
				if n, ok := coreMHz(dir); ok {
					clocks = append(clocks, n)
				}
			}
		}
	}()
	var once sync.Once
	return func() ([]any, error) {
		once.Do(func() { close(done) })
		<-ended
		var a []any
		for _, m := range []struct{ name, file string }{{"vram_used_mib", "mem_info_vram_used"}, {"ram_used_mib", "mem_info_gtt_used"}} {
			if n, ok := sysfsInt(dir, m.file); ok {
				a = append(a, m.name, n>>20)
			}
		}
		if hasBefore {
			a = append(a, "busy_before_pct", before)
		}
		if n, ok := median(busy); ok {
			a = append(a, "busy_pct", n)
		}
		if n, ok := median(clocks); ok {
			a = append(a, "core_mhz", n)
		}
		if len(a) > 0 && cards > 1 {
			a = append(a, "amd_cards", cards)
		}
		if len(a) == 0 {
			return nil, errors.New("the amdgpu card has none of the counters in sysfs")
		}
		return a, nil
	}, nil
}

func median(v []int) (int, bool) {
	if len(v) == 0 {
		return 0, false
	}
	slices.Sort(v)
	return v[len(v)/2], true
}
