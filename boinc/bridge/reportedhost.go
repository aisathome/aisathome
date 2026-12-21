// The reported host: once the gateway has bound a pilot, the bridge tells it what BOINC's database says
// about the machine that got the pilot's work unit (POST /v1/connectors/{id}/pilots/{pid}/reported-host):
// the plan class, app version and platform its result was sent with, the host's OS name and version, its
// cards (each type's model, count, memory and driver, from host.misc or, before BOINC 8.2, serialnum) and
// the BOINC client's version. The gateway keeps it on the pilot's record for its operator views (the node
// checks by host class). It is reported, not checked: the client tells BOINC these, and the gateway lets
// them choose nothing. Never the host's name, addresses, CPID or anything of its user's.
//
// It is one call after the bind, best effort: a failure is logged and not tried again, and never holds up
// the bind or the rest of the pass. The pass's binds are reported at its end, all within reportHostWithin:
// a stalled database or gateway holds up the next pass by that much at most, and the pilots not reached in
// time go without. A gateway before the call answers 404, which changes nothing (logged
// once). The reads need SELECT on host (id, os_name, os_version, serialnum, misc), app_version (id,
// platformid, plan_class, version_num) and platform (id, name); a login without it fails each read, which
// is logged as a warning once and at debug level after.
//
// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strconv"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// HostRecords reads what BOINC knows of the host that runs a pilot. The MySQL store has it.
type HostRecords interface {
	// ReportedHost returns what the database says about the host that BOINC sent pilot name's result to, and
	// whether it was sent (false: no such work unit in the bridge's batch, or no host yet).
	ReportedHost(ctx context.Context, name string) (protocol.ReportedHost, bool, error)
}

// ReportHost posts what BOINC says about the machine of pilot pid (POST .../reported-host).
func (g *Gateway) ReportHost(ctx context.Context, pid string, h protocol.ReportedHost) error {
	return g.call(ctx, "POST", protocol.ConnectorPath(protocol.ConnectorReportedHostPath, pid), h, nil)
}

// reportHostWithin bounds the reads and posts of one pass's binds together, so a stalled database or
// gateway holds up the bridge (the next pass, the people's requests) by this much at most.
var reportHostWithin = 5 * time.Second // tests shorten it

// reportHosts tells the gateway what BOINC says about the hosts of pilots pids, bound in this pass, after its
// binds and reports and within reportHostWithin for them all (best effort): those not reached go without.
func (b *Bridge) reportHosts(ctx context.Context, pids []string) {
	if len(pids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, reportHostWithin)
	defer cancel()
	for i, pid := range pids {
		if ctx.Err() != nil {
			b.log.Warn("bridge: reported hosts not read in time; those pilots go without", "pilots", len(pids)-i)
			return
		}
		b.reportHost(ctx, pid)
	}
}

// reportHost tells the gateway what BOINC says about the host of pilot pid, just bound (best effort).
func (b *Bridge) reportHost(ctx context.Context, pid string) {
	hr, ok := b.store.(HostRecords)
	if !ok {
		return
	}
	h, found, err := hr.ReportedHost(ctx, pid)
	if err != nil {
		level := slog.LevelWarn
		if b.reportedHost.readFailed {
			level = slog.LevelDebug
		}
		b.reportedHost.readFailed = true
		b.log.Log(ctx, level, "bridge: reported host not read (its database login may lack SELECT on host, app_version and platform)",
			"pilot", pid, "err", err)
		return
	}
	if h = h.Clean(); !found || h.Empty() {
		return
	}
	switch err := b.gw.ReportHost(ctx, pid, h); {
	case err == nil:
	case statusOf(err) == 404:
		if !b.reportedHost.old {
			b.reportedHost.old = true
			b.log.Info("bridge: the gateway takes no reported host (404); pilots are bound without it")
		}
	default:
		b.log.Warn("bridge: reported host not sent", "pilot", pid, "err", err)
	}
}

// serialClient: the BOINC client's version in serialnum, "[BOINC|7.24.1]" (clients before host.misc).
var serialClient = regexp.MustCompile(`\[BOINC\|([^|\]]*)`)

// hostRecord is a host and its result's app version as the database has them.
type hostRecord struct {
	HostInfo
	OSVersion  string
	PlanClass  string
	VersionNum int64
	Platform   string
}

// reported is r as the gateway is told it (not yet cleaned: ReportHost's caller does that).
func (r hostRecord) reported() protocol.ReportedHost {
	out := protocol.ReportedHost{PlanClass: r.PlanClass, Platform: r.Platform, OS: r.OS, OSVersion: r.OSVersion}
	if r.VersionNum > 0 {
		out.AppVersion = strconv.FormatInt(r.VersionNum, 10)
	}
	var misc struct {
		Client string `json:"client_version"`
		GPUs   []gpu  `json:"gpus"`
	}
	if json.Unmarshal([]byte(r.Misc), &misc) == nil && len(misc.GPUs) > 0 {
		for _, g := range misc.GPUs {
			if g.Count > 0 {
				out.GPUs = append(out.GPUs, protocol.ReportedGPU{Type: g.Type, Model: g.Model, Count: g.Count, VRAMMiB: g.RAMMB, Driver: g.Driver})
			}
		}
	} else {
		for _, typ := range []string{"nvidia", "amd"} {
			if g, ok := gpuOf(r.HostInfo, typ); ok {
				out.GPUs = append(out.GPUs, protocol.ReportedGPU{Type: g.Type, Model: g.Model, Count: g.Count, VRAMMiB: g.RAMMB, Driver: g.Driver})
			}
		}
	}
	out.Client = misc.Client
	if m := serialClient.FindStringSubmatch(r.Serial); out.Client == "" && m != nil {
		out.Client = m[1]
	}
	return out
}

// ReportedHost reads the host of the pilot's result and the app version it was sent with (an anonymous
// platform's result has no app version row: its version number only). The newest result wins (a pilot's
// work unit has one).
func (m *MySQL) ReportedHost(ctx context.Context, name string) (protocol.ReportedHost, bool, error) {
	var r hostRecord
	err := m.db.QueryRowContext(ctx, `SELECT h.id, COALESCE(h.os_name, ''), COALESCE(h.os_version, ''), COALESCE(h.serialnum, ''),
			COALESCE(h.misc, ''), COALESCE(v.plan_class, ''),
			COALESCE(v.version_num, r.app_version_num), COALESCE(p.name, '')
		FROM workunit w JOIN result r ON r.workunitid = w.id JOIN host h ON h.id = r.hostid
			LEFT JOIN app_version v ON v.id = r.app_version_id LEFT JOIN platform p ON p.id = v.platformid
		WHERE w.batch = ? AND w.name = ? ORDER BY r.id DESC LIMIT 1`, m.batch, name).
		Scan(&r.ID, &r.OS, &r.OSVersion, &r.Serial, &r.Misc, &r.PlanClass, &r.VersionNum, &r.Platform)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.ReportedHost{}, false, nil
	}
	if err != nil {
		return protocol.ReportedHost{}, false, err
	}
	return r.reported(), true, nil
}
