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
