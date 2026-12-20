// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// The card is the AMD device whose memory is used most; a driver without a counter leaves it out.
func TestWatchSysfs(t *testing.T) {
	root := t.TempDir()
	add := func(card string, files map[string]string) string {
		d := filepath.Join(root, card, "device")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for n, s := range files {
			if err := os.WriteFile(filepath.Join(d, n), []byte(s+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	add("card0", map[string]string{"vendor": "0x10de", "mem_info_vram_total": "99999999999"})
	add("card1", map[string]string{"vendor": "0x1002", "mem_info_vram_total": "536870912", "gpu_busy_percent": "77"})
	if d, _ := amdCard(filepath.Join(root, "none")); d != "" {
		t.Errorf("a card in an empty folder: %s", d)
	}
	card := add("card2", map[string]string{"vendor": "0x1002", "mem_info_vram_total": "17095983104", "mem_info_vram_used": "14680064000",
		"mem_info_gtt_used": "2147483648", "gpu_busy_percent": "35", "pp_dpm_sclk": "0: 500Mhz\n1: 1200Mhz *\n2: 2970Mhz"})
	tick := make(chan time.Time)
	stop, err := watchSysfs(root, tick)
	if err != nil {
		t.Fatal(err)
	}
	tick <- time.Time{} // taken: stop waits for its sample
	got, err := stop()
	want := []any{"vram_used_mib", 14000, "ram_used_mib", 2048, "busy_before_pct", 35, "busy_pct", 35, "core_mhz", 1200}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %v, want %v", got, err, want)
	}
	os.Remove(filepath.Join(card, "pp_dpm_sclk"))
	if stop, err = watchSysfs(root, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := stop(); err != nil || !reflect.DeepEqual(got, want[:6]) {
		t.Errorf("no sample, no clock: %v %v", got, err)
	}
	// A second card, idle: the first is still the engine's, and the log says that there are two.
	add("card0", map[string]string{"vendor": "0x1002", "mem_info_vram_total": "17095983104", "mem_info_vram_used": "20971520"})
	if stop, err = watchSysfs(root, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := stop(); err != nil || !reflect.DeepEqual(got, append(want[:6:6], "amd_cards", 2)) {
		t.Errorf("two cards: %v %v", got, err)
	}
	// A card that does not say what is used: the largest, not integrated graphics that do.
	os.WriteFile(filepath.Join(root, "card1", "device", "mem_info_vram_used"), []byte("268435456\n"), 0o644)
	os.Remove(filepath.Join(root, "card0", "device", "mem_info_vram_total"))
	os.Remove(filepath.Join(card, "mem_info_vram_used"))
	if d, n := amdCard(root); d != card || n != 1 {
		t.Errorf("no used memory: %s, %d cards", d, n)
	}
	if _, err := watchSysfs(t.TempDir(), nil); err == nil {
		t.Error("no AMD card, no error")
	}
}
