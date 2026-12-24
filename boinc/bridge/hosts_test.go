// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// testPlanClasses is the project's plan classes as deployed: 24 GB and 16 GB tiers, each for sm_86-89 and
// for Blackwell with its newer driver.
const testPlanClasses = `<plan_classes>
  <plan_class><name>cuda_big</name><gpu_type>nvidia</gpu_type><cuda/><min_nvidia_compcap>806</min_nvidia_compcap>
    <max_nvidia_compcap>809</max_nvidia_compcap><min_driver_version>52560</min_driver_version><min_gpu_ram_mb>23000</min_gpu_ram_mb></plan_class>
  <plan_class><name>cuda_big_bw</name><gpu_type>nvidia</gpu_type><cuda/><min_nvidia_compcap>1200</min_nvidia_compcap>
    <max_nvidia_compcap>1209</max_nvidia_compcap><min_driver_version>57026</min_driver_version><min_gpu_ram_mb>23000</min_gpu_ram_mb></plan_class>
  <plan_class><name>cuda_std</name><gpu_type>nvidia</gpu_type><cuda/><min_nvidia_compcap>806</min_nvidia_compcap>
    <max_nvidia_compcap>809</max_nvidia_compcap><min_driver_version>52560</min_driver_version><min_gpu_ram_mb>15500</min_gpu_ram_mb></plan_class>
  <plan_class><name>cuda_std_bw</name><gpu_type>nvidia</gpu_type><cuda/><min_nvidia_compcap>1200</min_nvidia_compcap>
    <max_nvidia_compcap>1209</max_nvidia_compcap><min_driver_version>57026</min_driver_version><min_gpu_ram_mb>15500</min_gpu_ram_mb></plan_class>
</plan_classes>`

// testOldPlanClasses are the plan classes for the NVIDIA generations before the RTX 30 series (compute
// capability 7.0 to 8.0), which a project adds when it has app versions with an engine built for them.
const testOldPlanClasses = `
  <plan_class><name>cuda_big_old</name><gpu_type>nvidia</gpu_type><cuda/><min_nvidia_compcap>700</min_nvidia_compcap>
    <max_nvidia_compcap>800</max_nvidia_compcap><min_driver_version>52560</min_driver_version><min_gpu_ram_mb>23000</min_gpu_ram_mb></plan_class>
  <plan_class><name>cuda_std_old</name><gpu_type>nvidia</gpu_type><cuda/><min_nvidia_compcap>700</min_nvidia_compcap>
    <max_nvidia_compcap>800</max_nvidia_compcap><min_driver_version>52560</min_driver_version><min_gpu_ram_mb>15500</min_gpu_ram_mb></plan_class>
</plan_classes>`

// testOldWinPlanClasses are the same for Windows: plan classes of their own, because the Windows engine runs
// those cards from PTX, which needs a newer driver (551.61) than the Linux bundle's native code (525.60).
const testOldWinPlanClasses = `
  <plan_class><name>cuda_big_old_win</name><gpu_type>nvidia</gpu_type><cuda/><min_nvidia_compcap>700</min_nvidia_compcap>
    <max_nvidia_compcap>800</max_nvidia_compcap><min_driver_version>55161</min_driver_version><min_gpu_ram_mb>23000</min_gpu_ram_mb></plan_class>
  <plan_class><name>cuda_std_old_win</name><gpu_type>nvidia</gpu_type><cuda/><min_nvidia_compcap>700</min_nvidia_compcap>
    <max_nvidia_compcap>800</max_nvidia_compcap><min_driver_version>55161</min_driver_version><min_gpu_ram_mb>15500</min_gpu_ram_mb></plan_class>
</plan_classes>`

// testOldWinVersions: their app versions, on Windows only.
var testOldWinVersions = []AppVersion{{"cuda_big_old_win", "windows_x86_64", false}, {"cuda_std_old_win", "windows_x86_64", false}}

// testOldVersions: the older generations' classes on Linux only.
var testOldVersions = []AppVersion{{"cuda_big_old", "x86_64-pc-linux-gnu", false}, {"cuda_std_old", "x86_64-pc-linux-gnu", false}}

// testVersions: Linux for every class, Windows only as beta.
var testVersions = []AppVersion{
	{"cuda_big", "x86_64-pc-linux-gnu", false}, {"cuda_big_bw", "x86_64-pc-linux-gnu", false},
	{"cuda_std", "x86_64-pc-linux-gnu", false}, {"cuda_std_bw", "x86_64-pc-linux-gnu", false},
	{"cuda_std", "windows_x86_64", true},
}

func testClasses(t *testing.T) map[string]PlanClass {
	t.Helper()
	p := filepath.Join(t.TempDir(), "plan_class_spec.xml")
	if err := os.WriteFile(p, []byte(testPlanClasses), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := ReadPlanClasses(p)
	if err != nil || len(c) != 4 || c["cuda_std"].MinGPURAM != 15500 || c["cuda_big_bw"].MinDriver != 57026 || c["cuda_std"].MaxCC != 809 {
		t.Fatalf("plan classes %+v %v", c, err)
	}
	return c
}

// misc is host.misc as BOINC 8.2 writes it, with one NVIDIA card.
func misc(model string, ramMB int, driver string) string {
	return `{"client_version": "8.2.4", "gpus": [{"type": "nvidia", "model": "` + model + `", "count": 1, "ram_mb": ` +
		strconv.Itoa(ramMB) + `, "driver_version": "` + driver + `", "opencl_version": "300"}]}`
}

func TestClassify(t *testing.T) {
	t.Parallel()
	classes := testClasses(t)
	linux := func(m string) HostInfo { return HostInfo{OS: "Linux", Misc: m} }
	for _, c := range []struct {
		name string
		h    HostInfo
		want string
	}{
		{"RTX 4090", linux(misc("NVIDIA GeForce RTX 4090", 24080, "57260")), ""},
		{"RTX 4080, standard tier", linux(misc("NVIDIA GeForce RTX 4080", 16375, "55000")), ""},
		{"RTX 5090", linux(misc("NVIDIA GeForce RTX 5090", 32607, "57086")), ""},
		{"RTX 3060, 12 GB", linux(misc("NVIDIA GeForce RTX 3060", 12288, "57260")), protocol.HostGPUMemory},
		{"A100", linux(misc("NVIDIA A100-SXM4-40GB", 40536, "57260")), hostComputeCapability},
		{"Tesla T4", linux(misc("Tesla T4", 15360, "57260")), protocol.HostGPUMemory}, // 15 GiB: memory first
		{"RTX 5000 Ada, an older driver", linux(misc("NVIDIA RTX 5000 Ada Generation", 32760, "55000")), ""},
		{"Quadro RTX 5000 (Turing)", linux(misc("Quadro RTX 5000", 16384, "57260")), hostComputeCapability},
		{"TITAN RTX", linux(misc("NVIDIA TITAN RTX", 24220, "57260")), hostComputeCapability},
		{"RTX 5080, old driver", linux(misc("NVIDIA GeForce RTX 5080", 16303, "56000")), protocol.HostDriver},
		{"RTX 3090, old driver", linux(misc("NVIDIA GeForce RTX 3090", 24576, "51000")), protocol.HostDriver},
		{"RTX 4090 on Windows: beta only", HostInfo{OS: "Microsoft Windows 11", Misc: misc("NVIDIA GeForce RTX 4090", 24080, "57260")}, protocol.HostBetaOnly},
		{"RTX 4090 on a Mac", HostInfo{OS: "Darwin", Misc: misc("NVIDIA GeForce RTX 4090", 24080, "57260")}, protocol.HostPlatform},
		{"AMD only", linux(`{"gpus": [{"type": "amd", "model": "RX 7900", "count": 1, "ram_mb": 24560, "driver_version": "1", "opencl_version": "200"}]}`), protocol.HostNoNvidiaGPU},
		{"no GPU", linux(`{"client_version": "8.2.4"}`), protocol.HostNoNvidiaGPU},
		{"old client, serialnum", HostInfo{OS: "Linux", Serial: "[BOINC|7.24.1][CUDA|NVIDIA GeForce RTX 3090|1|24576MB|57260|300]"}, ""},
		{"old client, small card", HostInfo{OS: "Linux", Serial: "[BOINC|7.24.1][CUDA|NVIDIA GeForce RTX 3060 Ti|1|8191MB|57260|300]"}, protocol.HostGPUMemory},
		{"a model name that breaks the JSON", HostInfo{OS: "Linux", Misc: `{"gpus": [{"model": "a "b" c"}]}`}, protocol.HostNoNvidiaGPU},
	} {
		if got := classify(c.h, testVersions, classes); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Cards older than the RTX 30 series count once the project has plan classes for their compute capability and
// app versions for them; until then, and for cards below the memory floor or older still, nothing changes.
func TestClassifyOlderNvidia(t *testing.T) {
	t.Parallel()
	before := testClasses(t)
	p := filepath.Join(t.TempDir(), "plan_class_spec.xml")
	if err := os.WriteFile(p, []byte(strings.Replace(testPlanClasses, "</plan_classes>", testOldPlanClasses, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	with, err := ReadPlanClasses(p)
	if err != nil || len(with) != 6 || with["cuda_std_old"].MinCC != 700 || with["cuda_big_old"].MaxCC != 800 {
		t.Fatalf("plan classes %+v %v", with, err)
	}
	versions := append(append([]AppVersion{}, testVersions...), testOldVersions...)
	const cc = hostComputeCapability
	for _, c := range []struct {
		name, os, model string
		ramMB           int
		driver          string
		want, wantOld   string // without the older generations' plan classes, and with them
	}{
		{"V100 32 GB", "Linux", "Tesla V100-SXM2-32GB", 32768, "53518", cc, ""},
		{"V100S 32 GB", "Linux", "Tesla V100S-PCIE-32GB", 32768, "53518", cc, ""},
		{"V100 16 GB", "Linux", "Tesla V100-PCIE-16GB", 16384, "53518", cc, ""},
		{"V100 32 GB, PCIe", "Linux", "Tesla V100-PCIE-32GB", 32510, "53518", cc, ""},
		{"Quadro GV100", "Linux", "Quadro GV100", 32508, "53518", cc, ""},
		{"Quadro GP100 (6.0)", "Linux", "Quadro GP100", 16278, "53518", cc, cc},
		{"B300 (10.0)", "Linux", "NVIDIA B300", 270000, "58000", cc, cc},
		{"Tesla M40 24 GB (5.2)", "Linux", "Tesla M40 24GB", 24478, "53518", cc, cc},
		{"TITAN RTX 24 GB", "Linux", "NVIDIA TITAN RTX", 24220, "57260", cc, ""},
		{"A100 40 GB", "Linux", "NVIDIA A100-SXM4-40GB", 40536, "57260", cc, ""},
		{"Quadro RTX 8000", "Linux", "Quadro RTX 8000", 48601, "57260", cc, ""},
		{"Quadro RTX 5000, 16 GB", "Linux", "Quadro RTX 5000", 16384, "57260", cc, ""},
		{"RTX 2080 Ti, 11 GB", "Linux", "NVIDIA GeForce RTX 2080 Ti", 11264, "57260", protocol.HostGPUMemory, protocol.HostGPUMemory},
		{"Tesla T4, 15 GiB", "Linux", "Tesla T4", 15360, "57260", protocol.HostGPUMemory, protocol.HostGPUMemory},
		{"Tesla P40 (6.1)", "Linux", "Tesla P40", 24576, "57260", cc, cc},
		{"H100 (9.0)", "Linux", "NVIDIA H100 80GB HBM3", 81559, "57260", cc, cc},
		{"V100, old driver", "Linux", "Tesla V100-SXM2-32GB", 32768, "47000", cc, protocol.HostDriver},
		{"V100 on Windows: no app version there", "Microsoft Windows 11", "Tesla V100-SXM2-32GB", 32768, "57260", cc, protocol.HostPlatform},
		{"RTX 4090: as before", "Linux", "NVIDIA GeForce RTX 4090", 24080, "57260", "", ""},
		{"RTX 5090: as before", "Linux", "NVIDIA GeForce RTX 5090", 32607, "57086", "", ""},
		{"RTX 2000 Ada (8.9, not an RTX 20)", "Linux", "NVIDIA RTX 2000 Ada Generation", 16380, "57260", "", ""},
		{"RTX 3060, 12 GB: as before", "Linux", "NVIDIA GeForce RTX 3060", 12288, "57260", protocol.HostGPUMemory, protocol.HostGPUMemory},
	} {
		h := HostInfo{OS: c.os, Misc: misc(c.model, c.ramMB, c.driver)}
		if got := classify(h, testVersions, before); got != c.want {
			t.Errorf("%s, without the plan classes: %q, want %q", c.name, got, c.want)
		}
		// The plan classes alone are not enough: no app version for them yet.
		if got := classify(h, testVersions, with); c.wantOld == "" && c.want != "" && got != protocol.HostPlatform {
			t.Errorf("%s, plan classes without app versions: %q, want %q", c.name, got, protocol.HostPlatform)
		}
		if got := classify(h, versions, with); got != c.wantOld {
			t.Errorf("%s, with the plan classes: %q, want %q", c.name, got, c.wantOld)
		}
	}
	// A modern card does not fit the older generations' class, nor an older card a Blackwell one.
	old, bw := with["cuda_std_old"], with["cuda_std_bw"]
	for model, want := range map[string][2]bool{
		"NVIDIA GeForce RTX 4080":        {true, true},
		"NVIDIA GeForce RTX 5080":        {true, false},
		"Tesla V100-PCIE-16GB":           {false, true},
		"NVIDIA A100-SXM4-40GB":          {false, true},
		"NVIDIA RTX 5000 Ada Generation": {true, true},
	} {
		if got := [2]bool{ccOutside(gpu{Model: model}, old), ccOutside(gpu{Model: model}, bw)}; got != want {
			t.Errorf("%s outside cuda_std_old, cuda_std_bw: %v, want %v", model, got, want)
		}
	}
	// So does one with a minimum only: no build has code for an H100.
	if half := (PlanClass{Name: "half", MinCC: 806}); !ccOutside(gpu{Model: "NVIDIA H100 80GB HBM3"}, half) || ccOutside(gpu{Model: "NVIDIA GeForce RTX 4090"}, half) {
		t.Error("a plan class with a minimum only: want the H100 outside and the RTX 4090 inside")
	}
	// A plan class with no compute capability at all stays closed to the named older cards.
	if !ccOutside(gpu{Model: "Tesla V100-SXM2-32GB"}, PlanClass{Name: "open"}) || ccOutside(gpu{Model: "NVIDIA GeForce RTX 4090"}, PlanClass{Name: "open"}) {
		t.Error("a plan class without bounds: want the V100 outside and the RTX 4090 inside")
	}
}

// With AMD plan classes in the project's file an AMD card counts; without them it is no card for the bridge.
func TestClassifyAMD(t *testing.T) {
	t.Parallel()
	classes := testClasses(t)
	classes["amd_big"] = PlanClass{Name: "amd_big", GPUType: "amd", MinGPURAM: 23000}
	classes["amd_std"] = PlanClass{Name: "amd_std", GPUType: "ati", MinGPURAM: 15500}
	versions := append([]AppVersion{{"amd_std", "windows_x86_64", false}, {"amd_std", "x86_64-pc-linux-gnu", true}}, testVersions...)
	amd := func(model string, ram int) string {
		return strings.Replace(misc(model, ram, ""), `"nvidia"`, `"amd"`, 1)
	}
	both := func(nvidia, amd string) string {
		return `{"gpus": [` + strings.TrimSuffix(strings.SplitN(nvidia, "[", 2)[1], "]}") + "," + strings.SplitN(amd, "[", 2)[1]
	}
	const win = "Microsoft Windows 11"
	for _, c := range []struct {
		name string
		h    HostInfo
		want string
	}{
		{"RX 9070 XT on Windows", HostInfo{OS: win, Misc: amd("AMD Radeon RX 9070 XT", 16304)}, ""},
		{"RX 9070 XT on Linux: beta only", HostInfo{OS: "Linux", Misc: amd("AMD Radeon RX 9070 XT", 16304)}, protocol.HostBetaOnly},
		{"RX 6700 XT, 12 GB", HostInfo{OS: win, Misc: amd("AMD Radeon RX 6700 XT", 12272)}, protocol.HostGPUMemory},
		{"integrated, reporting the RAM", HostInfo{OS: win, Misc: amd("AMD Radeon(TM) Graphics", 37000)}, hostIntegratedGPU},
		{"two cards (the client counts equal ones)", HostInfo{OS: win, Misc: strings.Replace(amd("AMD Radeon RX 9070 XT", 16304), `"count": 1`, `"count": 2`, 1)}, ""},
		{"workstation card", HostInfo{OS: win, Misc: amd("AMD Radeon (TM) Pro VII", 16364)}, ""},
		{"a name it does not know", HostInfo{OS: win, Misc: amd("gfx1201", 16304)}, ""},
		{"old client, serialnum", HostInfo{OS: win, Serial: "[BOINC|7.24.1][CAL|AMD Radeon RX 6800|1|16368MB|1.4.1848|200]"}, ""},
		{"integrated beside an NVIDIA card that fits", HostInfo{OS: "Linux",
			Misc: both(misc("NVIDIA GeForce RTX 4090", 24080, "57260"), amd("AMD Radeon(TM) Graphics", 37000))}, ""},
		{"integrated beside a small NVIDIA card", HostInfo{OS: "Linux",
			Misc: both(misc("NVIDIA GeForce RTX 3060", 12288, "57260"), amd("AMD Radeon(TM) Graphics", 37000))}, protocol.HostGPUMemory},
		{"no GPU", HostInfo{OS: win, Misc: `{}`}, protocol.HostNoNvidiaGPU},
	} {
		if got := classify(c.h, versions, classes); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestCensus(t *testing.T) {
	t.Parallel()
	classes := testClasses(t)
	hosts := []HostInfo{
		{ID: 1, OS: "Linux", Misc: misc("NVIDIA GeForce RTX 4090", 24080, "57260")}, // busy
		{ID: 2, OS: "Linux", Misc: misc("NVIDIA GeForce RTX 4090", 24080, "57260")}, // idle, fits
		{ID: 3, OS: "Linux", Misc: misc("NVIDIA GeForce RTX 3060", 12288, "57260")},
		{ID: 4, OS: "Linux", Misc: misc("NVIDIA GeForce RTX 3060", 12288, "57260")},
		{ID: 5, OS: "Microsoft Windows 11", Misc: misc("NVIDIA GeForce RTX 4080", 16375, "57260")},
		{ID: 6, OS: "Linux", Misc: `{}`},
	}
	r := census(hosts, map[int64]bool{1: true, 9: true}, testVersions, classes, 15*time.Minute)
	want := protocol.HostReport{WindowMinutes: 15, Asked: 6, Busy: 1, EligibleIdle: 1,
		Ineligible: map[string]int{protocol.HostGPUMemory: 2, protocol.HostBetaOnly: 1, protocol.HostNoNvidiaGPU: 1}}
	if r.WindowMinutes != want.WindowMinutes || r.Asked != want.Asked || r.Busy != want.Busy || r.EligibleIdle != want.EligibleIdle || !maps.Equal(r.Ineligible, want.Ineligible) {
		t.Errorf("%+v, want %+v", r, want)
	}
}

// censusStore is the fake project with a host table.
type censusStore struct {
	*fakeBOINC
	hosts    []HostInfo
	busy     map[int64]bool
	versions []AppVersion
	since    time.Time
}

func (s *censusStore) ContactedHosts(_ context.Context, since time.Time) ([]HostInfo, error) {
	s.since = since
	return s.hosts, nil
}
func (s *censusStore) BusyHosts(context.Context) (map[int64]bool, error) { return s.busy, nil }
func (s *censusStore) AppVersions(context.Context) ([]AppVersion, error) { return s.versions, nil }

// The bridge posts the counts every host_report_minutes when host_report is on, and a gateway before the
// report (404) is no error.
func TestBridgeHosts(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *Config) { c.HostReport = true })
	if err := os.WriteFile(filepath.Join(r.cfg.ProjectDir, "plan_class_spec.xml"), []byte(testPlanClasses), 0o644); err != nil {
		t.Fatal(err)
	}
	cs := &censusStore{fakeBOINC: r.boinc, versions: testVersions, busy: map[int64]bool{1: true},
		hosts: []HostInfo{{ID: 1, OS: "Linux", Misc: misc("NVIDIA GeForce RTX 4090", 24080, "57260")},
			{ID: 2, OS: "Linux", Misc: misc("NVIDIA GeForce RTX 3060", 12288, "57260")}}}
	r.b.store = cs
	ctx := context.Background()
	if err := r.b.Hosts(ctx); err != nil {
		t.Fatal(err)
	}
	if !cs.since.Equal(r.clk.now().Add(-15*time.Minute)) || len(r.gw.hosts) != 1 || r.gw.hosts[0].Busy != 1 || r.gw.hosts[0].Ineligible[protocol.HostGPUMemory] != 1 {
		t.Fatalf("since %s, posted %+v", cs.since, r.gw.hosts)
	}
	r.clk.add(4 * time.Minute)
	r.b.Hosts(ctx)
	if len(r.gw.hosts) != 1 {
		t.Fatal("posted again before host_report_minutes")
	}
	r.clk.add(time.Minute)
	r.gw.hostsSt = 404
	if err := r.b.Hosts(ctx); err != nil {
		t.Fatalf("a gateway before the report: %v", err)
	}
	if out := r.logs.String(); !strings.Contains(out, "bridge hosts") || !strings.Contains(out, "takes no host report") {
		t.Errorf("log: %s", out)
	}
	for _, s := range []string{"RTX", "4090", "Linux"} {
		if strings.Contains(r.logs.String(), s) {
			t.Errorf("the log names a host's %q", s)
		}
	}

	off := newRig(t)
	off.b.store = &censusStore{fakeBOINC: off.boinc}
	if err := off.b.Hosts(ctx); err != nil || len(off.gw.hosts) != 0 {
		t.Errorf("host_report off: %v %+v", err, off.gw.hosts)
	}
}

// The older generations on Windows: plan classes of their own name with the driver minimum of the Windows
// engine's PTX. A Windows host is held to that minimum and a Linux host to its own, lower one; without the
// Windows classes and their app versions a Windows host stays outside.
func TestClassifyOlderNvidiaWindows(t *testing.T) {
	t.Parallel()
	spec := strings.Replace(testPlanClasses, "</plan_classes>", strings.Replace(testOldPlanClasses, "</plan_classes>", testOldWinPlanClasses, 1), 1)
	p := filepath.Join(t.TempDir(), "plan_class_spec.xml")
	if err := os.WriteFile(p, []byte(spec), 0o644); err != nil {
		t.Fatal(err)
	}
	classes, err := ReadPlanClasses(p)
	if err != nil || len(classes) != 8 || classes["cuda_std_old_win"].MinDriver != 55161 || classes["cuda_big_old_win"].MinCC != 700 || classes["cuda_big_old_win"].MaxCC != 800 {
		t.Fatalf("plan classes %+v %v", classes, err)
	}
	linuxOnly := append(append([]AppVersion{}, testVersions...), testOldVersions...)
	both := append(append([]AppVersion{}, linuxOnly...), testOldWinVersions...)
	betaWin := append(append([]AppVersion{}, linuxOnly...), AppVersion{"cuda_big_old_win", "windows_x86_64", true})
	const win = "Microsoft Windows 11"
	for _, c := range []struct {
		name, os, model string
		ramMB           int
		driver          string
		versions        []AppVersion
		want            string
	}{
		{"TITAN RTX, driver 551.61", win, "NVIDIA TITAN RTX", 24220, "55161", both, ""},
		{"TITAN RTX, driver 566.36", win, "NVIDIA TITAN RTX", 24220, "56636", both, ""},
		{"V100 32 GB", win, "Tesla V100-SXM2-32GB", 32768, "55161", both, ""},
		{"A100 40 GB", win, "NVIDIA A100-SXM4-40GB", 40536, "57260", both, ""},
		{"Quadro RTX 5000, 16 GB", win, "Quadro RTX 5000", 16384, "55161", both, ""},
		{"TITAN RTX, driver 551.52: too old for PTX", win, "NVIDIA TITAN RTX", 24220, "55152", both, protocol.HostDriver},
		{"TITAN RTX, driver 538.78: Linux's minimum is not Windows's", win, "NVIDIA TITAN RTX", 24220, "53878", both, protocol.HostDriver},
		{"Quadro RTX 5000, driver 527.41", win, "Quadro RTX 5000", 16384, "52741", both, protocol.HostDriver},
		{"TITAN RTX on Linux, driver 535: Windows's minimum is not Linux's", "Linux", "NVIDIA TITAN RTX", 24220, "53518", both, ""},
		{"TITAN RTX on Linux, driver 470", "Linux", "NVIDIA TITAN RTX", 24220, "47000", both, protocol.HostDriver},
		{"TITAN RTX, no Windows app version", win, "NVIDIA TITAN RTX", 24220, "56636", linuxOnly, protocol.HostPlatform},
		{"TITAN RTX, a beta Windows app version only", win, "NVIDIA TITAN RTX", 24220, "56636", betaWin, protocol.HostBetaOnly},
		{"Quadro RTX 5000, the 24 GB class's beta only", win, "Quadro RTX 5000", 16384, "56636", betaWin, protocol.HostPlatform},
		{"RTX 2080 Ti, 11 GB", win, "NVIDIA GeForce RTX 2080 Ti", 11264, "56636", both, protocol.HostGPUMemory},
		{"Tesla P40 (6.1)", win, "Tesla P40", 24576, "56636", both, hostComputeCapability},
		{"RTX 4090 on Windows: as before", win, "NVIDIA GeForce RTX 4090", 24080, "57260", both, protocol.HostBetaOnly},
		{"RTX 3090 on Windows, driver 512: as before", win, "NVIDIA GeForce RTX 3090", 24576, "51215", both, protocol.HostDriver},
		{"RTX 4090 on Linux: as before", "Linux", "NVIDIA GeForce RTX 4090", 24080, "57260", both, ""},
		{"RTX 4090 on a Mac, old driver: the platform first", "Darwin", "NVIDIA GeForce RTX 4090", 24080, "47000", both, protocol.HostPlatform},
	} {
		if got := classify(HostInfo{OS: c.os, Misc: misc(c.model, c.ramMB, c.driver)}, c.versions, classes); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
