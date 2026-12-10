// Pilots wanted (GET /v1/connectors/{id}/demand): how many pilots a connector should create now.
//
//	science  = Σ over projects whose agents may use pilots (agent_ok):
//	           min(open tasks, runner workers active now)        the sessions runners can feed now
//	           (active: claimed, renewed a lease, or said it waits at its slot gate for a model slot)
//	have     = sessions_per_slot × the GPU slots online that those projects may use, pilots of this
//	           connector left out (held and paused nodes too)
//	science pilots = ceil(max(0, science − have) / sessions_per_slot)    (a pilot is one slot)
//	chat pilots    = chat_headroom while pilots_chat_enabled and some account opted in to chat and
//	                 API on its pilots of this connector, with the operator terms accepted under the
//	                 chat rules (opt_ins), and some host of theirs may get a chat pilot (hosts), else 0
//	min(science pilots + chat pilots, max_pilots, the spend cap if one is set) is what may be had: a cut
//	takes the chat pilots first (headroom is spare capacity; science waiting is not), then science's
//	target  = the science pilots left
//	outstanding = this connector's pilots that have not ended (created, bound, connected, disconnected),
//	              but those bound pilotConnectWindow ago that never connected ("unconnected")
//	pilots_wanted = min(max(0, target − outstanding), unsent_buffer − unsent, mint_per_hour left,
//	              max_pilots − outstanding − unconnected)
//	cancel_unsent = min(unsent, max(0, outstanding − target))
//
// The chat pilots are their own kind (connector_chat.go): each is made for one host of an opted-in user
// ("chat": true at creation), and "chat" in the answer has their numbers. target, outstanding, unsent,
// pilots_wanted and cancel_unsent above, and the tiers below, count only the other pilots, so the chat
// headroom is never asked for as pilots any machine may take. The chat pilots' own:
//
//	chat.pilots        = the chat pilots left after the cut above
//	chat.outstanding   = those that count (chatPlan: their host may still have one, not unconnected, and
//	                     the oldest unsent beyond chat.pilots, or unsent chatUnsentWindow while another
//	                     host has none, cancelled)
//	chat.pilots_wanted = min(max(0, chat.pilots − chat.outstanding), what mint_per_hour and max_pilots
//	                     leave after pilots_wanted); not bounded by unsent_buffer
//	chat.cancel        = the ids of the unsent chat pilots to cancel
//	chat.tier          = the tier to create them in (the smallest), "" without tiers
//
// They count in "pilots" (by state) and against max_pilots and mint_per_hour as any pilot does.
//
// An unconnected pilot is not supply: its machine took it and has not connected for half an hour
// (vanished, off, or busy with other work). It still holds its credential and may yet connect, so
// it counts against max_pilots, as in createPilot; the connector cancels it in its own time (the
// BOINC bridge after unconnected_minutes), which ends it.
//
// "Unsent" are created pilots no machine has taken yet (not bound). The science number is the one
// runner autoscaling starts from, seen from the other side: there, demand is open tasks bounded by
// GPU slots; here, pilots are bounded by what runners can feed. Neither grows the other from
// nothing: the runner pool's minimum size seeds both.
//
// A worker waiting at its runner's slot gate (harness slotgate.py: the project's leased model tasks
// fill per_slot × the slots online) claims nothing, so without a word it would not count, and no
// pilot could be asked for while any GPU is online: the slots would cap the sessions that count at
// what they already serve. The gate says it waits (a claim with waiting, tasks_http.go), and such a
// worker counts as active. It does not feed runner autoscaling, whose demand (pressure.go) counts
// no workers: a waiting worker asks for GPUs, never for more runners. The sessions need no cap of
// their own by the tasks not yet leased: a leased task beyond the slots online waits for one too,
// and the sessions the slots serve are taken off as "have".
//
// A project's min_node_ctx (project.go) narrows "have" to the slots of nodes with that much context.
//
// Pilot tiers (a connector's pilot_tiers, connector.go): the same numbers, per kind of pilot, so the
// connector creates pilots that can serve what is waiting (a long session needs a large context):
//
//   - each project's sessions take the online slots first: projects with the highest floor
//     (min_node_ctx) first, each on the slots with the least context that clears its floor;
//   - what is left of a project's sessions needs pilots of the smallest tier whose ctx clears its
//     floor (none clears it: no pilot asked for); per tier, ceil(sessions left / sessions_per_slot);
//     chat pilots are made in the smallest tier, outside these numbers;
//   - max_pilots and the spend cap cut the total target as above, taken from the smallest tiers first:
//     what only a larger tier can do keeps its pilots;
//   - each tier's outstanding pilots cover its own target; a larger tier's surplus covers a smaller
//     tier's need (the larger needs first, each from the closest larger tier), never the reverse;
//     pilots_wanted per tier is the need left;
//   - the totals' caps (unsent_buffer − unsent, mint_per_hour left, and max_pilots − outstanding) are
//     shared out from the largest tier down; cancel_unsent per tier is its unsent pilots that no
//     tier's target uses.
//
// A pilot created without a tier (an older connector), or with a tier the config no longer has,
// counts as the largest tier. So a connector that names no tier creates only largest-tier pilots for
// the whole pilots_wanted, which serve every tier's need, and its cancel_unsent is only largest-tier
// surplus. The answer's top-level numbers are the sums; "tiers" has each tier's.
// Without pilot_tiers there is one kind of pilot and the answer has no "tiers".
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"net/http"
	"slices"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// pilotDemand is the demand answer.
type pilotDemand struct {
	Connector    string                 `json:"connector"`
	Wanted       int                    `json:"pilots_wanted"`
	CancelUnsent int                    `json:"cancel_unsent"`
	UnsentBuffer int                    `json:"unsent_buffer"`
	Target       int                    `json:"target"`
	CappedBy     string                 `json:"capped_by,omitempty"` // "max_pilots", "spend" or "" (none)
	MaxPilots    int                    `json:"max_pilots"`
	MintLeft     int                    `json:"mint_left"` // pilots it may still create this hour
	Pilots       map[string]int         `json:"pilots"`    // not ended, by state, and "outstanding"
	Science      demandScience          `json:"science"`
	Chat         demandChat             `json:"chat"`
	Tiers        map[string]*demandTier `json:"tiers,omitempty"` // with pilot_tiers: per tier
	At           time.Time              `json:"at"`
}

// demandTier is one pilot tier's part of the demand.
type demandTier struct {
	Ctx          int `json:"ctx"`
	Target       int `json:"target"`
	Wanted       int `json:"pilots_wanted"`
	CancelUnsent int `json:"cancel_unsent"`
	Outstanding  int `json:"outstanding"`
	Unsent       int `json:"unsent"`
	Unconnected  int `json:"unconnected"` // not in Outstanding
}

type demandScience struct {
	OpenTasks       int `json:"open_tasks"`
	Workers         int `json:"runner_workers"`
	Waiting         int `json:"runner_workers_waiting"` // of Workers: waiting at their slot gate for a model slot
	Sessions        int `json:"sessions"`               // Σ min(open tasks, workers)
	SlotsOnline     int `json:"slots_online"`           // GPU slots science may use now, this connector's pilots left out
	SessionsPerSlot int `json:"sessions_per_slot"`
	Pilots          int `json:"pilots"`
}

type demandChat struct {
	Enabled     bool     `json:"enabled"`
	OptIns      int      `json:"opt_ins"` // accounts whose pilots may serve chat by their opt-in and terms (pilotChatOptIns)
	Hosts       int      `json:"hosts"`   // their users' hosts that may get a chat pilot (chatHosts)
	Headroom    int      `json:"headroom"`
	Pilots      int      `json:"pilots"`      // the chat target, after the caps
	Tier        string   `json:"tier"`        // the tier chat pilots are made in ("" without tiers)
	Outstanding int      `json:"outstanding"` // chat pilots that count toward Pilots (chatPlan)
	Wanted      int      `json:"pilots_wanted"`
	Cancel      []string `json:"cancel"` // unsent chat pilots to cancel
}

// nodeCtx is the most context any of n's models announces; 0 when one announces none (assumed to fit
// anything, as in fits). Caller holds g.mu.
func nodeCtx(n *nodeConn) int {
	c := 0
	for _, m := range n.models {
		if m.Ctx == 0 {
			return 0
		}
		c = max(c, m.Ctx)
	}
	return c
}

// ctxClears reports whether context ctx (0: unknown, assumed to fit) clears floor.
func ctxClears(ctx, floor int) bool { return floor <= 0 || ctx == 0 || ctx >= floor }

// scienceDemand computes the science part of c's demand from the projects, their queues and the
// nodes connected now, with the science pilots per tier of c (one entry without tiers).
func (g *Gateway) scienceDemand(c *connector, now time.Time) (demandScience, []int) {
	d := demandScience{SessionsPerSlot: c.SessionsPerSlot}
	type proj struct {
		rt       *route
		sessions int
	}
	var projs []proj
	ownOnly := g.accounts != nil && g.accounts.Settings().OwnOnly()
	if pt := g.projects.Load(); pt != nil {
		for _, id := range pt.ids {
			p := pt.byID[id]
			if !p.AgentOK {
				continue // its agents never reach a pilot
			}
			open, workers, waiting := g.tasks.scienceLoad(p.ID)
			d.OpenTasks += open
			d.Workers += workers
			d.Waiting += waiting
			d.Sessions += min(open, workers)
			projs = append(projs, proj{scienceRoute(p, ownOnly), min(open, workers)})
		}
	}
	// The slots online, each node once: one that some project's agents may use, with the context that
	// project asks of a node. Its slots are shared by its models (nodeSlots); a project can use only
	// those of a model that clears its floor. Capacities are in sessions.
	type slot struct {
		ctx, cap, used int
		models         []protocol.ModelInfo
	}
	var slots []slot
	g.mu.Lock()
	for _, n := range g.node {
		if n.routing.held || (n.pilot != "" && n.connector == c.ID) {
			continue
		}
		n.mu.Lock()
		paused := n.paused
		n.mu.Unlock()
		if paused {
			continue
		}
		for _, p := range projs {
			if p.rt.allows(n, now) && p.rt.nodeClearsFloor(n) {
				d.SlotsOnline += p.rt.floorSlots(n)
				slots = append(slots, slot{ctx: nodeCtx(n), cap: nodeSlots(n) * d.SessionsPerSlot, models: slices.Clone(n.models)})
				break
			}
		}
	}
	g.mu.Unlock()
	// Least context first; a node that announces none last (it may be anything).
	eff := func(s slot) int {
		if s.ctx == 0 {
			return int(^uint(0) >> 1)
		}
		return s.ctx
	}
	slices.SortStableFunc(slots, func(a, b slot) int { return eff(a) - eff(b) })
	// Highest floor first: those sessions can use the fewest slots.
	slices.SortStableFunc(projs, func(a, b proj) int { return b.rt.minCtx - a.rt.minCtx })
	nt := max(len(c.tiers), 1)
	gap := make([]int, nt)
	probe := c.pilotProbe(now, false) // science: the same whether its pilots may chat or not
	for _, p := range projs {
		need := p.sessions
		for i := range slots {
			if need == 0 {
				break
			}
			fs := 0 // the node's slots this project can use (floorSlots, on the copy taken under g.mu)
			for _, m := range slots[i].models {
				if ctxClears(m.Ctx, p.rt.minCtx) {
					fs = max(fs, m.Slots)
				}
			}
			if k := min(need, min(fs*d.SessionsPerSlot, slots[i].cap)-slots[i].used); k > 0 {
				slots[i].used += k
				need -= k
			}
		}
		// Not under the emergency switch: a pilot is nobody's own node.
		if need == 0 || !p.rt.allows(probe, now) {
			continue
		}
		t := 0
		if len(c.tiers) > 0 {
			t = slices.IndexFunc(c.tiers, func(pt PilotTier) bool { return pt.Ctx >= p.rt.minCtx })
			if t < 0 {
				continue // no tier has the context this project asks of a node
			}
		}
		gap[t] += need
	}
	pilots := make([]int, nt)
	for i, s := range gap {
		pilots[i] = (s + d.SessionsPerSlot - 1) / d.SessionsPerSlot
		d.Pilots += pilots[i]
	}
	return d, pilots
}

// tierIndex is the index in c.tiers of a pilot's tier: 0 without tiers; the largest for "" (created
// without one) or a tier the config no longer has.
func (c *connector) tierIndex(name string) int {
	if i := slices.IndexFunc(c.tiers, func(t PilotTier) bool { return t.Name == name }); i >= 0 {
		return i
	}
	return max(len(c.tiers)-1, 0)
}

// demand is c's pilots-wanted answer as of now.
func (g *Gateway) demand(c *connector, now time.Time) (*pilotDemand, error) {
	byTier, recent, err := g.sci.pilotCounts(c.ID, now) // all but the chat pilots
	if err != nil {
		return nil, err
	}
	chatOpen, err := g.sci.openChatPilots(c.ID)
	if err != nil {
		return nil, err
	}
	nt := max(len(c.tiers), 1)
	d := &pilotDemand{Connector: c.ID, MaxPilots: c.MaxPilots, UnsentBuffer: c.UnsentBuffer, Pilots: map[string]int{}, At: now.UTC()}
	out, unsent, stale := make([]int, nt), make([]int, nt), make([]int, nt) // per tier
	outstanding, unsentAll, unconnected := 0, 0, 0
	for _, st := range pilotStates[:len(pilotStates)-1] { // all but ended
		d.Pilots[st] = 0
	}
	for name, by := range byTier {
		i := c.tierIndex(name)
		for _, st := range pilotStates[:len(pilotStates)-1] {
			d.Pilots[st] += by[st]
			out[i] += by[st]
			outstanding += by[st]
		}
		unsent[i] += by[PilotCreated]
		unsentAll += by[PilotCreated]
		stale[i] += by[pilotUnconnected]
		unconnected += by[pilotUnconnected]
	}
	d.Pilots[pilotUnconnected] = unconnected
	allOut, allUnconn := outstanding, unconnected // with the chat pilots: for max_pilots
	for _, p := range chatOpen {
		if pilotUnconnectedAt(p, now) {
			d.Pilots[pilotUnconnected]++
			allUnconn++
		} else {
			d.Pilots[p.State]++
			allOut++
		}
	}
	d.Pilots["outstanding"] = allOut
	var sci []int
	d.Science, sci = g.scienceDemand(c, now)
	d.Chat = demandChat{Enabled: c.PilotsChatEnabled, Headroom: c.ChatHeadroom}
	if len(c.tiers) > 0 {
		d.Chat.Tier = c.tiers[0].Name // chat: the smallest tier
	}
	var hosts []chatHost
	if d.Chat.OptIns, hosts, err = chatHosts(g, c, now); err != nil {
		return nil, err
	}
	d.Chat.Hosts = len(hosts)
	chat := 0
	if len(hosts) > 0 { // without one no chat pilot can be made (pickChatHost)
		chat = c.ChatHeadroom
	}
	target := slices.Clone(sci)
	limit := d.Science.Pilots + chat
	if limit > c.MaxPilots {
		limit, d.CappedBy = c.MaxPilots, "max_pilots"
	}
	if g.spendCap != nil {
		if l, ok := g.spendCap(c.ID); ok && l < limit {
			limit, d.CappedBy = max(l, 0), "spend"
		}
	}
	cut := d.Science.Pilots + chat - limit
	k := min(cut, chat) // the chat headroom gives way first
	chat -= k
	cut -= k
	for i := 0; i < nt && cut > 0; i++ { // then the smallest tiers
		k := min(cut, target[i])
		target[i] -= k
		cut -= k
	}
	d.Target = limit - chat
	d.Chat.Pilots = chat
	// Each tier's outstanding pilots cover its own target; a larger tier's surplus then covers a
	// smaller tier's need.
	left, need := make([]int, nt), make([]int, nt)
	for i := range nt {
		used := min(out[i], target[i])
		left[i], need[i] = out[i]-used, target[i]-used
	}
	for i := nt - 1; i >= 0; i-- { // the larger needs first: a big surplus goes where only it can serve
		for j := i + 1; j < nt && need[i] > 0; j++ {
			k := min(need[i], left[j])
			need[i] -= k
			left[j] -= k
		}
	}
	d.MintLeft = max(0, c.MintPerHour-recent)
	room := min(max(0, c.UnsentBuffer-unsentAll), d.MintLeft, max(0, c.MaxPilots-allOut-allUnconn))
	wanted, cancel := make([]int, nt), make([]int, nt)
	for i := nt - 1; i >= 0; i-- { // the largest tier first
		wanted[i] = min(need[i], room)
		room -= wanted[i]
		d.Wanted += wanted[i]
		cancel[i] = min(unsent[i], left[i])
		d.CancelUnsent += cancel[i]
	}
	var supply int
	supply, d.Chat.Cancel = chatPlan(chatOpen, hosts, chat, now)
	d.Chat.Outstanding = supply
	d.Chat.Wanted = max(0, min(chat-supply, d.MintLeft-d.Wanted, c.MaxPilots-allOut-allUnconn-d.Wanted))
	if len(c.tiers) > 0 {
		d.Tiers = map[string]*demandTier{}
		for i, t := range c.tiers {
			d.Tiers[t.Name] = &demandTier{Ctx: t.Ctx, Target: target[i], Wanted: wanted[i], CancelUnsent: cancel[i],
				Outstanding: out[i], Unsent: unsent[i], Unconnected: stale[i]}
		}
	}
	return d, nil
}

func (g *Gateway) handleConnectorDemand(w http.ResponseWriter, r *http.Request) {
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	d, err := g.demand(c, g.pilotNow())
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}
