// Pilots wanted (GET /v1/connectors/{id}/demand): how many pilots a connector should create now.
//
//	science  = Σ over projects whose agents may use pilots (agent_ok):
//	           min(open tasks, runner workers active now)        the sessions runners can feed now
//	           (active: claimed, renewed a lease, or said it waits at its slot gate for a model slot)
//	sps      = sessions_per_slot, or in measured mode the sessions per slot measured × target_utilisation
//	           (spsUsed, internal/capacity); counted in thousandths of a session
//	have     = sps × the GPU slots online that those projects may use, pilots of this
//	           connector left out (held and paused nodes too)
//	science pilots = ceil(max(0, science − have) / sps)    (a pilot is one slot)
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
// (without pilot tiers; with them, per tier as below, and their sums).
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
//	chat.tier          = the tier to ask for them in (the smallest), "" without tiers; the gateway gives
//	                     each the largest tier its target host ran a pilot of (connector_chat.go), and
//	                     the created pilot's tier says which
//
// They count in "pilots" (by state) and against max_pilots and mint_per_hour as any pilot does.
//
// An unconnected pilot is not supply: its machine took it and has not connected for half an hour
// (vanished, off, or busy with other work). It still holds its credential and may yet connect, so
// it counts against max_pilots, as in createPilot; the connector cancels it in its own time (the
// BOINC bridge after unconnected_minutes), which ends it.
//
// "Unsent" are created pilots no machine has taken yet (not bound). The science number is the one
// runner autoscaling starts from, seen from the other side: there, reach (below) is open
// tasks bounded by the GPU slots online, the pilots on their way and a headroom; here, pilots are bounded by
// what runners can feed. So open tasks bring runners, whose waiting workers bring pilots.
//
// A worker waiting at its runner's slot gate (harness slotgate.py: the project's leased model tasks
// fill per_slot × the slots online) claims nothing, so without a word it would not count, and no
// pilot could be asked for while any GPU is online: the slots would cap the sessions that count at
// what they already serve. The gate says it waits (a claim with waiting, tasks_http.go), and such a
// worker counts as active. It does not feed runner autoscaling, whose reach (below) counts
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
//     floor (none clears it: no pilot asked for); per tier, ceil(sessions left / sps);
//     chat pilots are outside these numbers;
//   - max_pilots and the spend cap cut the total target as above, taken from the smallest tiers first:
//     what only a larger tier can do keeps its pilots;
//   - the pilots a machine took (bound, connected, disconnected) cover their own tier's target; a
//     larger tier's surplus covers a smaller tier's need (the larger needs first, each from the
//     closest larger tier), never the reverse;
//   - the need left is offered as unsent pilots, one per unit of need, in the need's tier or a larger
//     one: a larger tier's pilot serves it too, but only a machine whose card has that tier takes it
//     (the connector sees to that; BOINC: its plan classes). The unsent pilots cover it first (their
//     own tier's need first, then the closest smaller tier's, the larger needs first) and are kept
//     whichever tier they are in, but a tier with a pilot left that waited pilotUnsentStale (no card
//     of that tier asks for work) covers no smaller need; those that cover nothing are cancel_unsent;
//   - what is still needed is pilots_wanted, within the totals' caps (unsent_buffer − unsent,
//     mint_per_hour left, max_pilots − outstanding), the largest tier's need first: each new pilot in
//     the tier, of the need's own and the larger ones, with the fewest offers for that need (the
//     smallest on a tie). So a 24 GB card finds big pilots for work the standard tier can do and a
//     16 GB card still finds standard ones, and a unit of need is never offered in two tiers at once,
//     where two machines could take both and one would sit idle.
//
// A pilot created without a tier (an older connector), or with a tier the config no longer has,
// counts as the largest tier. So a connector that names no tier creates only largest-tier pilots for
// the whole pilots_wanted, which serve every tier's need, and its cancel_unsent is only largest-tier
// surplus. The answer's top-level numbers are the sums; "tiers" has each tier's.
// Without pilot_tiers there is one kind of pilot and the answer has no "tiers".
//
// Model families: tiers may run different model families (PilotTier.Family, connector.go), such as a
// second model that only hosts which opted in to test applications get. With one family (no tier names a
// second) all of the above holds as it is. With more, a task's label "model" (a role, "agent-muse") says
// which family's pilots can run it: the family whose tiers list that role, else the first family (that of
// the first tier listed). A task without the label may run on either. Then:
//
//   - a project's sessions are split by class, in proportion to its open tasks of each: each family's
//     labelled ones, and the unlabelled ones;
//   - in each project's turn (the highest floor first, as above), its labelled classes take the slots
//     online first, each only on models that announce a role of its family (a role no family lists, or
//     none, counts as the first family's); its unlabelled class takes the slots left of the
//     families that run unlabelled work (the first, and one with a positive unlabelled_weight: the
//     runners run a task without the label on their default model unless told otherwise);
//   - a labelled class's need goes to its family's smallest tier whose ctx clears the floor;
//   - the unlabelled need goes to the first family's smallest tier whose ctx clears the floor, and is split
//     with the other families' tiers of that same context by their unlabelled_weight (largest remainder,
//     in thousandths of a session); with the default weights (1 for the first family's tiers, 0 for the
//     others') all of it stays with the first family, as with one family;
//   - covers and offers stay within a family: one family's pilot never covers another's need, and a need
//     is offered only in its own family's tiers of its context or larger (so a family's big tier still
//     gets a share of the smaller tier's need, for its 24 GB cards). Tiers of one family with the same
//     context (cards of different sizes) are in the config's order, the first taking the need and the
//     next ones its offers in turn;
//   - the caps (max_pilots, the spend cap, unsent_buffer, mint_per_hour) are shared, as between tiers;
//   - chat pilots, and pilots created without a tier, are the first family's; a host that ran only other
//     families' tiers gets no chat pilot (connector_chat.go).
//
// The answer is protocol.Demand.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/capacity"
	"github.com/aisathome/aisathome/protocol"
)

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
// nodes connected now, with the science pilots per tier of c (one entry without tiers) and the sessions
// the slots online do not cover (uncovered: before a pilot's rules or tiers are asked, so sessions no pilot
// may serve count too). publicOnly: only the projects that publish their queue (the public view of
// /v1/stats/pressure, publicNow), never what a connector is answered.
//
// Sessions per slot: the one c uses (spsUsed: its sessions_per_slot, or the measured one in measured
// mode). The pilots of the other mode are counted too (pilots_configured, pilots_measured), so the two can
// be compared before measured mode is turned on. Capacities count in thousandths of a session.
func (g *Gateway) scienceDemand(c *connector, now time.Time, publicOnly bool) (d protocol.DemandScience, pilots []int, uncovered int) {
	r := g.press.reading()
	d = protocol.DemandScience{SessionsPerSlot: c.SessionsPerSlot, SessionsPerSlotMode: c.SessionsPerSlotMode,
		SessionsPerSlotMeasured: math.Round(capacity.Measured(r, c.SessionsPerSlot)*1000) / 1000, SessionsPerSlotUsed: c.spsUsed(r)}
	// A project's sessions by class (Model families, above): with one family one class, any slot and the
	// first family's tiers; with more, each family's labelled sessions, then the unlabelled ones.
	type class struct {
		fam      int // -1: unlabelled (any family)
		sessions int
	}
	type proj struct {
		rt      *route
		classes []class
	}
	var projs []proj
	ownOnly := g.accounts != nil && g.accounts.Settings().OwnOnly()
	if pt := g.projects.Load(); pt != nil {
		for _, id := range pt.ids {
			p := pt.byID[id]
			if !p.AgentOK || (publicOnly && !p.PublicQueue) {
				continue // its agents never reach a pilot; or not counted in public
			}
			byModel, workers, waiting := g.tasks.ScienceLoadByModel(p.ID)
			open := 0
			count := make([]int, c.nfam+1) // open tasks per family's label, the unlabelled last
			for label, n := range byModel {
				open += n
				if label == "" {
					count[c.nfam] += n
				} else {
					count[c.familyOfRole(label)] += n
				}
			}
			d.OpenTasks += open
			d.Workers += workers
			d.Waiting += waiting
			d.Sessions += min(open, workers)
			if c.nfam <= 1 {
				projs = append(projs, proj{scienceRoute(p, ownOnly), []class{{-1, min(open, workers)}}})
				continue
			}
			// The sessions the workers feed, in proportion to each class's open tasks.
			split := apportion(min(open, workers), count)
			pr := proj{rt: scienceRoute(p, ownOnly)}
			for f, n := range split {
				if f == c.nfam {
					f = -1
				}
				pr.classes = append(pr.classes, class{f, n})
			}
			projs = append(projs, pr)
		}
	}
	// The slots online, each node once: one that some project's agents may use, with the context that
	// project asks of a node. Its slots are shared by its models (nodeSlots); a project can use only
	// those of a model that clears its floor.
	type slot struct {
		ctx, slots int
		models     []protocol.ModelInfo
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
				slots = append(slots, slot{ctx: nodeCtx(n), slots: nodeSlots(n), models: slices.Clone(n.models)})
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
	probe := c.pilotProbe(now, false) // science: the same whether its pilots may chat or not
	// alloc: the sessions take the slots at sps (thousandths of a session per slot); what is left needs
	// pilots of one slot each, per tier.
	alloc := func(sps int) (pilots []int, sum, uncovered int) {
		sps = max(sps, 1)
		used := make([]int, len(slots))
		gap := make([]int, nt)
		for _, p := range projs {
			for _, cl := range p.classes {
				need := cl.sessions * 1000
				for i := range slots {
					if need == 0 {
						break
					}
					fs := 0 // the node's slots this project can use (floorSlots, on the copy taken under g.mu)
					for _, m := range slots[i].models {
						if ctxClears(m.Ctx, p.rt.minCtx) && c.modelServes(m, cl.fam) {
							fs = max(fs, m.Slots)
						}
					}
					if k := min(need, min(fs, slots[i].slots)*sps-used[i]); k > 0 {
						used[i] += k
						need -= k
					}
				}
				uncovered += (need + 999) / 1000
				// Not under the emergency switch: a pilot is nobody's own node.
				if need == 0 || !p.rt.allows(probe, now) {
					continue
				}
				if len(c.tiers) == 0 {
					gap[0] += need
					continue
				}
				c.placeNeed(gap, cl.fam, p.rt.minCtx, need)
			}
		}
		pilots = make([]int, nt)
		for i, s := range gap {
			pilots[i] = (s + sps - 1) / sps
			sum += pilots[i]
		}
		return pilots, sum, uncovered
	}
	milli := func(v float64) int { return int(math.Round(v * 1000)) }
	pilots, d.Pilots, uncovered = alloc(milli(d.SessionsPerSlotUsed))
	_, d.PilotsConfigured, _ = alloc(milli(float64(c.SessionsPerSlot)))
	_, d.PilotsMeasured, _ = alloc(milli(capacity.SessionsPerSlot(capacity.ModeMeasured, c.SessionsPerSlot, c.TargetUtilisation, r)))
	return d, pilots, uncovered
}

// modelServes reports whether model m may serve sessions of class fam: of family fam when m announces a
// role that family lists (the first family also for a role no family lists, or no role); unlabelled sessions
// (fam < 0) on a model of any family that runs unlabelled work (c.unlabelled). With one family, every model.
func (c *connector) modelServes(m protocol.ModelInfo, fam int) bool {
	if c.nfam <= 1 {
		return true
	}
	of := func(f int) bool {
		for _, r := range m.Roles {
			if g, ok := c.roleFam[r]; ok && g == f || !ok && f == 0 {
				return true
			}
		}
		return f == 0 && len(m.Roles) == 0
	}
	if fam >= 0 {
		return of(fam)
	}
	for f, ok := range c.unlabelled {
		if ok && of(f) {
			return true
		}
	}
	return false
}

// placeNeed adds need (thousandths of a session) of a project with floor minCtx to gap (per tier of c, which
// has tiers): for family fam's labelled work, to that family's smallest tier whose ctx clears the floor; for
// unlabelled work (fam < 0), to the first family's smallest such tier, or with more families and a weight
// on their tiers of that same context, split by the weights (Model families, above). No tier of the family
// clears the floor: nothing.
func (c *connector) placeNeed(gap []int, fam, minCtx, need int) {
	first := func(f int, ok func(PilotTier) bool) int {
		for i, t := range c.tiers {
			if c.fam[i] == f && ok(t) {
				return i
			}
		}
		return -1
	}
	clears := func(t PilotTier) bool { return t.Ctx >= minCtx }
	if fam >= 0 {
		if t := first(fam, clears); t >= 0 {
			gap[t] += need
		}
		return
	}
	t0 := first(0, clears)
	if t0 < 0 {
		return // no tier has the context this project asks of a node
	}
	if c.nfam <= 1 {
		gap[t0] += need
		return
	}
	ctx := c.tiers[t0].Ctx
	entry, w := make([]int, c.nfam), make([]int, c.nfam)
	for f := range c.nfam {
		entry[f] = first(f, func(t PilotTier) bool { return t.Ctx == ctx })
	}
	for i, t := range c.tiers {
		if t.Ctx == ctx {
			w[c.fam[i]] += c.weight[i]
		}
	}
	share := apportion(need, w)
	if share == nil {
		gap[t0] += need
		return
	}
	for f, n := range share {
		if n > 0 {
			gap[entry[f]] += n
		}
	}
}

// apportion splits total in proportion to weights, by the largest remainder (the lowest index on a tie), so
// the parts sum to total; nil when the weights sum to 0.
func apportion(total int, weights []int) []int {
	sum := 0
	for _, w := range weights {
		sum += w
	}
	if sum <= 0 {
		return nil
	}
	out, rem := make([]int, len(weights)), make([]int, len(weights))
	left := total
	for i, w := range weights {
		out[i], rem[i] = total*w/sum, total*w%sum
		left -= out[i]
	}
	for ; left > 0; left-- {
		best := -1
		for i := range weights {
			if weights[i] > 0 && (best < 0 || rem[i] > rem[best]) {
				best = i
			}
		}
		out[best]++
		rem[best] = -1
	}
	return out
}

// spsUsed is the sessions per slot c counts now, by its mode (internal/capacity), from the gateway's
// measurement r: in its demand, and for reach (below), so that both count by the same number.
func (c *connector) spsUsed(r capacity.Reading) float64 {
	return capacity.SessionsPerSlot(c.SessionsPerSlotMode, c.SessionsPerSlot, c.TargetUtilisation, r)
}

// tierIndex is the index in c.tiers of a pilot's tier: 0 without tiers; the largest for "" (created
// without one) or a tier the config no longer has.
func (c *connector) tierIndex(name string) int {
	if i := slices.IndexFunc(c.tiers, func(t PilotTier) bool { return t.Name == name }); i >= 0 {
		return i
	}
	return c.largestFirst()
}

// demandMore is what the binding limit (internal/capacity, publicNow) reads beside a demand answer: per tier (as
// c.tiers, one entry without tiers), of the pilots but the chat ones, the target, pilots_wanted, those
// not ended (outstanding, unconnected left out), unsent, those of the unsent kept (not cancel_unsent) that
// waited pilotUnsentStale or longer, bound and not connected yet, and unconnected; the science sessions the
// slots online do not cover; and the need the caps left unoffered (unmet: offerPilots).
type demandMore struct {
	target, wanted, out, unsent, staleUnsent, bound, unconnected []int
	uncovered, unmet                                             int
}

// demand is c's pilots-wanted answer as of now, of every project its pilots may serve or (publicOnly: the
// public view, pilotsNow) of those that publish their queue, with demandMore.
func (g *Gateway) demand(c *connector, now time.Time, publicOnly bool) (*protocol.Demand, demandMore, error) {
	var more demandMore
	byTier, recent, err := g.sci.pilotCounts(c.ID, now) // all but the chat pilots
	if err != nil {
		return nil, more, err
	}
	waitingBy, err := g.sci.waitingUnsent(c.ID, now.Add(-pilotUnsentStale))
	if err != nil {
		return nil, more, err
	}
	chatOpen, err := g.sci.openChatPilots(c.ID)
	if err != nil {
		return nil, more, err
	}
	nt := max(len(c.tiers), 1)
	d := &protocol.Demand{Connector: c.ID, MaxPilots: c.MaxPilots, UnsentBuffer: c.UnsentBuffer, Pilots: map[string]int{}, At: now.UTC()}
	out, unsent, stale, bound := make([]int, nt), make([]int, nt), make([]int, nt), make([]int, nt) // per tier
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
		bound[i] += by[PilotBound]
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
	d.Pilots[protocol.DemandOutstanding] = allOut
	var sci []int
	d.Science, sci, more.uncovered = g.scienceDemand(c, now, publicOnly)
	d.Chat = protocol.DemandChat{Enabled: c.PilotsChatEnabled, Headroom: c.ChatHeadroom}
	if len(c.tiers) > 0 {
		d.Chat.Tier = c.tiers[slices.Index(c.fam, 0)].Name // chat: the first family's smallest tier
	}
	var hosts []chatHost
	if d.Chat.OptIns, hosts, err = chatHosts(g, c, now); err != nil {
		return nil, more, err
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
	d.MintLeft = max(0, c.MintPerHour-recent)
	room := min(max(0, c.UnsentBuffer-unsentAll), d.MintLeft, max(0, c.MaxPilots-allOut-allUnconn))
	waiting := make([]int, nt)
	for name, n := range waitingBy {
		waiting[c.tierIndex(name)] += n
	}
	wanted, cancel, unmet := offerPilots(target, out, unsent, waiting, room, c.fam)
	for i := range nt {
		d.Wanted += wanted[i]
		d.CancelUnsent += cancel[i]
	}
	var supply int
	supply, d.Chat.Cancel = chatPlan(chatOpen, hosts, chat, now)
	d.Chat.Outstanding = supply
	d.Chat.Wanted = max(0, min(chat-supply, d.MintLeft-d.Wanted, c.MaxPilots-allOut-allUnconn-d.Wanted))
	if len(c.tiers) > 0 {
		d.Tiers = map[string]protocol.DemandTier{}
		for i, t := range c.tiers {
			d.Tiers[t.Name] = protocol.DemandTier{Ctx: t.Ctx, Target: target[i], Wanted: wanted[i], CancelUnsent: cancel[i],
				Outstanding: out[i], Unsent: unsent[i], Unconnected: stale[i]}
		}
	}
	kept := make([]int, nt) // the connector cancels a tier's newest first: the oldest are kept
	for i := range nt {
		kept[i] = min(waiting[i], unsent[i]-cancel[i])
	}
	more.target, more.wanted, more.out, more.unsent, more.staleUnsent, more.bound, more.unconnected =
		target, wanted, out, unsent, kept, bound, stale
	more.unmet = unmet
	return d, more, nil
}

// offerPilots is each tier's pilots_wanted and cancel_unsent (Pilot tiers, in the file's comment), from
// each tier's target, outstanding and unsent pilots (smallest tier first), how many of those unsent have
// waited pilotUnsentStale (waiting) and the new pilots the caps allow (room); unmet is the need room left
// unoffered. Without tiers it is the one
// tier's numbers, as the file's formula has them.
func offerPilots(target, out, unsent, waiting []int, room int, fam []int) (wanted, cancel []int, unmet int) {
	nt := len(target)
	// same: tier j's pilots may serve tier i's need only in the same family (fam nil: one family).
	same := func(i, j int) bool { return fam == nil || fam[i] == fam[j] }
	// The pilots a machine took cover their own tier's target, then a larger tier's surplus covers a
	// smaller tier's need, never the reverse.
	left, need := make([]int, nt), make([]int, nt)
	for i := range nt {
		taken := out[i] - unsent[i]
		used := min(taken, target[i])
		left[i], need[i] = taken-used, target[i]-used
	}
	for i := nt - 1; i >= 0; i-- { // the larger needs first: a big surplus goes where only it can serve
		for j := i + 1; j < nt && need[i] > 0; j++ {
			if !same(i, j) {
				continue
			}
			k := min(need[i], left[j])
			need[i] -= k
			left[j] -= k
		}
	}
	// The unsent pilots are the offers: each covers one unit of a need of its tier or a smaller one, its
	// own tier's first, then the closest larger tier's, the larger needs first. One that covers none is
	// cancelled; one that does is kept, whichever tier it is in. But a tier whose own need leaves one of
	// its pilots that waited pilotUnsentStale covers no smaller need: no card of that tier asks for work,
	// while the smaller need's cards may. All its pilots left are cancelled then (the connector cancels
	// a tier's newest first, so cancelling only the waiting ones would keep them), and the smaller need
	// is offered again.
	cancel, waiting = slices.Clone(unsent), slices.Clone(waiting)
	offers := make([][]int, nt) // offers[i][j]: tier j's offers for tier i's need
	for i := nt - 1; i >= 0; i-- {
		offers[i] = make([]int, nt)
		for j := i; j < nt && need[i] > 0; j++ {
			if j > i && (waiting[j] > 0 || !same(i, j)) {
				continue
			}
			k := min(need[i], cancel[j])
			need[i] -= k
			cancel[j] -= k
			offers[i][j] += k
			if j == i {
				waiting[i] = max(0, waiting[i]-k) // its own need keeps the oldest
			}
		}
	}
	// The need left gets new offers, within room, the larger needs first: each in the tier, of the
	// need's own and the larger ones, that has the fewest offers for it, the smallest on a tie. So a
	// standard need of two is offered as one standard and one big pilot, and as machines take them
	// the next ones keep the two even.
	wanted = make([]int, nt)
	for i := nt - 1; i >= 0; i-- {
		for ; need[i] > 0 && room > 0; need[i], room = need[i]-1, room-1 {
			j := i
			for k := i + 1; k < nt; k++ {
				if same(i, k) && offers[i][k] < offers[i][j] {
					j = k
				}
			}
			offers[i][j]++
			wanted[j]++
		}
		unmet += need[i] // what room left unoffered
	}
	return wanted, cancel, unmet
}

func (g *Gateway) handleConnectorDemand(w http.ResponseWriter, r *http.Request) {
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	now := g.pilotNow()
	g.press.asked.Store(c.ID, now) // a connector that asks brings pilots (reach, below)
	d, _, err := g.demand(c, now, false)
	if err != nil {
		taskError(w, err)
		return
	}
	// Both modes' numbers, every demandLogEvery, so they can be compared before measured mode is on.
	if v, ok := g.press.logged.Load(c.ID); !ok || now.Sub(v.(time.Time)) >= demandLogEvery {
		g.press.logged.Store(c.ID, now)
		sc := d.Science
		g.log.Info("connector demand", "connector", c.ID, "mode", sc.SessionsPerSlotMode, "sessions_per_slot", sc.SessionsPerSlot,
			"measured", sc.SessionsPerSlotMeasured, "used", sc.SessionsPerSlotUsed, "sessions", sc.Sessions, "waiting", sc.Waiting,
			"slots_online", sc.SlotsOnline, "pilots_configured", sc.PilotsConfigured, "pilots_measured", sc.PilotsMeasured,
			"target", d.Target, "pilots_wanted", d.Wanted)
	}
	writeJSON(w, http.StatusOK, d)
}

// Reach: the science capacity a runner pool can be sized by, the GPUs pilots are bringing included
// (GET /v1/stats/pressure: now.pilot_slots, now.pilot_slots_max and now.reach; pressureNow).
//
// demand (pressure.go) is min(open tasks, the science slots online). A runner pool sized by it never
// outgrows the GPUs online, while pilots are asked for (above) only for the sessions runner workers could
// feed beyond those slots: each side sized itself by the other, so neither grew, and tasks waited while
// every GPU online was busy and no pilot was wanted. reach counts pilot slots that are not online yet too,
// in sessions, as the pilots' demand counts them:
//
//	pilot_slots = Σ over the connectors whose pilots may serve a public project with open tasks:
//	              coming + min(room, max(0, headroom − unsent)) (a pilot is one slot), where
//	              coming   = its pilots created (unsent), bound and not connected yet (not unconnected),
//	                         or disconnected and not ended (they may connect again)
//	              unsent   = of those, the created ones no machine has taken
//	              room     = min(max_pilots − its pilots not ended, mint_per_hour − those created in the
//	                         last hour, the spend cap − its pilots not ended)
//	              headroom = max(reach_headroom, unsent_buffer)
//	              and 0 for a connector that brings none now: it has not asked for its demand for
//	              connectorLiveFor (no bridge runs), or a pilot of it was unsent for pilotUnsentStale
//	              in the last pilotStaleHold and none was bound since (no machine takes its pilots;
//	              with tiers, takenLately: one tier's pilots taken lately keep it)
//	pilot_slots_max = the same sum of coming + room: every pilot the limits still allow
//	reach       = Σ per project min(open tasks, spo × its science slots online
//	                                 + Σ spsUsed × pilot slots of the connectors that may serve it)
//	              capped by spo × the slots of the nodes the projects with work may use
//	              + Σ spsUsed × pilot_slots
//	spo         = the largest sessions per slot the connectors use (spsUsed: sessions_per_slot, or measured),
//	              of those that asked for their demand in connectorLiveFor, else of all of them
//	              (defaultSessionsPerSlot without one); each connector's pilots count at its own
//
// Why a headroom and not all of room. Runners sized by reach (ceil(reach / workers per runner)) start
// workers that wait at their slot gates, and the demand above asks for pilots for them. With all of room
// counted, a pool grew to max_pilots as soon as tasks were open, whoever took pilots: with 8 slots online, 3
// pilots on their way and room for 14 more, 25 sessions' worth of runners ran for 8 GPUs, while a
// volunteer's machine takes a pilot every 10 to 30 minutes. room says what the limits allow, not what comes.
//
// So only the pilots on their way count in full, and of room a headroom. Per connector, with S its pilots
// online, B those bound and not connected yet, D those disconnected, and room left:
//
//	S + pilot_slots = S + B + D + max(headroom, unsent)
//
// which is the pilots the demand above counts as its supply (outstanding: all not ended), with the headroom
// in the place of the unsent ones. A disconnected pilot is no slot online, but the demand counts it, so it
// counts here: left out, a pool would have no more workers than the connector has pilots once a headroom's
// worth of them had disconnected, and no pilot would be wanted to replace them.
//
// The unsent pilots are inside the headroom: creating one adds 1 to coming and takes 1 off the headroom, so
// the bridge filling its unsent_buffer moves nothing (headroom is at least unsent_buffer, the most it keeps
// unsent). Only a machine taking a pilot does: the pilot is bound (B + 1) and the unsent one that replaces
// it is inside the headroom again, so reach grows by one slot per pilot taken, and by none while nobody
// takes one. Had the headroom been added on top of the unsent pilots, each round of creation would have
// raised reach, reach the workers, and the workers the pilots asked for, up to max_pilots again.
//
// Growth stays possible, which is what reach is for: while room is left and fewer than unsent_buffer
// pilots are unsent, the headroom is at least 1, so the workers a pool sized by reach has are more than the
// connector's pilots not ended, and the demand above wants another pilot. The pilots' demand itself is
// unchanged: the bridge keeps as many pilots unsent as before, so a machine that asks finds one. What
// follows, for a pool that takes one sizing cycle (a raise and a runner's boot) to grow:
//
//   - nobody takes pilots: reach stays at the slots online + headroom, then (a pilot unsent for
//     pilotUnsentStale) at the slots online alone, until one is bound;
//   - pilots taken now and then: reach is always headroom slots ahead of the pilots taken, so a pilot that
//     connects finds a waiting worker, and the pool follows one slot per pilot;
//   - many machines ask at once: the first headroom of them (and whatever the rounding up to whole runners
//     left spare) take pilots as fast as the bridge creates them. Then the workers are all spoken for and
//     no pilot is wanted until the pool has grown: reach is then the pilots taken + headroom, so each cycle
//     serves at least headroom more machines.
//
// defaultReachHeadroom is 7, one runner's workers on the runners this was sized on: the machines a pool
// serves without waiting for a new runner are one runner's worth, the unit a pool grows by anyway, and a
// smaller one would save less than a runner. When no pilot can come, reach is the sessions of the slots online
// alone, and pilot_slots is 0 exactly when pilot_slots_max is: a runner may read either as "no pilot can
// come". The hold after pilots were left unsent keeps a runner pool from growing for pilots again and
// again where no machine takes them (the connector cancels the unsent ones once the waiting workers are
// gone, which alone would clear the signal within minutes); a pilot bound ends it at once.

const (
	// pilotUnsentStale: a pilot unsent this long says no machine takes the connector's pilots now. A
	// machine that asks for work takes one within minutes.
	pilotUnsentStale = 30 * time.Minute
	// pilotStaleHold: after that, the connector brings no pilot to reach for this long, unless one is bound.
	pilotStaleHold = 3 * time.Hour
	// connectorLiveFor: a connector that has not asked for its demand this long brings no pilot to reach.
	// The BOINC bridge asks every minute.
	connectorLiveFor = 10 * time.Minute
	// demandLogEvery: a connector's demand, with both modes' sessions per slot, is logged this often.
	demandLogEvery = 10 * time.Minute
)

// pilotReach is the pilot slots of one connector that reach counts now, and all it can still bring (most:
// coming + room), by pilotsToCome.
type pilotReach struct {
	c           *connector
	slots, most int
}

// reachSlots is the pilot slots reach counts for one connector (Reach, above): its pilots on their way
// (coming, of which unsent no machine has taken) and, of the room its limits leave, the headroom the unsent
// ones do not already fill.
func reachSlots(coming, unsent, room, headroom int) int {
	return coming + min(max(room, 0), max(0, headroom-unsent))
}

// connectorAsked reports whether connector id asked for its demand in the connectorLiveFor before now.
func (p *pressure) connectorAsked(id string, now time.Time) bool {
	v, ok := p.asked.Load(id)
	return ok && now.Sub(v.(time.Time)) < connectorLiveFor
}

// pilotsToCome is the pilot slots of c that reach counts now (slots: reachSlots) and how many pilots c can
// still bring at all (most: coming + room; Reach, above), both 0 when it brings none. spend is the gateway's
// spend cap (nil: none). It reads the science database; the caller holds no lock.
func (c *connector) pilotsToCome(sci *scienceDB, spend func(string) (int, bool), press *pressure, now time.Time) (slots, most int) {
	if c.MaxPilots <= 0 || !press.connectorAsked(c.ID, now) {
		return 0, 0
	}
	since := now.Add(-pilotStaleHold)
	marks, err := sci.unsentRecord(c.ID, now, since)
	if err != nil || !c.takenLately(marks, since) {
		return 0, 0 // no machine took its pilots lately
	}
	byTier, recent, err := sci.pilotCounts(c.ID, now) // all but the chat pilots
	if err != nil {
		return 0, 0
	}
	chat, err := sci.openChatPilots(c.ID)
	if err != nil {
		return 0, 0
	}
	// pilots not ended (each holds a place under max_pilots), those on their way, and of those the unsent
	taken, coming, unsent := len(chat), 0, 0
	for _, by := range byTier {
		for st, n := range by {
			taken += n
			// bound: not yet unconnected (pilotCounts); disconnected: the demand counts it as supply (Reach, above)
			if st == PilotCreated || st == PilotBound || st == PilotDisconnected {
				coming += n
			}
			if st == PilotCreated {
				unsent += n
			}
		}
	}
	room := min(max(0, c.MaxPilots-taken), max(0, c.MintPerHour-recent))
	if spend != nil {
		if l, ok := spend(c.ID); ok {
			room = min(room, max(0, l-taken))
		}
	}
	return reachSlots(coming, unsent, room, max(c.ReachHeadroom, c.UnsentBuffer)), coming + room
}

// takenLately reports whether machines take c's pilots, by their unsentRecord since: not when a pilot of some
// tier was unsent for pilotUnsentStale and none of that tier was bound since, while no other tier had one
// bound after its own last such pilot. A tier whose pilots only some cards can take (a big one, while no
// such card asks for work) waits unsent while the others' are taken, and says nothing about them.
func (c *connector) takenLately(marks map[string]unsentMarks, since time.Time) bool {
	by := make([]unsentMarks, max(len(c.tiers), 1))
	for name, m := range marks {
		i := c.tierIndex(name)
		if m.stale.After(by[i].stale) {
			by[i].stale = m.stale
		}
		if m.bound.After(by[i].bound) {
			by[i].bound = m.bound
		}
	}
	stuck, taken := false, false
	for _, m := range by {
		if m.stale.After(since) && m.bound.Before(m.stale) {
			stuck = true
		} else if m.bound.After(since) {
			taken = true
		}
	}
	return !stuck || taken
}

// reaches lists t's connectors that can still bring pilots now, with how many reach counts (pilotsToCome). A nil
// table or database: none.
func (t *connectorTable) reaches(sci *scienceDB, spend func(string) (int, bool), press *pressure, now time.Time) []pilotReach {
	if t == nil || sci == nil {
		return nil
	}
	ids := make([]string, 0, len(t.byID))
	for id := range t.byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var out []pilotReach
	for _, id := range ids {
		if n, most := t.byID[id].pilotsToCome(sci, spend, press, now); most > 0 {
			out = append(out, pilotReach{t.byID[id], n, most})
		}
	}
	return out
}

// serves reports whether pr's pilots may serve the science route rt (a project's agent requests): its
// rules allow a pilot of pr's connector (as the demand above asks), and some tier of it, if it has tiers,
// has the context the project asks of a node.
func (pr pilotReach) serves(rt *route, now time.Time) bool {
	if !rt.allows(pr.c.pilotProbe(now, false), now) {
		return false
	}
	return len(pr.c.tiers) == 0 || slices.ContainsFunc(pr.c.tiers, func(t PilotTier) bool { return ctxClears(t.Ctx, rt.minCtx) })
}

// sessionsPerSlot is spo (Reach, above): the science sessions one slot online counts for in reach, the
// largest the connectors use now (spsUsed, by the measurement r) of those that asked for their demand in
// the last connectorLiveFor, or of all of them when none did. A connector nobody runs (a test connector
// beside the real one) does not set it.
func (t *connectorTable) sessionsPerSlot(r capacity.Reading, press *pressure, now time.Time) float64 {
	asking, all := 0.0, 0.0
	if t != nil {
		for _, c := range t.byID {
			all = max(all, c.spsUsed(r))
			if press != nil && press.connectorAsked(c.ID, now) {
				asking = max(asking, c.spsUsed(r))
			}
		}
	}
	switch {
	case asking > 0:
		return asking
	case all > 0:
		return all
	}
	return defaultSessionsPerSlot
}

// pilotsNow is t's connectors' demand for the projects that publish their queue, summed, for the public
// "now" of /v1/stats/pressure (internal/capacity); nil without a connector. It reads the science database
// and takes g.mu: the caller holds neither.
func (t *connectorTable) pilotsNow(g *Gateway, now time.Time) *capacity.Pilots {
	if t == nil || len(t.byID) == 0 || g.sci == nil {
		return nil
	}
	ids := make([]string, 0, len(t.byID))
	for id := range t.byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	p := &capacity.Pilots{Connectors: len(ids)}
	if privatePilotWork(g.projects.Load()) {
		p.Private = true // the pilots' numbers would show a private queue's work
		return p
	}
	for _, id := range ids {
		c := t.byID[id]
		if !g.press.connectorAsked(c.ID, now) {
			continue // brings no pilot (reach, above)
		}
		d, more, err := g.demand(c, now, true)
		if err != nil {
			p.ReadErr = true
			continue
		}
		cd := capacity.Connector{SessionsPerSlot: d.Science.SessionsPerSlot, Mode: d.Science.SessionsPerSlotMode,
			SessionsPerSlotMeasured: d.Science.SessionsPerSlotMeasured, SessionsPerSlotUsed: d.Science.SessionsPerSlotUsed,
			NeededConfigured: d.Science.PilotsConfigured, NeededMeasured: d.Science.PilotsMeasured,
			SlotsOnline: d.Science.SlotsOnline, Sessions: d.Science.Sessions, Uncovered: more.uncovered, Needed: d.Science.Pilots,
			Target: d.Target, Wanted: d.Wanted, Unmet: more.unmet, MaxPilots: d.MaxPilots, MintLeft: d.MintLeft,
			Open: d.Pilots[protocol.DemandOutstanding] + d.Pilots[pilotUnconnected], Unconnected: d.Pilots[pilotUnconnected],
			CappedBy: d.CappedBy}
		for i := range more.target {
			name := ""
			if len(c.tiers) > 0 {
				name = c.tiers[i].Name
			}
			cd.Tiers = append(cd.Tiers, capacity.Tier{Name: name, Target: more.target[i], Wanted: more.wanted[i],
				Outstanding: more.out[i], Unsent: more.unsent[i], UnsentStale: more.staleUnsent[i], Bound: more.bound[i],
				Unconnected: more.unconnected[i]})
		}
		if v, ok := g.press.hosts.Load(c.ID); ok && now.Sub(v.(hostSeen).at) < hostReportFresh {
			r := v.(hostSeen).r
			cd.Hosts = &capacity.Hosts{Asked: r.Asked, Busy: r.Busy, EligibleIdle: r.EligibleIdle, Ineligible: maps.Clone(r.Ineligible)}
		}
		p.Add(cd)
	}
	return p
}

// hostReportFresh: a connector's HostReport counts in "now" this long after it came.
const hostReportFresh = 15 * time.Minute

// hostSeen is a connector's last HostReport (POST /hosts) and when it came; kept in pressure.hosts, in
// memory only.
type hostSeen struct {
	at time.Time
	r  protocol.HostReport
}

// hostReasonRe: a HostReport.Ineligible key.
var hostReasonRe = regexp.MustCompile(`^[a-z_]{1,32}$`)

// hostsAPI is POST /v1/connectors/{id}/hosts: what the connector's machines that asked it for work lately were
// doing, counts only (protocol.HostReport). "now" of /v1/stats/pressure shows it and names no_eligible_hosts
// from it (internal/capacity).
type hostsAPI struct{ g *Gateway }

func (h hostsAPI) post(w http.ResponseWriter, r *http.Request) {
	g := h.g
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	var body protocol.HostReport
	if !decodeTaskBody(w, r, maxConnectorBody, &body) {
		return
	}
	const most = 1_000_000
	sum, bad := body.Busy+body.EligibleIdle, false
	for k, n := range body.Ineligible {
		bad = bad || !hostReasonRe.MatchString(k) || n < 0 || n > most
		sum += n
	}
	switch {
	case body.WindowMinutes < 1 || body.WindowMinutes > 24*60:
		apiError(w, http.StatusBadRequest, "window_minutes: 1 to 1440")
		return
	case bad || len(body.Ineligible) > protocol.HostReasonsMax:
		apiError(w, http.StatusBadRequest, "ineligible: at most 16 reasons, each 1-32 lower-case letters or '_', with a count 0 to 1,000,000")
		return
	case body.Asked < 0 || body.Asked > most || body.Busy < 0 || body.EligibleIdle < 0 || sum != body.Asked:
		apiError(w, http.StatusBadRequest, "asked: busy + eligible_idle + the ineligible counts, each 0 to 1,000,000")
		return
	}
	g.press.hosts.Store(c.ID, hostSeen{at: g.pilotNow(), r: body})
	w.WriteHeader(http.StatusNoContent)
}

// publicNow is the "now" of GET /v1/stats/pressure: the sample (pressureNow) with reach, t's pilots for the
// public projects (pilotsNow) and what limits science now (internal/capacity). It reads the science
// database and takes g.mu: the caller holds neither.
func (t *connectorTable) publicNow(g *Gateway) pressSample {
	now := g.pilotNow()
	s := g.pressureNow(t.reaches(g.sci, g.spendCap, g.press, now))
	p := t.pilotsNow(g, now)
	s.Limit, s.LimitReason = capacity.Limit(capacity.Now{Queued: s.QueuedTasks, Leased: s.LeasedTasks, Workers: s.Workers,
		Waiting: s.WorkersWaiting, WaitingNoPilot: s.waitingNoPilot, Idle: s.WorkersIdle, Runners: s.Runners, Pilots: p,
		LiveFor: connectorLiveFor, Stale: pilotUnsentStale})
	if p != nil && !p.Private {
		s.Pilots = p
	}
	return s
}

// privatePilotWork reports whether some project whose agents may use pilots (agent_ok) keeps its queue
// private: the pilots' numbers (created, unsent, bound, the mint) move with its work, so they are not public.
func privatePilotWork(pt *projectTable) bool {
	if pt == nil {
		return false
	}
	for _, id := range pt.ids {
		if p := pt.byID[id]; p != nil && p.AgentOK && !p.PublicQueue {
			return true
		}
	}
	return false
}
