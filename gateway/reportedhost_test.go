// What a connector reports about a pilot's machine (POST .../pilots/{pid}/reported-host): kept cleaned on the
// pilot's record, shown in its answers, and never read for anything but display.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/hostclass"
	"github.com/aisathome/aisathome/protocol"
)

// reportHost posts body to pilot id's reported-host and returns the status code.
func (r *pilotRig) reportHost(id string, body []byte) int {
	r.t.Helper()
	req := httptest.NewRequest("POST", pilotsPath+"/"+id+"/reported-host", bytes.NewReader(body))
	req.RemoteAddr = "198.51.100.7:4000"
	req.Header.Set("Authorization", "Bearer "+testConnectorKey)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.g.Handler().ServeHTTP(w, req)
	return w.Code
}

// reportedHost is pilot id's reported_host as GET .../pilots/{pid} answers it (nil: none).
func (r *pilotRig) reportedHost(id string) *protocol.ReportedHost {
	r.t.Helper()
	w, _ := r.call("GET", pilotsPath+"/"+id, testConnectorKey, nil, "")
	var a protocol.PilotAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || w.Code != 200 {
		r.t.Fatalf("pilot %s: HTTP %d %v", id, w.Code, err)
	}
	return a.Pilot.ReportedHost
}

func TestPilotReportedHost(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil)
	id, _ := r.create()
	full := []byte(`{"plan_class":"cuda_std","app_version":"113","platform":"windows_x86_64","os":"Microsoft Windows",` +
		`"os_version":"Professional x64 Edition, (10.00.22631.00)","client_version":"8.2.4",` +
		`"gpus":[{"type":"nvidia","model":"NVIDIA GeForce RTX 4060 Ti","count":1,"vram_mib":16380,"driver":"57260"}]}`)

	// Before the bind: not yet a machine to report on.
	if code := r.reportHost(id, full); code != 409 {
		t.Fatalf("before the bind: HTTP %d, want 409", code)
	}
	// An old bridge's bind (no host fields) binds as before, and the record has no reported_host.
	if p := r.bind(id, "5")["pilot"].(map[string]any); p["state"] != "bound" || p["reported_host"] != nil {
		t.Fatalf("bind: %v", p)
	}
	if h := r.reportedHost(id); h != nil {
		t.Fatalf("reported_host before any report: %+v", h)
	}

	if code := r.reportHost(id, full); code != 204 {
		t.Fatalf("report: HTTP %d", code)
	}
	h := r.reportedHost(id)
	want := protocol.ReportedHost{PlanClass: "cuda_std", AppVersion: "113", Platform: "windows_x86_64", OS: "Microsoft Windows",
		OSVersion: "Professional x64 Edition, (10.00.22631.00)", Client: "8.2.4",
		GPUs: []protocol.ReportedGPU{{Type: "nvidia", Model: "NVIDIA GeForce RTX 4060 Ti", Count: 1, VRAMMiB: 16380, Driver: "57260"}}}
	if h == nil || !equalHost(*h, want) {
		t.Fatalf("reported_host %+v, want %+v", h, want)
	}
	// Not in the list, which could outgrow what a connector reads of one answer.
	out := r.want(200, "GET", pilotsPath, testConnectorKey, nil)
	if ps := out["pilots"].([]any); ps[0].(map[string]any)["id"] != id || ps[0].(map[string]any)["reported_host"] != nil {
		t.Errorf("reported_host in the list: %v", ps[0])
	}

	// Control characters, bidi marks and oversized values are cleaned, not refused; counts out of range left out.
	long := strings.Repeat("x", 500)
	dirty, _ := json.Marshal(protocol.ReportedHost{OS: "Linux\n\x1b[31mred\u202e  x", PlanClass: long,
		GPUs: []protocol.ReportedGPU{{Model: "\x00\x07", Count: -3, VRAMMiB: 1 << 30}, {Type: "nvidia", Count: 999, VRAMMiB: 24080},
			{Type: "a"}, {Type: "b"}, {Type: "c"}, {Type: "d"}}})
	if code := r.reportHost(id, dirty); code != 204 {
		t.Fatalf("dirty report: HTTP %d", code)
	}
	h = r.reportedHost(id)
	if h == nil || h.OS != "Linux [31mred x" || h.PlanClass != long[:protocol.ReportedHostTextMax] || h.AppVersion != "" {
		t.Fatalf("cleaned: %+v", h)
	}
	if len(h.GPUs) != protocol.ReportedHostGPUsMax || h.GPUs[0] != (protocol.ReportedGPU{Type: "nvidia", VRAMMiB: 24080}) ||
		h.GPUs[3].Type != "c" {
		t.Fatalf("cleaned cards (the empty one dropped, at most %d): %+v", protocol.ReportedHostGPUsMax, h.GPUs)
	}

	// Refused: an unknown field, a body over the bound, an unknown pilot.
	if code := r.reportHost(id, []byte(`{"os":"Linux","hostname":"box"}`)); code != 400 {
		t.Errorf("unknown field: HTTP %d, want 400", code)
	}
	if code := r.reportHost(id, []byte(`{"os":"`+strings.Repeat("y", protocol.ReportedHostBodyMax)+`"}`)); code != 413 {
		t.Errorf("oversized body: HTTP %d, want 413", code)
	}
	if code := r.reportHost("p-0000000000ff", full); code != 404 {
		t.Errorf("unknown pilot: HTTP %d, want 404", code)
	}

	// An ended pilot that was bound (a held host's, say) takes a report; one that says nothing clears it.
	if _, err := r.g.sci.endPilot("boinc", id, "reported: success", r.clock()); err != nil {
		t.Fatal(err)
	}
	if code := r.reportHost(id, full); code != 204 || r.reportedHost(id) == nil {
		t.Fatalf("ended pilot: HTTP %d", code)
	}
	if code := r.reportHost(id, []byte(`{"os":" \t "}`)); code != 204 || r.reportedHost(id) != nil {
		t.Fatalf("an empty report: HTTP %d, %+v", code, r.reportedHost(id))
	}
	// One ended unsent (never bound) does not.
	other, _ := r.create()
	if _, err := r.g.sci.endPilot("boinc", other, "reported: cancelled", r.clock()); err != nil {
		t.Fatal(err)
	}
	if code := r.reportHost(other, full); code != 409 {
		t.Errorf("never bound: HTTP %d, want 409", code)
	}
}

func equalHost(a, b protocol.ReportedHost) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// A database from before migration 11 keeps its pilots: they read with no reported_host and take one.
func TestScienceDBReportedHostMigration(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, err := openScienceDBWith(dir, scienceMigrations[:10])
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	// Written by hand: this gateway's createPilot reads the column the old schema lacks.
	const id = "p-0000000000aa"
	if _, err = s.db.Exec(`INSERT INTO pilots (id, connector, cred_sha256, state, deadline, created_at, ext_user, ext_host, bound_at)
		VALUES (?, 'boinc', 'x', 'bound', ?, ?, '5', '8', ?)`, id, ptime(now.Add(48*time.Hour)), ptime(now), ptime(now)); err != nil {
		t.Fatal(err)
	}
	s.close()

	if s, err = openScienceDB(dir); err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if v, _ := s.schemaVersion(); v != len(scienceMigrations) {
		t.Fatalf("version %d", v)
	}
	got, err := s.pilot("boinc", id)
	if err != nil || got.State != PilotBound || got.Host != "8" || got.ReportedHost != nil {
		t.Fatalf("old pilot after the migration: %+v %v", got, err)
	}
	if err := s.setReportedHost("boinc", id, protocol.ReportedHost{OS: "Linux", PlanClass: "cuda_std"}); err != nil {
		t.Fatal(err)
	}
	if got, err = s.pilot("boinc", id); err != nil || got.ReportedHost == nil || got.ReportedHost.OS != "Linux" {
		t.Fatalf("after a report: %+v %v", got, err)
	}
}

// What the connector reports is display only: no code of the gateway's but the record (pilots.go), the call
// that keeps it (connector.go), its migration (science_db.go) and the host classes' reader
// (nodechecks_report.go) and the account page's table of nodes (account_connectors.go) names it, so nothing can pick verifiers,
// limits, routing or credit by it. A display that adds a reader (an operator view) adds its file here.
func TestReportedHostReadOnlyForDisplay(t *testing.T) {
	t.Parallel()
	// The host classes' reader (nodechecks_report.go: pilotReport) shows it too: the classes are for reading only.
	// The account page (account_connectors.go: hostName) names a host by its card, to the account whose host it is.
	allowed := map[string]bool{"pilots.go": true, "connector.go": true, "science_db.go": true, "nodechecks_report.go": true,
		"account_connectors.go": true}
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if (bytes.Contains(b, []byte("ReportedHost")) || bytes.Contains(b, []byte("reported_host"))) && !allowed[path] {
			t.Errorf("%s reads the connector's reported host; it is display only (pilots.go)", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The host classes read what the connector reported: a pilot's OS, platform, plan class and app version,
// and the card its plan class runs on with that card's memory. From a database before migration 11 they
// read without it.
func TestPilotReportsReportedHost(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sci, err := openScienceDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sci.close() })
	now := time.Now().UTC()
	p, _, err := sci.createPilot("boinc", "standard", "", "", now.Add(48*time.Hour), 10, 100, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sci.bindPilot("boinc", p.ID, "5", "11", "", "", now); err != nil {
		t.Fatal(err)
	}
	if ok, err := sci.pilotConnected(p.ID, "aisathome-node/0.11.0", now); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := sci.setReportedHost("boinc", p.ID, protocol.ReportedHost{OS: "Microsoft Windows", OSVersion: "Pro x64 Edition", Platform: "windows_x86_64",
		PlanClass: "cuda_std", AppVersion: "113", Client: "8.2.4", GPUs: []protocol.ReportedGPU{
			{Type: "intel", Model: "Intel UHD Graphics 770", Count: 1, VRAMMiB: 32000},
			{Type: "nvidia", Model: "NVIDIA GeForce RTX 4060 Ti", Count: 1, VRAMMiB: 16380, Driver: "57260"}}}); err != nil {
		t.Fatal(err)
	}
	reps, err := ReadPilotReports(filepath.Join(dir, ScienceDBFile), []string{p.ID})
	if err != nil {
		t.Fatal(err)
	}
	want := hostclass.Report{Node: p.ID, Connector: "boinc", Host: "11", Agent: "aisathome-node/0.11.0", Model: "qwen3.8-27b-q3",
		OS: "Microsoft Windows", Platform: "windows_x86_64", PlanClass: "cuda_std", AppVersion: "113",
		GPU: "NVIDIA GeForce RTX 4060 Ti", VRAMMiB: 16380}
	if got := reps[p.ID]; got != want {
		t.Fatalf("pilot report\n%+v\nwant\n%+v", got, want)
	}
	if c := reps[p.ID].Class(); c.Backend != "cuda" || c.OS != "windows" || c.VRAM != "16-23 GB" || c.Engine != "app 113" {
		t.Errorf("class %+v", c)
	}

	// A copy from before migration 11 has no reported_host: its pilots read as before.
	old := t.TempDir()
	o, err := openScienceDBWith(old, scienceMigrations[:10])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.db.Exec(`INSERT INTO pilots (id, connector, cred_sha256, state, deadline, ext_user, ext_host, created_at, agent, tier)
		VALUES ('p-0000000000a2', 'boinc', 'h', 'ended', '2026-01-02T00:00:00.000Z', '5', '12', '2026-01-01T00:00:00.000Z', 'aisathome-node/0.10.0', 'standard')`); err != nil {
		t.Fatal(err)
	}
	o.close()
	reps, err = ReadPilotReports(filepath.Join(old, ScienceDBFile), []string{"p-0000000000a2"})
	if err != nil {
		t.Fatal(err)
	}
	if r := reps["p-0000000000a2"]; r.Host != "12" || r.Agent != "aisathome-node/0.10.0" || r.OS != "" || r.GPU != "" || r.PlanClass != "" {
		t.Errorf("a pre-11 copy's pilot %+v", reps)
	}
}

// The card a report's plan class runs on: of its vendor, the largest; any card's largest without a known
// vendor; none of another vendor. What the gateway already has stays, and a card's model and memory go together.
func TestPilotMachineCard(t *testing.T) {
	t.Parallel()
	nv := protocol.ReportedGPU{Type: "nvidia", Model: "NVIDIA GeForce RTX 3090", Count: 1, VRAMMiB: 24576}
	amd := protocol.ReportedGPU{Type: "amd", Model: "AMD Radeon RX 7800 XT", Count: 1, VRAMMiB: 16368}
	small := protocol.ReportedGPU{Type: "nvidia", Model: "NVIDIA GeForce GTX 1050", Count: 1, VRAMMiB: 2048}
	for _, c := range []struct {
		plan string
		gpus []protocol.ReportedGPU
		want string
	}{
		{"amd_std", []protocol.ReportedGPU{nv, amd}, amd.Model},
		{"cuda_std", []protocol.ReportedGPU{small, amd, nv}, nv.Model},
		{"", []protocol.ReportedGPU{small, amd, nv}, nv.Model},
		{"vulkan_x", []protocol.ReportedGPU{amd, small}, amd.Model},
		{"amd_std", []protocol.ReportedGPU{nv, small}, ""},
		{"cuda_std", []protocol.ReportedGPU{{Type: "nvidia", Driver: "57260"}}, ""}, // nothing to show
	} {
		r := withPilotMachine(hostclass.Report{}, &Pilot{ReportedHost: &protocol.ReportedHost{PlanClass: c.plan, GPUs: c.gpus}})
		if r.GPU != c.want {
			t.Errorf("%q %v: card %q, want %q", c.plan, c.gpus, r.GPU, c.want)
		}
	}
	had := hostclass.Report{OS: "Linux", GPU: "NVIDIA GeForce RTX 4090"}
	r := withPilotMachine(had, &Pilot{ReportedHost: &protocol.ReportedHost{OS: "Microsoft Windows", AppVersion: "113", GPUs: []protocol.ReportedGPU{nv}}})
	if r.OS != "Linux" || r.GPU != "NVIDIA GeForce RTX 4090" || r.VRAMMiB != 0 || r.AppVersion != "113" {
		t.Errorf("over what it had: %+v", r)
	}
	if r := withPilotMachine(had, &Pilot{}); r != had {
		t.Errorf("no report: %+v", r)
	}
}

// The card "By host class" classifies a pilot online, which its connection says nothing about the machine
// of, by its connector's report too.
func TestOpsHostClassReportedHost(t *testing.T) {
	t.Parallel()
	g := newTestGateway(t, Config{StateDir: t.TempDir()})
	t.Cleanup(func() { g.Close() })
	now := time.Now().UTC()
	p, _, err := g.sci.createPilot("boinc", "standard", "", "", now.Add(48*time.Hour), 10, 100, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.sci.bindPilot("boinc", p.ID, "5", "11", "", "", now); err != nil {
		t.Fatal(err)
	}
	if err := g.sci.setReportedHost("boinc", p.ID, protocol.ReportedHost{OS: "Linux", PlanClass: "amd_std", AppVersion: "113",
		GPUs: []protocol.ReportedGPU{{Type: "amd", Model: "AMD Radeon RX 7800 XT", Count: 1, VRAMMiB: 16368}}}); err != nil {
		t.Fatal(err)
	}
	g.checks.add(&usageRecord{Time: now, Node: p.ID, Operator: "op-a", Model: "qwen3.8-27b-q3", Outcome: "ok", Signals: &answerSignals{TPS: 10}})
	online := []opsNode{{ID: p.ID, report: hostclass.Report{Node: p.ID, Agent: "aisathome-node/0.11.0", Connector: "boinc", Host: "11",
		Model: "qwen3.8-27b-q3"}}}
	for name, nodes := range map[string][]opsNode{"online": online, "offline": nil} {
		rows := hostClassRows(nodes, g.checks.snapshot(), nil, g.sci, hostclass.Window{})
		if len(rows) != 1 || rows[0].Cell != "pilot · qwen3.8-27b-q3 · UD-Q3_K_XL · vulkan · linux" || rows[0].GPUs != "AMD Radeon RX 7800 XT" {
			t.Errorf("%s: rows %+v", name, rows)
		}
	}
}
