// The host file: what the operator knows about machines that the gateway is not told, for the offline
// command (`accounts host-classes -hosts FILE`). The gateway learns no OS, card or backend of a pilot: its
// connector passes the host's id only. A BOINC project's database has them (host.os_name, the cards in
// host.misc, the plan class and app version of the result), so the operator can write them out, one JSON
// object a line:
//
//	{"connector":"boinc","host":"123","os":"Microsoft Windows","gpu":"NVIDIA GeForce RTX 4060 Ti","vram_mib":16380}
//	{"node":"p-0123456789ab","plan_class":"cuda_std","app_version":"113"}
//
// A line with "node" is about that node (a pilot's id is its BOINC work unit's name); one with "connector"
// and "host" and no "node" is about every pilot that ran on that host. A node's own line wins over its
// host's, also where a class is derived from one of several fields: a node's plan class beats its host's
// backend, its platform its host's OS, its app version its host's engine build. It is all reported: the
// file only says what someone wrote into it.
//
// SPDX-License-Identifier: Apache-2.0
package hostclass

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// HostFile is a read host file.
type HostFile struct {
	byNode map[string]Report
	byHost map[string]Report // "<connector>:<host>"
}

// ReadHostFile reads a host file. Blank lines and lines starting with # are skipped; a line that is not a
// JSON object, or names neither a node nor a connector and host, is an error.
func ReadHostFile(r io.Reader) (*HostFile, error) {
	h := &HostFile{byNode: map[string]Report{}, byHost: map[string]Report{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var rep Report
		if err := json.Unmarshal([]byte(line), &rep); err != nil {
			return nil, fmt.Errorf("host file line %d: %w", n, err)
		}
		switch {
		case rep.Node != "":
			h.byNode[rep.Node] = rep.merge(h.byNode[rep.Node])
		case rep.Connector != "" && rep.Host != "":
			k := rep.Connector + ":" + rep.Host
			h.byHost[k] = rep.merge(h.byHost[k])
		default:
			return nil, fmt.Errorf("host file line %d: names no node, nor a connector and host", n)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return h, nil
}

// Fill completes r (what the gateway knows of r.Node) from the file: the gateway's own fields stay, empty
// ones are taken from the node's line, then from its host's where the node's line does not decide that part
// of the class (under). A nil file changes nothing.
func (h *HostFile) Fill(r Report) Report {
	if h == nil {
		return r
	}
	node := h.byNode[r.Node]
	r = r.merge(node)
	if r.Connector != "" && r.Host != "" {
		r = r.merge(h.byHost[r.Connector+":"+r.Host].under(node))
	}
	return r
}

// under is host line h without the fields that would decide a part of the class that node line n already
// decides: Class takes a backend before a plan class before a card, an OS before a platform, and an engine
// build before an app version before the node software, so a host's field of higher rank would beat the
// node's own.
func (h Report) under(n Report) Report {
	if backendOf(n) != Unknown {
		h.Backend, h.PlanClass = "", ""
	}
	if osFamily(n.OS, n.Platform) != Unknown {
		h.OS, h.Platform = "", ""
	}
	if n.Engine != "" || n.AppVersion != "" || n.Agent != "" {
		h.Engine, h.AppVersion, h.Agent = "", "", ""
	}
	return h
}

// Len is the number of nodes and hosts the file names.
func (h *HostFile) Len() int {
	if h == nil {
		return 0
	}
	return len(h.byNode) + len(h.byHost)
}
