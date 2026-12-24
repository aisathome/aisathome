// The host report: how many of the BOINC hosts that contacted the scheduler lately run one of the bridge's
// pilots, how many idle ones could run one, and why the others cannot. The counts go to the gateway (POST
// /v1/connectors/{id}/hosts), which shows them in /v1/stats/pressure and names no_eligible_hosts from them
// when pilots wait unsent and no idle host fits. Counts only: no host, user or address leaves the bridge.
//
// What the database shows, and what it does not. A host's rpc_time is its last scheduler contact: a client
// that wants GPU work asks every few minutes, so a host that contacted the scheduler in the window but
// runs none of the bridge's pilots asked and got none, or did not want GPU work (its preferences, a
// suspended client): the database cannot tell. host.misc (BOINC 8.2 and later; serialnum before) has each
// GPU type's model, count, memory and driver, but no compute capability, so that is judged from the
// card's name (ccOutside): an A100, a V100 or a TITAN RTX counts once the project has a plan class whose
// compute capabilities include it. The plan classes' thresholds come from the project's plan_class_spec.xml; a
// host passes a plan class if one card fits its memory, driver and compute capability and a released app
// version of the bridge's apps for that class exists for the host's OS family. AMD cards count once the
// file has AMD plan classes; integrated graphics, which those keep out by their speed (not in the
// database), are told by their name. Beta app versions reach
// only users who chose them, so a host that fits only those counts as beta_only.
//
// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/protocol"
)

// HostCensus reads what the host report needs. The MySQL store has it.
type HostCensus interface {
	// ContactedHosts returns the hosts whose last scheduler contact (rpc_time) is since or later.
	ContactedHosts(ctx context.Context, since time.Time) ([]HostInfo, error)
	// BusyHosts returns the ids of the hosts that run one of the bridge's pilots (a result in progress).
	BusyHosts(ctx context.Context) (map[int64]bool, error)
	// AppVersions returns the bridge's apps' app versions that are not deprecated.
	AppVersions(ctx context.Context) ([]AppVersion, error)
}

// HostInfo is a host as the report reads it; it never leaves the bridge.
type HostInfo struct {
	ID     int64
	OS     string // os_name: "Linux", "Microsoft Windows", "Darwin", ...
	Misc   string // misc: JSON with "gpus"
	Serial string // serialnum: "[CUDA|name|count|memMB|driver|...]" from clients before misc
}

// AppVersion is one app version of the bridge's apps: its plan class, platform name and beta flag.
type AppVersion struct {
	PlanClass, Platform string
	Beta                bool
}

// PlanClass is a plan class's thresholds, from plan_class_spec.xml (sched/plan_class_spec.cpp units:
// compute capability major*100+minor, driver major*100+minor, memory MiB).
type PlanClass struct {
	Name      string `xml:"name"`
	GPUType   string `xml:"gpu_type"`
	MinCC     int    `xml:"min_nvidia_compcap"`
	MaxCC     int    `xml:"max_nvidia_compcap"`
	MinDriver int    `xml:"min_driver_version"`
	MinGPURAM int    `xml:"min_gpu_ram_mb"`
}

// gpuType is the class's GPU type as host.misc names it.
func (c PlanClass) gpuType() string {
	if c.GPUType == "ati" { // BOINC's other name for it
		return "amd"
	}
	return c.GPUType
}

// ReadPlanClasses reads plan_class_spec.xml.
func ReadPlanClasses(path string) (map[string]PlanClass, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Classes []PlanClass `xml:"plan_class"`
	}
	if err := xml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	out := map[string]PlanClass{}
	for _, c := range doc.Classes {
		out[strings.TrimSpace(c.Name)] = c
	}
	return out, nil
}

// gpu is one GPU type of a host.
type gpu struct {
	Type   string `json:"type"`
	Model  string `json:"model"`
	Count  int    `json:"count"`
	RAMMB  int    `json:"ram_mb"`
	Driver string `json:"driver_version"`
}

// serialGPU: the NVIDIA and AMD parts of serialnum, "[CUDA|NVIDIA GeForce RTX 3060 Ti|1|8191MB|57260|300]"
// and "[CAL|AMD Radeon RX 6800|1|16368MB|1.4.1848|200]".
var serialGPU = map[string]*regexp.Regexp{
	"nvidia": regexp.MustCompile(`\[CUDA\|([^|\]]*)\|(\d+)\|(\d+)MB\|(\d+)`),
	"amd":    regexp.MustCompile(`\[CAL\|([^|\]]*)\|(\d+)\|(\d+)MB\|([^|\]]*)`),
}

// gpuOf returns the host's cards of a type, "nvidia" or "amd" (BOINC reports the best one of a type, and how
// many there are).
func gpuOf(h HostInfo, typ string) (gpu, bool) {
	var misc struct {
		GPUs []gpu `json:"gpus"`
	}
	if json.Unmarshal([]byte(h.Misc), &misc) == nil && len(misc.GPUs) > 0 {
		for _, g := range misc.GPUs {
			if g.Type == typ && g.Count > 0 {
				return g, true
			}
		}
		return gpu{}, false
	}
	if m := serialGPU[typ].FindStringSubmatch(h.Serial); m != nil {
		n, _ := strconv.Atoi(m[2])
		ram, _ := strconv.Atoi(m[3])
		return gpu{Type: typ, Model: m[1], Count: n, RAMMB: ram, Driver: m[4]}, n > 0
	}
	return gpu{}, false
}

// namedCC is the compute capability (BOINC's units: major*100+minor) of the NVIDIA cards that are not an RTX
// 30, 40 or 50, by name: what the database cannot show (it has no compute capability). Data-centre and older
// cards; the first match counts. No build of the node's has code for 9.0, 10.0 or anything below 7.0, and the
// GTX cards (7.5 at most) all have too little memory.
var namedCC = []struct {
	re *regexp.Regexp
	cc int
}{
	{regexp.MustCompile(`(?i)\b(B100|B200|B300|GB200|GB300)\b`), 1000},          // Blackwell data-centre
	{regexp.MustCompile(`(?i)\b(H100|H200|H800|GH200)\b`), 900},                 // Hopper
	{regexp.MustCompile(`(?i)\b(A100|A30|A800)\b`), 800},                        // Ampere data-centre (A10 and A40 are 8.6)
	{regexp.MustCompile(`(?i)\b(TITAN RTX|Quadro RTX|RTX 20[6-8]0|T4)\b`), 705}, // Turing
	{regexp.MustCompile(`(?i)\b(G?V100S?|TITAN V)\b`), 700},                     // Volta
	{regexp.MustCompile(`(?i)\bG?P100\b`), 600},                                 // Pascal: Tesla P100, Quadro GP100
	{regexp.MustCompile(`(?i)\b(P40|Quadro P[0-9]+|Tesla P[0-9]+)\b`), 601},     // Pascal
	{regexp.MustCompile(`(?i)\bGTX\b`), 705},                                    // GTX 16 is 7.5, the others lower
	{regexp.MustCompile(`(?i)\b(Quadro [KM][0-9]+|Tesla [KM][0-9]+)\b`), 502},   // Maxwell and Kepler
}

// blackwell: an RTX 50 or RTX PRO Blackwell card (compute capability 12.x); ada: an RTX Ada card (8.9), whose
// name may look like an RTX 20's or an RTX 50's (RTX 2000 Ada, RTX 5000 Ada).
var (
	blackwell = regexp.MustCompile(`(?i)\b(RTX 50[0-9]0|Blackwell)\b`)
	ada       = regexp.MustCompile(`(?i)\bAda\b`)
)

// ccRange is the compute capability of card g, judged from its name, as a range, and whether the name is one of
// namedCC's. A name it does not know is taken for an RTX 30 or 40 (8.6 to 8.9), so the report errs towards
// eligible.
func ccRange(g gpu) (lo, hi int, named bool) {
	if ada.MatchString(g.Model) {
		return 809, 809, false // the RTX 2000 to 6000 Ada, whose numbers look like older or newer cards'
	}
	for _, n := range namedCC {
		if n.re.MatchString(g.Model) {
			return n.cc, n.cc, true
		}
	}
	if blackwell.MatchString(g.Model) {
		return 1200, 1209, false
	}
	return 806, 809, false
}

// ccOutside says whether card g's compute capability, judged from its name, is outside [min, max] (0: no bound).
// A card of namedCC fits only a plan class that sets both bounds: one that leaves either open is taken to be
// for the cards the project's first CUDA build has code for, whatever it leaves unsaid (no build has code for
// an H100, which a minimum of 8.6 alone would let in).
func ccOutside(g gpu, c PlanClass) bool {
	lo, hi, named := ccRange(g)
	if named && (c.MinCC == 0 || c.MaxCC == 0) {
		return true
	}
	return c.MinCC > hi || (c.MaxCC > 0 && c.MaxCC < lo)
}

// osFamily of a host's os_name or an app version's platform: "linux", "windows", "darwin", or "".
func osFamily(s string) string {
	s = strings.ToLower(s)
	switch {
	case strings.Contains(s, "linux"):
		return "linux"
	case strings.Contains(s, "windows"):
		return "windows"
	case strings.Contains(s, "darwin"), strings.Contains(s, "apple"), strings.Contains(s, "mac"):
		return "darwin"
	}
	return ""
}

// classify says why host h cannot run one of the bridge's pilots, or "" when it can. A host with an NVIDIA
// and an AMD card has the reason of the one that came further.
func classify(h HostInfo, versions []AppVersion, classes map[string]PlanClass) string {
	why, best := protocol.HostNoNvidiaGPU, -1
	for _, typ := range []string{"nvidia", "amd"} {
		g, ok := gpuOf(h, typ)
		if !ok {
			continue
		}
		var of []PlanClass
		for _, c := range classes {
			if c.gpuType() == typ {
				of = append(of, c)
			}
		}
		if typ == "amd" && len(of) == 0 {
			continue // a project without AMD plan classes
		}
		reason, step := classifyGPU(g, h.OS, versions, of)
		if reason == "" {
			return ""
		}
		if step > best {
			why, best = reason, step
		}
	}
	return why
}

// classifyGPU is classify for one card and its type's plan classes. Each step keeps the plan classes that
// pass so far; the reason is the first step that leaves none, whose number it returns too.
func classifyGPU(g gpu, os string, versions []AppVersion, fit []PlanClass) (string, int) {
	amd := g.Type == "amd"
	driver, _ := strconv.Atoi(g.Driver) // NVIDIA's; AMD's says nothing without BOINC's CAL, and no class asks it
	keep := func(f func(PlanClass) bool) {
		var out []PlanClass
		for _, c := range fit {
			if f(c) {
				out = append(out, c)
			}
		}
		fit = out
	}
	steps := []struct {
		reason string
		ok     func(PlanClass) bool
	}{
		{hostIntegratedGPU, func(PlanClass) bool { return !amd || !integrated(g.Model) }},
		{protocol.HostGPUMemory, func(c PlanClass) bool { return g.RAMMB >= c.MinGPURAM }},
		{hostComputeCapability, func(c PlanClass) bool { return amd || !ccOutside(g, c) }},
		// The platform before the driver: plan classes that differ by platform may differ in their driver
		// minimum (the older NVIDIA generations' Windows classes ask a newer one than Linux's), and a host is
		// held to its own platform's.
		{protocol.HostPlatform, func(c PlanClass) bool { return hasVersion(versions, c.Name, os, true) }},
		{protocol.HostDriver, func(c PlanClass) bool { return amd || c.MinDriver == 0 || driver >= c.MinDriver }},
		{protocol.HostBetaOnly, func(c PlanClass) bool { return hasVersion(versions, c.Name, os, false) }},
	}
	if len(fit) == 0 {
		return protocol.HostGPUMemory, 0 // no plan class of the type at all: nothing fits
	}
	for i, s := range steps {
		if keep(s.ok); len(fit) == 0 {
			return s.reason, i
		}
	}
	return "", len(steps)
}

// integrated says whether an AMD GPU's name is integrated graphics'. A name it does not know (a bare
// "gfx1201") passes, so the report errs towards eligible.
func integrated(model string) bool {
	return strings.Contains(strings.ToLower(model), "radeon") && !setup.DiscreteAMD(model)
}

// hostIntegratedGPU: the only AMD GPU that BOINC reports is integrated graphics, which may hide a card: BOINC
// reports the one with the most memory, and integrated graphics count the machine's RAM.
const hostIntegratedGPU = "integrated_gpu"

// hostComputeCapability: the card's compute capability, judged by its name (ccOutside), fits no plan class.
const hostComputeCapability = "compute_capability"

// hasVersion: an app version of plan class pc for os's family exists (beta ones too unless released).
func hasVersion(vs []AppVersion, pc, os string, anyBeta bool) bool {
	fam := osFamily(os)
	for _, v := range vs {
		if v.PlanClass == pc && fam != "" && osFamily(v.Platform) == fam && (anyBeta || !v.Beta) {
			return true
		}
	}
	return false
}

// census counts hosts: busy (in busy), eligible idle, or ineligible by reason.
func census(hosts []HostInfo, busy map[int64]bool, versions []AppVersion, classes map[string]PlanClass, window time.Duration) protocol.HostReport {
	r := protocol.HostReport{WindowMinutes: int(window / time.Minute), Ineligible: map[string]int{}}
	for _, h := range hosts {
		r.Asked++
		switch why := classify(h, versions, classes); {
		case busy[h.ID]:
			r.Busy++
		case why == "":
			r.EligibleIdle++
		default:
			r.Ineligible[why]++
		}
	}
	return r
}

// HostReport posts the counts (POST .../hosts). A gateway from before the report answers 404.
func (g *Gateway) HostReport(ctx context.Context, r protocol.HostReport) error {
	return g.call(ctx, "POST", protocol.ConnectorHostsPath, r, nil)
}

// Hosts counts the hosts, logs the counts ("bridge hosts") and posts them, every host_report_minutes, when host_report is on and the
// store can (HostCensus). The plan classes are read each time, so a changed file counts at once.
func (b *Bridge) Hosts(ctx context.Context) error {
	hc, ok := b.store.(HostCensus)
	if !b.cfg.HostReport || !ok {
		return nil
	}
	now := b.Now()
	if now.Sub(b.lastHosts) < time.Duration(b.cfg.HostReportMinutes)*time.Minute {
		return nil
	}
	b.lastHosts = now
	classes, err := ReadPlanClasses(filepath.Join(b.cfg.ProjectDir, b.cfg.PlanClassSpec))
	if err != nil {
		return fmt.Errorf("plan classes: %w", err)
	}
	window := time.Duration(b.cfg.HostWindowMinutes) * time.Minute
	hosts, err := hc.ContactedHosts(ctx, now.Add(-window))
	if err != nil {
		return err
	}
	busy, err := hc.BusyHosts(ctx)
	if err != nil {
		return err
	}
	versions, err := hc.AppVersions(ctx)
	if err != nil {
		return err
	}
	r := census(hosts, busy, versions, classes, window)
	b.log.Info("bridge hosts", "window_minutes", r.WindowMinutes, "asked", r.Asked, "busy", r.Busy,
		"eligible_idle", r.EligibleIdle, "ineligible", r.Ineligible)
	if err := b.gw.HostReport(ctx, r); err != nil && statusOf(err) != 404 {
		return err
	} else if err != nil && !b.hostsOld {
		b.hostsOld = true
		b.log.Info("bridge: the gateway takes no host report (404); counts only in the status line")
	}
	return nil
}

// ContactedHosts reads host's rpc_time, os_name, serialnum and misc. The host table has no index on
// rpc_time: one scan of it per report.
func (m *MySQL) ContactedHosts(ctx context.Context, since time.Time) ([]HostInfo, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT id, os_name, serialnum, misc FROM host WHERE rpc_time >= ?`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HostInfo
	for rows.Next() {
		var h HostInfo
		if err := rows.Scan(&h.ID, &h.OS, &h.Serial, &h.Misc); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// BusyHosts: the hosts of the bridge's results in progress (result's (appid, server_state) index).
func (m *MySQL) BusyHosts(ctx context.Context) (map[int64]bool, error) {
	apps, err := m.appIDFor(ctx)
	if err != nil {
		return nil, err
	}
	args := make([]any, 0, len(apps)+2)
	for id := range apps {
		args = append(args, id)
	}
	args = append(args, ServerStateInProgress, m.batch)
	rows, err := m.db.QueryContext(ctx, `SELECT DISTINCT r.hostid FROM result r JOIN workunit w ON w.id = r.workunitid
		WHERE r.appid IN (?`+strings.Repeat(",?", len(apps)-1)+`) AND r.server_state = ? AND w.batch = ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// AppVersions: the bridge's apps' app versions not deprecated, with their platform's name.
func (m *MySQL) AppVersions(ctx context.Context) ([]AppVersion, error) {
	apps, err := m.appIDFor(ctx)
	if err != nil {
		return nil, err
	}
	args := make([]any, 0, len(apps))
	for id := range apps {
		args = append(args, id)
	}
	rows, err := m.db.QueryContext(ctx, `SELECT v.plan_class, p.name, v.beta FROM app_version v JOIN platform p ON p.id = v.platformid
		WHERE v.appid IN (?`+strings.Repeat(",?", len(apps)-1)+`) AND v.deprecated = 0`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AppVersion
	for rows.Next() {
		var v AppVersion
		var beta int
		if err := rows.Scan(&v.PlanClass, &v.Platform, &beta); err != nil {
			return nil, err
		}
		v.Beta = beta != 0
		out = append(out, v)
	}
	return out, rows.Err()
}
