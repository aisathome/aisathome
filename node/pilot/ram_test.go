// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"context"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

func writePrefs(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The client's limit: its defaults, the account's preferences (any venue), the volunteer's override
// on top, 0 as no limit, the lower of the in-use and not-in-use limits.
func TestClientRAMPct(t *testing.T) {
	for _, c := range []struct {
		name             string
		global, override string
		want             float64
		from             string
	}{
		{name: "no files", want: 50, from: "the client's defaults"},
		{name: "account prefs", global: `<global_preferences>
   <source_project>https://example.org/</source_project>
   <ram_max_used_busy_pct>40.000000</ram_max_used_busy_pct>
   <ram_max_used_idle_pct>80.000000</ram_max_used_idle_pct>
</global_preferences>`, want: 40, from: "global_prefs.xml"},
		{name: "a venue's lower limit counts", global: `<global_preferences>
   <ram_max_used_busy_pct>60</ram_max_used_busy_pct>
   <venue name="work"><ram_max_used_busy_pct>25</ram_max_used_busy_pct></venue>
</global_preferences>`, want: 25, from: "global_prefs.xml"},
		{name: "override on top", global: `<global_preferences><ram_max_used_busy_pct>30</ram_max_used_busy_pct></global_preferences>`,
			override: `<global_preferences><ram_max_used_busy_pct>70</ram_max_used_busy_pct></global_preferences>`,
			want:     70, from: "global_prefs.xml and global_prefs_override.xml"},
		{name: "idle lower than busy", override: `<global_preferences>
<ram_max_used_busy_pct>90</ram_max_used_busy_pct><ram_max_used_idle_pct>35</ram_max_used_idle_pct>
</global_preferences>`, want: 35, from: "global_prefs_override.xml"},
		{name: "0 is no limit", override: `<global_preferences><ram_max_used_busy_pct>0</ram_max_used_busy_pct><ram_max_used_idle_pct>0</ram_max_used_idle_pct></global_preferences>`,
			want: 100, from: "global_prefs_override.xml"},
		{name: "junk values ignored", override: `<global_preferences><ram_max_used_busy_pct>lots</ram_max_used_busy_pct><ram_max_used_idle_pct>-5</ram_max_used_idle_pct></global_preferences>`,
			want: 50, from: "global_prefs_override.xml"},
		{name: "a broken file is skipped", global: `<global_preferences><ram_max_used_busy_pct>20</ram_max_used_busy_pct></global_preferences>`,
			override: `<global_preferences><ram_max_used_busy_pct>80`, want: 20, from: "global_prefs.xml"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.global != "" {
				writePrefs(t, dir, clientPrefsFile, c.global)
			}
			if c.override != "" {
				writePrefs(t, dir, clientPrefsOverride, c.override)
			}
			got, from := clientRAMPct(dir)
			if got != c.want || from != c.from {
				t.Errorf("got %g from %q, want %g from %q", got, from, c.want, c.from)
			}
		})
	}
	if got, from := clientRAMPct(""); got != 50 || !strings.Contains(from, "no BOINC folder") {
		t.Errorf("no folder: %g %q", got, from)
	}
}

// The cache: the whole pilot within half the client's limit, capped, none when too small.
func TestBoincCacheRAM(t *testing.T) {
	for _, c := range []struct {
		ramMiB int
		pct    float64
		want   int
	}{
		{31850, 50, maxCacheRAMMiB},       // the 32 GB host of 2026-11-28 (the client saw 33.4 GB), defaults: 4890, capped
		{31850, 90, maxCacheRAMMiB},       // the same, with a 90 % limit
		{65536, 50, maxCacheRAMMiB},       // 64 GB
		{262144, 100, maxCacheRAMMiB},     // capped
		{24576, 50, maxCacheRAMMiB},       // 24 GB: 3072, just the cap
		{16384, 50, 1024},                 // 16 GB
		{15990, 50, 925},                  // 16 GB as Linux sees it
		{16384, 40, 0},                    // too little for a useful cache
		{0, 50, setup.CacheRAMUnknownMiB}, // RAM unknown
		{8192, 100, minCacheRAMMiB + 512}, // 8 GB, no limit: 4096 - 3072
		{12288, 50, 0},                    // below the base
	} {
		if got := boincCacheRAM(c.ramMiB, c.pct); got != c.want {
			t.Errorf("%d MiB at %g%%: %d, want %d", c.ramMiB, c.pct, got, c.want)
		}
	}
}

// The memory the work unit declares to BOINC (rsc_memory_bound in boinc/templates/pilot_in.xml, the
// only work-unit template) is what the pilot uses at most: its base and the largest cache it ever
// gives the engine, on any machine and with any --cache-ram (a work unit may set it). It fits the
// scheduler's test on an 8 GB host (90 % usable) and the client's in-use limit on a 16 GB one (50 %).
func TestMemoryBound(t *testing.T) {
	var tmpl struct {
		Bound string `xml:"workunit>rsc_memory_bound"`
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "boinc", "templates", "pilot_in.xml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal(b, &tmpl); err != nil {
		t.Fatal(err)
	}
	bound, err := strconv.ParseFloat(tmpl.Bound, 64)
	if err != nil || bound != pilotMemoryBoundMiB<<20 {
		t.Fatalf("pilot_in.xml's rsc_memory_bound %q, want %d (pilotMemoryBoundMiB MiB)", tmpl.Bound, pilotMemoryBoundMiB<<20)
	}
	most := 0
	for ram := 1024; ram <= 1<<20; ram += 512 {
		for _, pct := range []float64{10, 25, 50, 75, 90, 100} {
			most = max(most, boincCacheRAM(ram, pct))
		}
	}
	most = max(most, boincCacheRAM(0, 50))
	for _, opt := range []int{1, 2048, maxCacheRAMMiB, maxCacheRAMMiB + 1, 16384, 1 << 30} {
		c, from := cacheRAM(Options{CacheRAMMiB: opt}, 65536)
		most = max(most, c)
		if opt > maxCacheRAMMiB && (c != maxCacheRAMMiB || !strings.Contains(from, "capped")) {
			t.Errorf("--cache-ram %d: %d MiB (%s)", opt, c, from)
		}
	}
	if pilotBaseRAMMiB+most > pilotMemoryBoundMiB {
		t.Errorf("the pilot may use %d MiB, more than the %d MiB it declares", pilotBaseRAMMiB+most, pilotMemoryBoundMiB)
	}
	for _, h := range []struct {
		ramMiB int
		pct    float64
	}{{8192, 90}, {15990, 50}} {
		if float64(h.ramMiB)*h.pct/100 < pilotMemoryBoundMiB {
			t.Errorf("a %d MiB host at %g%% cannot take the %d MiB the pilot declares", h.ramMiB, h.pct, pilotMemoryBoundMiB)
		}
	}
}

func TestClientDir(t *testing.T) {
	cases := map[string]string{ // slash-separated; FromSlash makes them this platform's paths
		"/var/lib/boinc/slots/3":  "/var/lib/boinc",
		"/var/lib/boinc/slots/12": "/var/lib/boinc",
		"/var/lib/boinc/projects": "",
		"/tmp/x":                  "",
	}
	if runtime.GOOS == "windows" {
		// The Windows client's data folder.
		cases[`C:\ProgramData\BOINC\slots\3`] = `C:\ProgramData\BOINC`
		cases[`D:\BOINC data\slots\0`] = `D:\BOINC data`
		cases[`C:\ProgramData\BOINC\projects`] = ""
	}
	for in, want := range cases {
		if got := clientDir(filepath.FromSlash(in)); got != filepath.FromSlash(want) {
			t.Errorf("%q: %q, want %q", in, got, filepath.FromSlash(want))
		}
	}
	if got := clientDir(""); got != "" {
		t.Errorf("empty: %q", got)
	}
}

func TestCacheRAMOption(t *testing.T) {
	dir := t.TempDir()
	writePrefs(t, dir, clientPrefsOverride, `<global_preferences><ram_max_used_busy_pct>50</ram_max_used_busy_pct></global_preferences>`)
	if c, from := cacheRAM(Options{CacheRAMMiB: -1, BOINCDir: dir}, 32768); c != 0 || from != "--cache-ram 0" {
		t.Errorf("none: %d %q", c, from)
	}
	if c, from := cacheRAM(Options{CacheRAMMiB: 2000, BOINCDir: dir}, 32768); c != 2000 || from != "--cache-ram" {
		t.Errorf("given: %d %q", c, from)
	}
	c, from := cacheRAM(Options{BOINCDir: dir}, 32768)
	if c != maxCacheRAMMiB || !strings.Contains(from, "50% of 32768 MiB") || !strings.Contains(from, "global_prefs_override.xml") ||
		strings.Contains(from, dir) {
		t.Errorf("by the client's limit: %d %q", c, from)
	}
}

// A pilot hands the engine the cache its BOINC client's limit allows, and logs it without a path.
func TestPilotCacheFromClientPrefs(t *testing.T) {
	r := newRig(t)
	boinc := t.TempDir()
	writePrefs(t, boinc, clientPrefsOverride, `<global_preferences><ram_max_used_busy_pct>50</ram_max_used_busy_pct></global_preferences>`)
	r.o.BOINCDir = boinc
	r.o.IdleExit = 200 * time.Millisecond
	got := -1
	newEngine := r.d.NewEngine
	r.d.NewEngine = func(cmd engine.Command, s setup.EngineSettings, out io.Writer, onExit func(error, time.Duration)) Engine {
		got = s.CacheRAMMiB
		return newEngine(cmd, s, out, onExit)
	}
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle {
		t.Fatalf("%+v", res)
	}
	if want := boincCacheRAM(setup.SystemRAMMiB(), 50); got != want {
		t.Errorf("engine's cache %d MiB, want %d", got, want)
	}
	logs := r.logs()
	if !strings.Contains(logs, "msg=\"prompt cache\"") || strings.Contains(logs, boinc) {
		t.Errorf("log should name the cache and no folder:\n%s", logs)
	}
}

// A preferences file larger than clientPrefsMaxBytes is not read in part: it counts as broken.
func TestClientPrefsTooLarge(t *testing.T) {
	dir := t.TempDir()
	body := `<global_preferences><ram_max_used_busy_pct>60</ram_max_used_busy_pct></global_preferences>` +
		strings.Repeat(" ", clientPrefsMaxBytes) +
		`<global_preferences><ram_max_used_busy_pct>10</ram_max_used_busy_pct></global_preferences>`
	writePrefs(t, dir, clientPrefsFile, body)
	if got, from := clientRAMPct(dir); got != 50 || from != "the client's defaults" {
		t.Errorf("a file past the limit: %g from %q, want the defaults", got, from)
	}
}

// Only the preferences' own elements count: those at the top of <global_preferences> and those of a
// <venue> there, never the same tag nested in some other element, and nothing outside the root.
func TestClientPrefsOnlyTheirOwnElements(t *testing.T) {
	for name, body := range map[string]string{
		"inside another element": `<global_preferences><ram_max_used_busy_pct>60</ram_max_used_busy_pct>
<extra><ram_max_used_busy_pct>5</ram_max_used_busy_pct></extra></global_preferences>`,
		"inside a nested venue": `<global_preferences><ram_max_used_busy_pct>60</ram_max_used_busy_pct>
<venue name="home"><other><ram_max_used_busy_pct>5</ram_max_used_busy_pct></other></venue></global_preferences>`,
		"another root": `<global_preferences><ram_max_used_busy_pct>60</ram_max_used_busy_pct></global_preferences>
<something_else><ram_max_used_busy_pct>5</ram_max_used_busy_pct></something_else>`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writePrefs(t, dir, clientPrefsFile, body)
			if got, _ := clientRAMPct(dir); got != 60 {
				t.Errorf("%g, want 60 (the top-level value only)", got)
			}
		})
	}
	dir := t.TempDir()
	writePrefs(t, dir, clientPrefsFile, `<venue name="x"><ram_max_used_busy_pct>5</ram_max_used_busy_pct></venue>`)
	if got, _ := clientRAMPct(dir); got != 50 {
		t.Errorf("no <global_preferences> root: %g, want the default 50", got)
	}
}
