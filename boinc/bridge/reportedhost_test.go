// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// hostStore is the fake BOINC with host records: by pilot, what ReportedHost answers.
type hostStore struct {
	*fakeBOINC
	hosts map[string]protocol.ReportedHost
	err   error
	calls int
	stall bool // each read waits until its context ends (a stalled database)
}

func (s *hostStore) ReportedHost(ctx context.Context, name string) (protocol.ReportedHost, bool, error) {
	s.calls++
	if s.stall {
		<-ctx.Done()
		return protocol.ReportedHost{}, false, ctx.Err()
	}
	h, ok := s.hosts[name]
	return h, ok, s.err
}

// withHosts gives the rig's bridge a store with host records.
func withHosts(r *rig, hosts map[string]protocol.ReportedHost) *hostStore {
	s := &hostStore{fakeBOINC: r.boinc, hosts: hosts}
	r.b.store = s
	return s
}

func TestReportedFromHostRecord(t *testing.T) {
	t.Parallel()
	amd := `{"type": "amd", "model": "AMD Radeon RX 7900 XTX", "count": 1, "ram_mb": 24560, "driver_version": ""}`
	for _, c := range []struct {
		name string
		r    hostRecord
		want protocol.ReportedHost
	}{
		{"BOINC 8.2: host.misc", hostRecord{HostInfo: HostInfo{OS: "Microsoft Windows", Misc: strings.Replace(
			misc("NVIDIA GeForce RTX 4060 Ti", 16380, "57260"), `}]}`, `}, `+amd+`, {"type": "intel", "count": 0}]}`, 1)},
			OSVersion: "Professional x64 Edition, (10.00.22631.00)", PlanClass: "cuda_std", VersionNum: 113, Platform: "windows_x86_64"},
			protocol.ReportedHost{PlanClass: "cuda_std", AppVersion: "113", Platform: "windows_x86_64", OS: "Microsoft Windows",
				OSVersion: "Professional x64 Edition, (10.00.22631.00)", Client: "8.2.4", GPUs: []protocol.ReportedGPU{
					{Type: "nvidia", Model: "NVIDIA GeForce RTX 4060 Ti", Count: 1, VRAMMiB: 16380, Driver: "57260"},
					{Type: "amd", Model: "AMD Radeon RX 7900 XTX", Count: 1, VRAMMiB: 24560}}}},
		{"an older client: serialnum", hostRecord{HostInfo: HostInfo{OS: "Linux", Serial: "[BOINC|7.24.1][CUDA|NVIDIA GeForce RTX 3090|2|24576MB|57260|300][vbox|7.0.10|1|1]"},
			OSVersion: "Ubuntu 24.04.1 LTS [6.8.0-49-generic|libc 2.39]", PlanClass: "cuda_big", VersionNum: 112, Platform: "x86_64-pc-linux-gnu"},
			protocol.ReportedHost{PlanClass: "cuda_big", AppVersion: "112", Platform: "x86_64-pc-linux-gnu", OS: "Linux",
				OSVersion: "Ubuntu 24.04.1 LTS [6.8.0-49-generic|libc 2.39]", Client: "7.24.1", GPUs: []protocol.ReportedGPU{
					{Type: "nvidia", Model: "NVIDIA GeForce RTX 3090", Count: 2, VRAMMiB: 24576, Driver: "57260"}}}},
		{"no cards, no app version", hostRecord{HostInfo: HostInfo{OS: "Linux", Misc: "{}"}}, protocol.ReportedHost{OS: "Linux"}},
	} {
		if got := c.r.reported(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

// After each bind (a held host's too) the bridge reports what BOINC says about the host, cleaned; a pilot
// BOINC has no host row for, or a store that fails, only goes without it.
func TestSyncReportsTheHost(t *testing.T) {
	r := newRig(t)
	r.gw.heldHost = map[string]string{"10": "model check"}
	ids := r.created(t, 3)
	s := withHosts(r, map[string]protocol.ReportedHost{
		ids[0]: {OS: "Linux\n", PlanClass: "cuda_std", GPUs: []protocol.ReportedGPU{{Type: "nvidia", Model: "NVIDIA GeForce RTX 4090", Count: 1, VRAMMiB: 24080}}},
		ids[1]: {OS: "Microsoft Windows", PlanClass: "cuda_std"},
	})
	r.boinc.setJob(ids[0], Job{HasResult: true, ServerState: ServerStateInProgress, User: 7, Host: 9})
	r.boinc.setJob(ids[1], Job{HasResult: true, ServerState: ServerStateInProgress, User: 7, Host: 10})
	r.boinc.setJob(ids[2], Job{HasResult: true, ServerState: ServerStateInProgress, User: 8, Host: 11})
	if err := r.b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if r.b.st.bound != 3 || r.b.st.held != 1 || s.calls != 3 {
		t.Fatalf("bound %d, held %d, host reads %d", r.b.st.bound, r.b.st.held, s.calls)
	}
	if h := r.gw.reportedHosts[ids[0]]; h.OS != "Linux" || len(h.GPUs) != 1 || h.GPUs[0].VRAMMiB != 24080 {
		t.Errorf("reported host %+v", h)
	}
	if h, ok := r.gw.reportedHosts[ids[1]]; !ok || h.OS != "Microsoft Windows" {
		t.Errorf("the held host's pilot: %+v %v", h, ok)
	}
	if _, ok := r.gw.reportedHosts[ids[2]]; ok || len(r.gw.reportedHosts) != 2 {
		t.Errorf("reported a host BOINC has no row for: %v", r.gw.reportedHosts)
	}
	// Once only, at the bind: the next pass binds nothing and reports nothing.
	if err := r.b.Sync(ctx); err != nil || s.calls != 3 {
		t.Fatalf("second pass: %v, host reads %d", err, s.calls)
	}

	// The store fails: the bind stands, the pass has no error, a warning says so.
	more := r.created(t, 1)
	s.err = errors.New("db down")
	r.boinc.setJob(more[0], Job{HasResult: true, ServerState: ServerStateInProgress, User: 7, Host: 12})
	if err := r.b.Sync(ctx); err != nil || r.gw.binds[more[0]] == ([3]string{}) {
		t.Fatalf("store failure: %v, binds %v", err, r.gw.binds)
	}
	if !strings.Contains(r.logs.String(), "level=WARN msg=\"bridge: reported host not read") {
		t.Errorf("no warning:\n%s", r.logs.String())
	}
	// A second failure (a login without the grants fails every read): at debug level only.
	more = r.created(t, 1)
	r.boinc.setJob(more[0], Job{HasResult: true, ServerState: ServerStateInProgress, User: 7, Host: 13})
	if err := r.b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(r.logs.String(), "level=WARN msg=\"bridge: reported host not read"); n != 1 ||
		!strings.Contains(r.logs.String(), "level=DEBUG msg=\"bridge: reported host not read") {
		t.Errorf("warned %d times:\n%s", n, r.logs.String())
	}
}

// A gateway that refuses the report (404: the pilot is gone) or fails: the pilot is bound all the same,
// the pass has no error, and each failure is logged.
func TestSyncReportedHostRefused(t *testing.T) {
	r := newRig(t)
	ids := r.created(t, 3)
	withHosts(r, map[string]protocol.ReportedHost{ids[0]: {OS: "Linux"}, ids[1]: {OS: "Linux"}, ids[2]: {OS: "Linux"}})
	r.gw.reportedHostSt = 404
	r.boinc.setJob(ids[0], Job{HasResult: true, ServerState: ServerStateInProgress, User: 7, Host: 9})
	r.boinc.setJob(ids[1], Job{HasResult: true, ServerState: ServerStateInProgress, User: 7, Host: 10})
	if err := r.b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if r.b.st.bound != 2 || r.gw.pilots[ids[0]].State != protocol.PilotBound || r.gw.pilots[ids[1]].State != protocol.PilotBound {
		t.Fatalf("bound %d", r.b.st.bound)
	}
	if n := strings.Count(r.logs.String(), "reported host not sent"); n != 2 {
		t.Errorf("the 404s logged %d times:\n%s", n, r.logs.String())
	}
	r.gw.reportedHostSt = 500
	r.boinc.setJob(ids[2], Job{HasResult: true, ServerState: ServerStateInProgress, User: 8, Host: 11})
	if err := r.b.Sync(ctx); err != nil || r.gw.pilots[ids[2]].State != protocol.PilotBound {
		t.Fatalf("a failing gateway: %v", err)
	}
	if !strings.Contains(r.logs.String(), "reported host not sent") {
		t.Errorf("no warning for the failure:\n%s", r.logs.String())
	}
	if len(r.gw.reportedHosts) != 0 {
		t.Errorf("stored %v", r.gw.reportedHosts)
	}
}

// A store without host records (another Store) binds as before and reports nothing.
func TestSyncWithoutHostRecords(t *testing.T) {
	r := newRig(t)
	ids := r.created(t, 1)
	r.b.store = storeOnly{r.boinc}
	r.boinc.setJob(ids[0], Job{HasResult: true, ServerState: ServerStateInProgress, User: 7, Host: 9})
	if err := r.b.Sync(ctx); err != nil || r.b.st.bound != 1 || len(r.gw.reportedHosts) != 0 {
		t.Fatalf("%v, bound %d, reported %v", err, r.b.st.bound, r.gw.reportedHosts)
	}
}

// storeOnly hides every method of the fake but the Store's.
type storeOnly struct{ Store }

// A stalled database holds up the pass's reports by reportHostWithin at most, for all of them together:
// every pilot is still bound in the same pass, the first read uses up the time and the rest go without.
func TestSyncReportedHostStalls(t *testing.T) {
	old := reportHostWithin
	reportHostWithin = 100 * time.Millisecond
	t.Cleanup(func() { reportHostWithin = old })
	r := newRig(t)
	ids := r.created(t, 3)
	s := withHosts(r, nil)
	s.stall = true
	for i, id := range ids {
		r.boinc.setJob(id, Job{HasResult: true, ServerState: ServerStateInProgress, User: 7, Host: int64(20 + i)})
	}
	start := time.Now()
	if err := r.b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); r.b.st.bound != 3 || s.calls != 1 || took > 2*time.Second || len(r.gw.binds) != 3 {
		t.Fatalf("bound %d, reads %d, in %v", r.b.st.bound, s.calls, took)
	}
	if !strings.Contains(r.logs.String(), `msg="bridge: reported hosts not read in time; those pilots go without" pilots=2`) {
		t.Errorf("no warning for the pilots skipped:\n%s", r.logs.String())
	}
}
