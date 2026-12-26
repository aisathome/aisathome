// Health warnings for the operations page: computed from the gateway's own data each time they
// are shown, so a warning clears as soon as its cause is gone. The page (/account/ops) shows them
// at the top, and a project's key reads them with GET /v1/projects/<id>/status. No push, with one
// exception that a project turns on in its config: a watched heartbeat (projects[].heartbeats,
// campaigns_http.go) also mails its notify address when its warning starts, once a day while it
// holds, and when it clears.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"net/http"
	"time"
)

// healthWarning is one active warning. Rule is a fixed name (tests use it).
type healthWarning struct {
	Rule string `json:"rule"`
	Text string `json:"text"`
}

// Rule names.
const (
	ruleNoNodes   = "no-nodes"
	ruleNoChat    = "no-chat-nodes" // nodes online, none may serve people's requests (servecap.go)
	ruleNodeHeld  = "node-held"
	ruleHeartbeat = "heartbeat" // a watched heartbeat is late or low (campaigns_http.go)
)

// holdWarnings is one warning per hold, while it stands. A project's key reads warnings too:
// they name the rule and the time, not the node (the page has that).
func holdWarnings(holds []NodeHold) []healthWarning {
	var out []healthWarning
	for _, p := range holds {
		out = append(out, healthWarning{Rule: ruleNodeHeld, Text: fmt.Sprintf("A guard holds a node since %s UTC (rule %s): "+
			"it serves nothing until the operator clears it.", p.At.UTC().Format("01-02 15:04"), p.Rule)})
	}
	return out
}

// healthOf is the warnings for project id now: the holds, no node online or none that may serve
// people's requests, and the project's watched heartbeats. With none it is empty, not nil.
func (g *Gateway) healthOf(id string, now time.Time) []healthWarning {
	c, online, why := g.serveCapacity(now)
	out := []healthWarning{} // never nil: a project's key reads "warnings": [] when there are none
	out = append(append(out, holdWarnings(g.holds())...), capacityWarning(c, online, why)...)
	if online == 0 {
		out = append(out, healthWarning{Rule: ruleNoNodes, Text: "No node is online: nothing can answer chats or science."})
	}
	return append(out, g.sciAPI.heartbeatWarnings(id, now)...)
}

// handleStatusGet serves GET /v1/projects/{id}/status to the project's own key: the active health
// warnings.
func (g *Gateway) handleStatusGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !g.projectFor(w, r, id) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"project": id, "warnings": g.healthOf(id, time.Now())})
}
