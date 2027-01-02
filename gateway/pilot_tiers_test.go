// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/protocol"
)

const shortProjectKey = "ak-short-project-key-24680135"

// A project's min_node_ctx is checked like its other limits.
func TestProjectMinNodeCtxChecked(t *testing.T) {
	t.Parallel()
	if _, err := newProjectTable([]Project{{ID: "p", KeySHA256: []string{keyHash(shortProjectKey)}, MinNodeCtx: -1}}); err == nil {
		t.Fatal("a negative min_node_ctx was accepted")
	}
	pt, err := newProjectTable([]Project{{ID: "p", KeySHA256: []string{keyHash(shortProjectKey)}, MinNodeCtx: 131072}})
	if err != nil || pt.byID["p"].MinNodeCtx != 131072 {
		t.Fatalf("min_node_ctx 131072: %v", err)
	}
}

// pilot_tiers: names and contexts distinct and well formed, at most maxPilotTiers; kept smallest first.
func TestConnectorPilotTiersChecked(t *testing.T) {
	t.Parallel()
	mk := func(tiers ...PilotTier) error {
		_, err := newConnectorTable([]Connector{{ID: "boinc", KeySHA256: []string{keyHash(testConnectorKey)}, MaxPilots: 1, PilotTiers: tiers}}, nil)
		return err
	}
	var many []PilotTier
	for i := range maxPilotTiers + 1 {
		many = append(many, PilotTier{Name: fmt.Sprintf("t%d", i), Ctx: 1000 + i})
	}
	for name, tiers := range map[string][]PilotTier{
		"empty name":      {{Name: "", Ctx: 81920}},
		"upper case":      {{Name: "Big", Ctx: 81920}},
		"zero ctx":        {{Name: "big", Ctx: 0}},
		"negative ctx":    {{Name: "big", Ctx: -1}},
		"same name":       {{Name: "big", Ctx: 81920}, {Name: "big", Ctx: 196608}},
		"same ctx":        {{Name: "standard", Ctx: 81920}, {Name: "big", Ctx: 81920}},
		"too many":        many,
		"too long a name": {{Name: strings.Repeat("a", 33), Ctx: 81920}},
	} {
		if mk(tiers...) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ct, err := newConnectorTable([]Connector{{ID: "boinc", KeySHA256: []string{keyHash(testConnectorKey)}, MaxPilots: 1,
		PilotTiers: []PilotTier{{Name: "big", Ctx: 196608}, {Name: "standard", Ctx: 81920}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := ct.byID["boinc"]
	if c.tiers[0].Name != "standard" || c.largestTier() != "big" {
		t.Fatalf("tiers not smallest first: %v", c.tiers)
	}
	if ct, _ = newConnectorTable([]Connector{{ID: "boinc", KeySHA256: []string{keyHash(testConnectorKey)}, MaxPilots: 1}}, nil); ct.byID["boinc"].largestTier() != "" {
		t.Fatal("a connector without tiers has a largest tier")
	}
}

// A project's floor keeps its requests for a role off models with less context; a request naming
// the model is not held to it; a model announcing no context is assumed to fit; a session bound to
// a smaller model cannot follow it there.
func TestMinNodeCtxRouting(t *testing.T) {
	t.Parallel()
	s := newStickyRig(t)
	add := func(id string, m protocol.ModelInfo) {
		s.g.addNodeForTest(&nodeConn{id: id, operator: "op-" + id, pending: map[string]*pendingReq{}, closed: make(chan struct{}),
			models: []protocol.ModelInfo{m}})
	}
	add("small", protocol.ModelInfo{Name: "qwen3.8-27b-q3", Roles: []string{"agent"}, Slots: 1, Ctx: 81920})
	lab := &Project{ID: "lab", MinNodeCtx: 131072}
	pick := func(rt *route) string {
		t.Helper()
		n, _ := s.g.pick(rt)
		if n == nil {
			return ""
		}
		n.mu.Lock()
		n.inflight--
		n.mu.Unlock()
		return n.id
	}
	if got := pick(sciRoute("agent").forProject(lab)); got != "" {
		t.Fatalf("a role request under a floor of 131072 went to an 81,920 node (%s)", got)
	}
	if got := pick(sciRoute("agent").forProject(&Project{ID: "lab"})); got != "small" {
		t.Fatalf("without a floor: %q", got)
	}
	if got := pick(sciRoute("qwen3.8-27b-q3").forProject(lab)); got != "small" {
		t.Fatalf("a request naming the model is held to the floor: %q", got)
	}
	bound := sciRoute("agent").forProject(lab)
	bound.model = "qwen3.8-27b-q3"
	if got := pick(bound); got != "" {
		t.Fatalf("a session bound to the small model took it under the floor: %q", got)
	}
	add("big", protocol.ModelInfo{Name: "qwen3.8-27b", Roles: []string{"agent"}, Slots: 1, Ctx: 196608})
	if got := pick(sciRoute("agent").forProject(lab)); got != "big" {
		t.Fatalf("under the floor with a 196,608 node: %q", got)
	}
	s.g.editRoutingForTest(func(rs *routingView) {
		delete(rs.node, "big")
	})
	add("unknown", protocol.ModelInfo{Name: "x", Roles: []string{"agent"}, Slots: 1})
	if got := pick(sciRoute("agent").forProject(lab)); got != "unknown" {
		t.Fatalf("a model with no context announced is not assumed to fit: %q", got)
	}
}

// With pilot_tiers, a connector may bring a pilot for a request only if a tier clears its project's
// floor; without tiers, as before.
func TestPilotTiersMayServe(t *testing.T) {
	t.Parallel()
	s := pilotModelsRig(t, func(c *Connector) {
		c.PilotTiers = []PilotTier{{Name: "standard", Ctx: 81920}, {Name: "big", Ctx: 196608}}
	})
	for floor, want := range map[int]bool{0: true, 131072: true, 196608: true, 300000: false} {
		if got := s.g.pilotsMayServe(sciRoute("deep").forProject(&Project{ID: "lab", MinNodeCtx: floor})); got != want {
			t.Errorf("floor %d: %v, want %v", floor, got, want)
		}
	}
	setConnector(t, s.g, nil)
	if !s.g.pilotsMayServe(sciRoute("deep").forProject(&Project{ID: "lab", MinNodeCtx: 300000})) {
		t.Error("without tiers a floor refused the pilots")
	}
}

// pilotTierRig is a pilot rig whose connector has a standard and a big tier, and a second agent project
// ("short", no floor) beside lab, whose floor is 131072.
func pilotTierRig(t *testing.T, mod func(*Config)) *pilotRig {
	return newPilotRig(t, func(c *Config) {
		c.Connectors[0].MaxPilots, c.Connectors[0].MintPerHour, c.Connectors[0].UnsentBuffer = 20, 100, 10
		c.Connectors[0].PilotTiers = []PilotTier{{Name: "standard", Ctx: 81920}, {Name: "big", Ctx: 196608}}
		c.Projects[0].MinNodeCtx = 131072
		// short first in the config: the floor, not the order, decides who takes a slot first.
		c.Projects = append([]Project{{ID: "short", KeySHA256: []string{keyHash(shortProjectKey)}, AgentOK: true}}, c.Projects...)
		if mod != nil {
			mod(c)
		}
	})
}

// sessions gives project n open tasks and n workers seen: n sessions.
func (r *pilotRig) sessions(project, key, kind string, n int) {
	r.t.Helper()
	tr := &taskRig{t: r.t, g: r.g}
	for i := range n {
		tr.call("POST", "/v1/projects/"+project+"/tasks", key, newTask(fmt.Sprintf("%s-%d", project, i), kind))
		r.g.tasks.SawWorker(project, fmt.Sprintf("%s-w%d", project, i), r.clock())
	}
}

func (r *pilotRig) demandNow() map[string]any {
	r.t.Helper()
	return r.want(200, "GET", "/v1/connectors/boinc/demand", testConnectorKey, nil)
}

// tierNum reads one number of one tier of a demand answer.
func tierNum(t *testing.T, d map[string]any, tier, k string) int {
	t.Helper()
	ts, ok := d["tiers"].(map[string]any)
	if !ok {
		t.Fatalf("no tiers in %v", d)
	}
	return int(ts[tier].(map[string]any)[k].(float64))
}

func dnum(d map[string]any, k string) int { return int(d[k].(float64)) }

// checkSums: the top-level pilots_wanted, cancel_unsent and target are the tiers' sums.
func checkSums(t *testing.T, d map[string]any) {
	t.Helper()
	for _, k := range []string{"pilots_wanted", "cancel_unsent", "target"} {
		sum := 0
		for _, tier := range []string{"standard", "big"} {
			sum += tierNum(t, d, tier, k)
		}
		if sum != dnum(d, k) {
			t.Fatalf("%s: tiers sum to %d, top level %d: %v", k, sum, dnum(d, k), d)
		}
	}
}

func (r *pilotRig) createTier(tier string) string {
	r.t.Helper()
	body := map[string]any{"deadline": r.clock().Add(48 * time.Hour)}
	if tier != "-" {
		body["tier"] = tier
	}
	out := r.want(201, "POST", pilotsPath, testConnectorKey, body)
	return out["pilot"].(map[string]any)["id"].(string)
}

// The demand per tier: a project with a floor asks for the large tier only, one without for the
// smallest; their sums are the top-level numbers.
func TestPilotDemandTiers(t *testing.T) {
	t.Parallel()
	t.Run("floor: big only", func(t *testing.T) {
		r := pilotTierRig(t, func(c *Config) {
			c.NodeTokens = map[string]NodeToken{"home-token": {Operator: "owner"}}
			c.Projects[0].AgentOK = false // short: its agents would count the small node
		})
		r.sessions("lab", testProjectKey, "p2m-v7", 4)
		// A small node online is no slot for lab.
		r.g.addNodeForTest(&nodeConn{id: "home-small", token: "home-token", operator: "owner",
			models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q3", Roles: []string{"agent"}, Slots: 1, Ctx: 81920}}})
		d := r.demandNow()
		if dnum(d["science"].(map[string]any), "slots_online") != 0 {
			t.Fatalf("a small node counted as a slot for a project with a floor: %v", d)
		}
		if tierNum(t, d, "big", "pilots_wanted") != 2 || tierNum(t, d, "standard", "pilots_wanted") != 0 || tierNum(t, d, "big", "ctx") != 196608 {
			t.Fatalf("%v", d)
		}
		checkSums(t, d)
	})
	t.Run("no floor: standard, offered in both tiers", func(t *testing.T) {
		r := pilotTierRig(t, nil)
		r.sessions("short", shortProjectKey, "other", 4)
		d := r.demandNow()
		// Two standard pilots' worth: one standard and one big pilot, so that a 24 GB card finds a big one.
		if tierNum(t, d, "standard", "target") != 2 || tierNum(t, d, "big", "target") != 0 ||
			tierNum(t, d, "standard", "pilots_wanted") != 1 || tierNum(t, d, "big", "pilots_wanted") != 1 {
			t.Fatalf("%v", d)
		}
		checkSums(t, d)
	})
	t.Run("mixed, and chat to the smallest tier", func(t *testing.T) {
		r := pilotTierRig(t, func(c *Config) { c.Connectors[0].PilotsChatEnabled, c.Connectors[0].ChatHeadroom = true, 1 })
		r.optIn("gh:6", "6", true)
		r.ranPilot("6")
		r.sessions("lab", testProjectKey, "p2m-v7", 3)
		r.sessions("short", shortProjectKey, "other", 2)
		d := r.demandNow()
		// The chat headroom is a chat pilot of the smallest tier, outside the tiers' numbers.
		chat := d["chat"].(map[string]any)
		if tierNum(t, d, "big", "target") != 2 || tierNum(t, d, "standard", "target") != 1 || dnum(d, "pilots_wanted") != 3 ||
			dnum(chat, "pilots_wanted") != 1 || chat["tier"] != "standard" {
			t.Fatalf("%v", d)
		}
		checkSums(t, d)
	})
	t.Run("a floor no tier clears asks for nothing", func(t *testing.T) {
		r := pilotTierRig(t, func(c *Config) { c.Projects[1].MinNodeCtx = 300000 })
		r.sessions("lab", testProjectKey, "p2m-v7", 4)
		if d := r.demandNow(); dnum(d, "target") != 0 || dnum(d["science"].(map[string]any), "sessions") != 4 {
			t.Fatalf("%v", d)
		}
	})
	t.Run("slots: the highest floor first, on the least context", func(t *testing.T) {
		r := pilotTierRig(t, func(c *Config) { c.NodeTokens = map[string]NodeToken{"home-token": {Operator: "owner"}} })
		r.g.addNodeForTest(&nodeConn{id: "home-big", token: "home-token", operator: "owner",
			models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Roles: []string{"agent"}, Slots: 1, Ctx: 196608}}})
		r.sessions("short", shortProjectKey, "other", 2)
		r.sessions("lab", testProjectKey, "p2m-v7", 2)
		// lab (floor) takes the big node's two sessions; short needs one standard pilot.
		d := r.demandNow()
		if tierNum(t, d, "big", "target") != 0 || tierNum(t, d, "standard", "target") != 1 {
			t.Fatalf("one big node: %v", d)
		}
		// A small node: short goes there, lab keeps the big one.
		r.g.addNodeForTest(&nodeConn{id: "home-small", token: "home-token", operator: "owner",
			models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q3", Roles: []string{"agent"}, Slots: 1, Ctx: 81920}}})
		if d = r.demandNow(); dnum(d, "target") != 0 || dnum(d["science"].(map[string]any), "slots_online") != 2 {
			t.Fatalf("a big and a small node: %v", d)
		}
		// The small node alone: it is no slot for lab (floor) and serves short; lab needs a big pilot.
		r.g.editRoutingForTest(func(rs *routingView) {
			delete(rs.node, "home-big")
		})
		if d = r.demandNow(); tierNum(t, d, "big", "target") != 1 || tierNum(t, d, "standard", "target") != 0 {
			t.Fatalf("one small node: %v", d)
		}
	})
	t.Run("caps cut the smallest tier first", func(t *testing.T) {
		r := pilotTierRig(t, func(c *Config) { c.Connectors[0].MaxPilots = 3 })
		r.sessions("lab", testProjectKey, "p2m-v7", 4)
		r.sessions("short", shortProjectKey, "other", 4)
		d := r.demandNow()
		if dnum(d, "target") != 3 || d["capped_by"] != "max_pilots" || tierNum(t, d, "big", "target") != 2 || tierNum(t, d, "standard", "target") != 1 {
			t.Fatalf("%v", d)
		}
		checkSums(t, d)
		r.g.spendCap = func(string) (int, bool) { return 1, true }
		if d = r.demandNow(); tierNum(t, d, "big", "target") != 1 || tierNum(t, d, "standard", "target") != 0 || d["capped_by"] != "spend" {
			t.Fatalf("spend cap 1: %v", d)
		}
	})
	t.Run("a big surplus covers standard; cancels per tier", func(t *testing.T) {
		r := pilotTierRig(t, nil)
		r.sessions("short", shortProjectKey, "other", 2) // one standard pilot
		big := r.createTier("big")
		d := r.demandNow()
		if dnum(d, "pilots_wanted") != 0 || dnum(d, "cancel_unsent") != 0 || tierNum(t, d, "big", "outstanding") != 1 || tierNum(t, d, "big", "unsent") != 1 {
			t.Fatalf("an unsent big pilot covers the standard need: %v", d)
		}
		checkSums(t, d)
		// Two unsent standard pilots now, and a machine took the big one: the pilot taken serves the
		// standard need, so both standard pilots are surplus, and only unsent ones are cancelled.
		r.createTier("standard")
		r.createTier("standard")
		r.bind(big, "5")
		d = r.demandNow()
		if tierNum(t, d, "standard", "cancel_unsent") != 2 || tierNum(t, d, "big", "cancel_unsent") != 0 || dnum(d, "pilots_wanted") != 0 {
			t.Fatalf("surplus: %v", d)
		}
		checkSums(t, d)
	})
	t.Run("a standard surplus never covers big", func(t *testing.T) {
		r := pilotTierRig(t, nil)
		r.sessions("lab", testProjectKey, "p2m-v7", 2) // one big pilot
		r.createTier("standard")
		d := r.demandNow()
		if tierNum(t, d, "big", "pilots_wanted") != 1 || tierNum(t, d, "standard", "cancel_unsent") != 1 {
			t.Fatalf("%v", d)
		}
		checkSums(t, d)
	})
	t.Run("the shared caps go to the largest tier first", func(t *testing.T) {
		r := pilotTierRig(t, func(c *Config) { c.Connectors[0].UnsentBuffer = 1 })
		r.sessions("lab", testProjectKey, "p2m-v7", 2)
		r.sessions("short", shortProjectKey, "other", 2)
		d := r.demandNow()
		if tierNum(t, d, "big", "pilots_wanted") != 1 || tierNum(t, d, "standard", "pilots_wanted") != 0 {
			t.Fatalf("%v", d)
		}
		checkSums(t, d)
	})
	t.Run("max_pilots bounds what is wanted on top of the outstanding", func(t *testing.T) {
		r := pilotTierRig(t, func(c *Config) { c.Connectors[0].MaxPilots = 1 })
		r.sessions("lab", testProjectKey, "p2m-v7", 2)
		r.createTier("standard")
		if d := r.demandNow(); dnum(d, "pilots_wanted") != 0 || tierNum(t, d, "standard", "cancel_unsent") != 1 {
			t.Fatalf("%v", d)
		}
	})
}

// A pilot's tier: the one asked for, the largest for an older connector that names none, refused
// when unknown or when the connector has no tiers; shown in the pilot's record and list.
func TestPilotCreateTier(t *testing.T) {
	t.Parallel()
	r := pilotTierRig(t, nil)
	id := r.createTier("standard")
	if p := r.want(200, "GET", pilotsPath+"/"+id, testConnectorKey, nil)["pilot"].(map[string]any); p["tier"] != "standard" {
		t.Fatalf("record: %v", p)
	}
	old := r.createTier("-")
	if p, _ := r.g.sci.pilot("boinc", old); p.Tier != "big" {
		t.Fatalf("no tier given: %q", p.Tier)
	}
	list := r.want(200, "GET", pilotsPath, testConnectorKey, nil)["pilots"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["tier"] == nil {
		t.Fatalf("list: %v", list)
	}
	if w, _ := r.call("POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(time.Hour), "tier": "huge"}, ""); w.Code != 400 {
		t.Fatalf("unknown tier: HTTP %d", w.Code)
	}
	plain := newPilotRig(t, nil)
	if w, _ := plain.call("POST", pilotsPath, testConnectorKey, map[string]any{"deadline": plain.clock().Add(time.Hour), "tier": "big"}, ""); w.Code != 400 {
		t.Fatalf("a tier for a connector without tiers: HTTP %d", w.Code)
	}
	if d := plain.demandNow(); d["tiers"] != nil {
		t.Fatalf("tiers in the demand of a connector without them: %v", d)
	}
}

// A pilot whose tier the config no longer has counts as the largest tier.
func TestPilotDemandRemovedTier(t *testing.T) {
	t.Parallel()
	r := pilotTierRig(t, nil)
	if _, err := r.g.sci.db.Exec(`INSERT INTO pilots (id, connector, cred_sha256, state, deadline, created_at, tier)
		VALUES ('p-0000000000aa', 'boinc', 'h', 'created', ?, ?, 'gone')`, ptime(r.clock().Add(time.Hour)), ptime(r.clock())); err != nil {
		t.Fatal(err)
	}
	if d := r.demandNow(); tierNum(t, d, "big", "unsent") != 1 || tierNum(t, d, "big", "cancel_unsent") != 1 {
		t.Fatalf("%v", d)
	}
}

// A science database from before tiers (version 3) gets the column; its pilots have none.
func TestScienceDBTierMigration(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, err := openScienceDBWith(dir, scienceMigrations[:3])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO pilots (id, connector, cred_sha256, state, deadline, created_at)
		VALUES ('p-000000000001', 'boinc', 'h', 'created', '2099-01-01T00:00:00.000Z', '2026-11-18T12:00:00.000Z')`); err != nil {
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
	p, err := s.pilot("boinc", "p-000000000001")
	if err != nil || p.Tier != "" {
		t.Fatalf("old pilot: %+v %v", p, err)
	}
	p, _, err = s.createPilot("boinc", "standard", "", "", time.Now().Add(time.Hour), 5, 5, time.Now())
	if err != nil || p.Tier != "standard" {
		t.Fatalf("new pilot: %+v %v", p, err)
	}
	by, _, err := s.pilotCounts("boinc", time.Now())
	if err != nil || by[""][PilotCreated] != 1 || by["standard"][PilotCreated] != 1 {
		t.Fatalf("counts: %v %v", by, err)
	}
}

// The pressure sample counts for a project only the nodes with the context it asks of a node.
func TestPressureNowMinNodeCtx(t *testing.T) {
	t.Parallel()
	g := newTestGateway(t, Config{StateDir: t.TempDir(), Projects: []Project{
		{ID: "lab", KeySHA256: []string{keyHash(testProjectKey)}, AgentOK: true, PublicQueue: true, MinNodeCtx: 131072},
	}})
	defer g.Close()
	for id, ctx := range map[string]int{"small": 81920, "big": 196608} {
		g.addNodeForTest(&nodeConn{id: id, operator: "op-" + id, pending: map[string]*pendingReq{}, closed: make(chan struct{}),
			models: []protocol.ModelInfo{{Name: "m-" + id, Roles: []string{"agent"}, Slots: 1, Ctx: ctx}}})
	}
	if s := g.pressureNow(nil); s.Slots != 2 || s.ScienceSlots != 1 {
		t.Fatalf("slots %d, science slots %d: want 2 and 1", s.Slots, s.ScienceSlots)
	}
	// A node's slots count only as far as its model with the context has them.
	g.editRoutingForTest(func(rs *routingView) {
		rs.node["big"].models = append(rs.node["big"].models, protocol.ModelInfo{Name: "m-q3", Roles: []string{"agent"}, Slots: 8, Ctx: 81920})
	})
	if s := g.pressureNow(nil); s.Slots != 9 || s.ScienceSlots != 1 {
		t.Fatalf("with an 8-slot small model beside: slots %d, science slots %d: want 9 and 1", s.Slots, s.ScienceSlots)
	}
}

// A node's slots count for a project with a floor only as far as its models with that context have
// them (a node's models share its slots).
func TestPilotDemandFloorSlotsPerModel(t *testing.T) {
	t.Parallel()
	r := pilotTierRig(t, func(c *Config) {
		c.NodeTokens = map[string]NodeToken{"home-token": {Operator: "owner"}}
		c.Projects[0].AgentOK = false // short off: lab alone
	})
	r.g.addNodeForTest(&nodeConn{id: "home", token: "home-token", operator: "owner", models: []protocol.ModelInfo{
		{Name: "qwen3.8-27b", Roles: []string{"agent"}, Slots: 1, Ctx: 196608},
		{Name: "qwen3.8-27b-q3", Roles: []string{"agent"}, Slots: 8, Ctx: 81920}}})
	r.sessions("lab", testProjectKey, "p2m-v7", 6) // the node's one big slot holds 2; 4 left: 2 big pilots
	d := r.demandNow()
	if dnum(d["science"].(map[string]any), "slots_online") != 1 || tierNum(t, d, "big", "target") != 2 {
		t.Fatalf("%v", d)
	}
}

// A connector that names no tier (from before tiers) gets largest-tier pilots for every tier's need,
// and its cancels are only largest-tier surplus: a standard need never cancels a big pilot it needs.
func TestPilotDemandTierlessConnector(t *testing.T) {
	t.Parallel()
	r := pilotTierRig(t, nil)
	r.sessions("lab", testProjectKey, "p2m-v7", 2)
	r.sessions("short", shortProjectKey, "other", 2)
	d := r.demandNow()
	if dnum(d, "pilots_wanted") != 2 {
		t.Fatalf("%v", d)
	}
	r.createTier("-")
	r.createTier("-")
	r.createTier("-") // one more than wanted
	d = r.demandNow()
	if dnum(d, "pilots_wanted") != 0 || dnum(d, "cancel_unsent") != 1 || tierNum(t, d, "big", "cancel_unsent") != 1 || tierNum(t, d, "big", "outstanding") != 3 {
		t.Fatalf("three tierless pilots for one big and one standard need: %v", d)
	}
	checkSums(t, d)
}

// With three tiers, a big surplus covers the middle tier's need before the smallest's: a standard
// pilot can serve the smallest need, never the middle one.
func TestPilotDemandSurplusToLargerNeedFirst(t *testing.T) {
	t.Parallel()
	r := pilotTierRig(t, func(c *Config) {
		c.Connectors[0].PilotTiers = []PilotTier{{Name: "standard", Ctx: 81920}, {Name: "mid", Ctx: 131072}, {Name: "big", Ctx: 196608}}
		c.Projects[1].MinNodeCtx = 100000 // lab: mid
	})
	r.sessions("lab", testProjectKey, "p2m-v7", 2)
	r.sessions("short", shortProjectKey, "other", 2)
	r.createTier("big")
	d := r.demandNow()
	if tierNum(t, d, "mid", "pilots_wanted") != 0 || tierNum(t, d, "standard", "pilots_wanted") != 1 {
		t.Fatalf("%v", d)
	}
}

func weightOf(n int) *int { return &n }

// museTiers is a connector's tiers with a second model family: Qwen's standard and big (the first
// family, no name), and three Muse tiers, two of them at the standard context.
func museTiers(smallWeight *int) []PilotTier {
	return []PilotTier{
		{Name: "standard", Ctx: 81920},
		{Name: "big", Ctx: 196608},
		{Name: "muse-small", Ctx: 81920, Family: "muse", Roles: []string{"agent-muse"}, UnlabelledWeight: smallWeight},
		{Name: "muse-std", Ctx: 81920, Family: "muse", Roles: []string{"agent-muse"}},
		{Name: "muse-big", Ctx: 196608, Family: "muse", Roles: []string{"agent-muse"}},
	}
}

// pilot_tiers with families: shared contexts only where a family is named, a role in one family, weights
// in range; kept smallest first in the config's order on a tie, with the first family's largest and
// smallest tiers for pilots without a tier and for chat.
func TestConnectorPilotTierFamiliesChecked(t *testing.T) {
	t.Parallel()
	mk := func(tiers ...PilotTier) (*connector, error) {
		ct, err := newConnectorTable([]Connector{{ID: "boinc", KeySHA256: []string{keyHash(testConnectorKey)}, MaxPilots: 1, PilotTiers: tiers}}, nil)
		if err != nil {
			return nil, err
		}
		return ct.byID["boinc"], nil
	}
	std := PilotTier{Name: "standard", Ctx: 81920}
	for name, tiers := range map[string][]PilotTier{
		"same ctx, no family":    {std, {Name: "other", Ctx: 81920}},
		"bad family":             {std, {Name: "m", Ctx: 81920, Family: "Muse"}},
		"bad role":               {std, {Name: "m", Ctx: 81920, Family: "muse", Roles: []string{"Agent"}}},
		"a role in two families": {{Name: "standard", Ctx: 81920, Roles: []string{"agent"}}, {Name: "m", Ctx: 81920, Family: "muse", Roles: []string{"agent"}}},
		"weight below 0":         {std, {Name: "m", Ctx: 81920, Family: "muse", UnlabelledWeight: weightOf(-1)}},
		"weight above the most":  {std, {Name: "m", Ctx: 81920, Family: "muse", UnlabelledWeight: weightOf(maxUnlabelledWeight + 1)}},
		"same name, families":    {std, {Name: "standard", Ctx: 196608, Family: "muse"}},
	} {
		if _, err := mk(tiers...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c, err := mk(museTiers(nil)...)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, pt := range c.tiers {
		names = append(names, pt.Name)
	}
	if !slices.Equal(names, []string{"standard", "muse-small", "muse-std", "big", "muse-big"}) || !slices.Equal(c.fam, []int{0, 1, 1, 0, 1}) ||
		!slices.Equal(c.weight, []int{1, 0, 0, 1, 0}) || c.nfam != 2 {
		t.Fatalf("tiers %v, families %v, weights %v, %d families", names, c.fam, c.weight, c.nfam)
	}
	if c.largestTier() != "big" || c.tierIndex("") != 3 || c.tierIndex("gone") != 3 {
		t.Fatalf("a pilot without a tier is not the first family's largest: %q %d", c.largestTier(), c.tierIndex(""))
	}
	if c.familyOfRole("agent-muse") != 1 || c.familyOfRole("agent") != 0 || c.familyOfRole("") != 0 {
		t.Fatal("familyOfRole")
	}
	if !c.mayClear("agent-muse", 196608) || c.mayClear("agent-muse", 200000) || !c.mayClear("deep", 196608) || !c.mayClear("muse-glimmer-1.5-30b", 196608) {
		t.Fatal("mayClear")
	}
	// A family listed first is the first family, whatever its name.
	if c, err = mk(PilotTier{Name: "q", Ctx: 81920, Family: "qwen"}, PilotTier{Name: "m", Ctx: 81920, Family: "muse"}); err != nil || !slices.Equal(c.fam, []int{0, 1}) {
		t.Fatalf("named first family: %v %v", c, err)
	}
}

func TestApportion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		total   int
		weights []int
		want    []int
	}{
		{4000, []int{1, 1}, []int{2000, 2000}},
		{5, []int{1, 1}, []int{3, 2}},
		{5, []int{0, 1, 0}, []int{0, 5, 0}},
		{10, []int{1, 2}, []int{3, 7}},
		{7, []int{3, 3, 3}, []int{3, 2, 2}},
		{0, []int{1, 1}, []int{0, 0}},
		{4, []int{0, 0}, nil},
	} {
		if got := apportion(tc.total, tc.weights); !slices.Equal(got, tc.want) {
			t.Errorf("apportion(%d, %v) = %v, want %v", tc.total, tc.weights, got, tc.want)
		}
	}
}

// With every tier in one family, offerPilots answers as it did before families.
func TestOfferPilotsOneFamilyUnchanged(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		nt := 1 + rng.IntN(4)
		target, out, unsent, waiting := make([]int, nt), make([]int, nt), make([]int, nt), make([]int, nt)
		for i := range nt {
			target[i] = rng.IntN(5)
			unsent[i] = rng.IntN(4)
			out[i] = unsent[i] + rng.IntN(4)
			waiting[i] = rng.IntN(unsent[i] + 1)
		}
		room := rng.IntN(6)
		w1, c1, u1 := offerPilots(target, out, unsent, waiting, room, nil)
		w2, c2, u2 := offerPilots(target, out, unsent, waiting, room, make([]int, nt))
		if !slices.Equal(w1, w2) || !slices.Equal(c1, c2) || u1 != u2 {
			t.Fatalf("target %v out %v unsent %v waiting %v room %d: %v %v %d against %v %v %d", target, out, unsent, waiting, room, w1, c1, u1, w2, c2, u2)
		}
	}
}

// One family's pilots never cover or take another's need.
func TestOfferPilotsFamiliesApart(t *testing.T) {
	t.Parallel()
	// tiers: standard, muse-small, big, muse-big; a big surplus and an unsent muse-big pilot.
	fam := []int{0, 1, 0, 1}
	wanted, cancel, _ := offerPilots([]int{0, 2, 0, 0}, []int{0, 0, 1, 1}, []int{0, 0, 0, 1}, []int{0, 0, 0, 0}, 10, fam)
	// muse-small's need of 2: the unsent muse-big covers one, the taken big one none; one more is offered
	// in muse-small (its own family, fewest offers).
	if !slices.Equal(wanted, []int{0, 1, 0, 0}) || !slices.Equal(cancel, []int{0, 0, 0, 0}) {
		t.Fatalf("wanted %v cancel %v", wanted, cancel)
	}
	// A standard need with only an unsent muse pilot: the muse pilot is cancelled, the need offered in Qwen's tiers.
	wanted, cancel, _ = offerPilots([]int{2, 0, 0, 0}, []int{0, 1, 0, 0}, []int{0, 1, 0, 0}, []int{0, 0, 0, 0}, 10, fam)
	if !slices.Equal(wanted, []int{1, 0, 1, 0}) || !slices.Equal(cancel, []int{0, 1, 0, 0}) {
		t.Fatalf("wanted %v cancel %v", wanted, cancel)
	}
}

// sessionsLabelled gives project n open tasks labelled model (none for "") and n more workers.
func (r *pilotRig) sessionsLabelled(project, key, kind, model string, n int) {
	r.t.Helper()
	tr := &taskRig{t: r.t, g: r.g}
	for i := range n {
		task := newTask(fmt.Sprintf("%s-%s-%d", project, model, i), kind)
		if model != "" {
			task["labels"] = map[string]string{"model": model}
		}
		if w, _ := tr.call("POST", "/v1/projects/"+project+"/tasks", key, task); w.Code != 201 {
			r.t.Fatalf("create: HTTP %d %s", w.Code, w.Body)
		}
		r.g.tasks.SawWorker(project, fmt.Sprintf("%s-%s-w%d", project, model, i), r.clock())
	}
}

// demandJSON is the demand answer without its time, for comparing two gateways'.
func demandJSON(t *testing.T, r *pilotRig) string {
	t.Helper()
	d := r.demandNow()
	delete(d, "at")
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// One family, named or not, with roles and weights set and labelled tasks: the demand is the same as
// before families.
func TestPilotDemandOneFamilyUnchanged(t *testing.T) {
	t.Parallel()
	load := func(r *pilotRig) {
		r.sessionsLabelled("short", shortProjectKey, "other", "", 3)
		r.sessionsLabelled("short", shortProjectKey, "other", "agent-muse", 2)
		r.sessionsLabelled("lab", testProjectKey, "p2m-v7", "agent", 3)
		r.createTier("standard")
	}
	plain := pilotTierRig(t, nil)
	load(plain)
	named := pilotTierRig(t, func(c *Config) {
		c.Connectors[0].PilotTiers = []PilotTier{{Name: "standard", Ctx: 81920, Family: "qwen", Roles: []string{"agent"}, UnlabelledWeight: weightOf(3)},
			{Name: "big", Ctx: 196608, Family: "qwen", Roles: []string{"agent", "deep"}, UnlabelledWeight: weightOf(0)}}
	})
	load(named)
	if a, b := demandJSON(t, plain), demandJSON(t, named); a != b {
		t.Fatalf("one named family changed the demand:\n%s\n%s", a, b)
	}
}

// museRig is a pilot tier rig with the Muse tiers beside Qwen's (museTiers).
func museRig(t *testing.T, smallWeight *int, mod func(*Config)) *pilotRig {
	return pilotTierRig(t, func(c *Config) {
		c.Connectors[0].PilotTiers = museTiers(smallWeight)
		if mod != nil {
			mod(c)
		}
	})
}

func checkFamilySums(t *testing.T, d map[string]any) {
	t.Helper()
	for _, k := range []string{"pilots_wanted", "cancel_unsent", "target"} {
		sum := 0
		for _, tier := range []string{"standard", "big", "muse-small", "muse-std", "muse-big"} {
			sum += tierNum(t, d, tier, k)
		}
		if sum != dnum(d, k) {
			t.Fatalf("%s: tiers sum to %d, top level %d: %v", k, sum, dnum(d, k), d)
		}
	}
}

// tierNums reads one number of every tier, as standard, big, muse-small, muse-std, muse-big.
func tierNums(t *testing.T, d map[string]any, k string) []int {
	t.Helper()
	var out []int
	for _, tier := range []string{"standard", "big", "muse-small", "muse-std", "muse-big"} {
		out = append(out, tierNum(t, d, tier, k))
	}
	return out
}

func TestPilotDemandFamilies(t *testing.T) {
	t.Parallel()
	t.Run("default weights: unlabelled work stays with the first family", func(t *testing.T) {
		r := museRig(t, nil, nil)
		r.sessionsLabelled("short", shortProjectKey, "other", "", 8)
		d := r.demandNow()
		if got := tierNums(t, d, "target"); !slices.Equal(got, []int{4, 0, 0, 0, 0}) {
			t.Fatalf("targets %v: %v", got, d)
		}
		if got := tierNums(t, d, "pilots_wanted"); !slices.Equal(got, []int{2, 2, 0, 0, 0}) {
			t.Fatalf("wanted %v: %v", got, d)
		}
		checkFamilySums(t, d)
	})
	t.Run("weights split unlabelled work between same-context tiers", func(t *testing.T) {
		r := museRig(t, weightOf(1), nil)
		r.sessionsLabelled("short", shortProjectKey, "other", "", 8)
		d := r.demandNow()
		// Half to standard, half to muse-small; each offered within its family, big tiers included.
		if got := tierNums(t, d, "target"); !slices.Equal(got, []int{2, 0, 2, 0, 0}) {
			t.Fatalf("targets %v: %v", got, d)
		}
		if got := tierNums(t, d, "pilots_wanted"); !slices.Equal(got, []int{1, 1, 1, 1, 0}) {
			t.Fatalf("wanted %v: %v", got, d)
		}
		checkFamilySums(t, d)
	})
	t.Run("a 3:1 weight", func(t *testing.T) {
		r := museRig(t, weightOf(1), func(c *Config) { c.Connectors[0].PilotTiers[0].UnlabelledWeight = weightOf(3) })
		r.sessionsLabelled("short", shortProjectKey, "other", "", 8)
		if got := tierNums(t, r.demandNow(), "target"); !slices.Equal(got, []int{3, 0, 1, 0, 0}) {
			t.Fatalf("targets %v", got)
		}
	})
	t.Run("labelled Muse work reaches only Muse tiers", func(t *testing.T) {
		r := museRig(t, nil, nil)
		r.sessionsLabelled("short", shortProjectKey, "other", "agent-muse", 6)
		r.sessionsLabelled("lab", testProjectKey, "p2m-v7", "agent-muse", 2) // lab's floor: muse-big
		d := r.demandNow()
		if got := tierNums(t, d, "target"); !slices.Equal(got, []int{0, 0, 3, 0, 1}) {
			t.Fatalf("targets %v: %v", got, d)
		}
		w := tierNums(t, d, "pilots_wanted")
		if w[0] != 0 || w[1] != 0 || w[2]+w[3]+w[4] != 4 || w[4] == 0 {
			t.Fatalf("wanted %v: %v", w, d)
		}
		checkFamilySums(t, d)
	})
	t.Run("labelled Qwen work stays with Qwen whatever the weights", func(t *testing.T) {
		r := museRig(t, weightOf(1000), nil)
		r.sessionsLabelled("short", shortProjectKey, "other", "agent", 4)
		if got := tierNums(t, r.demandNow(), "target"); !slices.Equal(got, []int{2, 0, 0, 0, 0}) {
			t.Fatalf("targets %v", got)
		}
	})
	t.Run("a family's work takes only its own nodes' slots", func(t *testing.T) {
		r := museRig(t, nil, func(c *Config) { c.NodeTokens = map[string]NodeToken{"home-token": {Operator: "owner"}} })
		r.sessionsLabelled("short", shortProjectKey, "other", "agent-muse", 2)
		r.g.addNodeForTest(&nodeConn{id: "home-qwen", token: "home-token", operator: "owner",
			models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q3", Roles: []string{"deep", "agent"}, Slots: 1, Ctx: 81920}}})
		if got := tierNums(t, r.demandNow(), "target"); !slices.Equal(got, []int{0, 0, 1, 0, 0}) {
			t.Fatalf("a Qwen node covered Muse work: %v", got)
		}
		r.g.addNodeForTest(&nodeConn{id: "home-muse", token: "home-token", operator: "owner",
			models: []protocol.ModelInfo{{Name: "muse-glimmer-1.5-30b-iq3", Roles: []string{"agent-muse"}, Slots: 1, Ctx: 81920}}})
		if d := r.demandNow(); dnum(d, "target") != 0 {
			t.Fatalf("a Muse node did not cover Muse work: %v", d)
		}
	})
	t.Run("unlabelled work takes another family's slots only with a weight", func(t *testing.T) {
		tok := func(c *Config) { c.NodeTokens = map[string]NodeToken{"home-token": {Operator: "owner"}} }
		muse := func(r *pilotRig) {
			r.g.addNodeForTest(&nodeConn{id: "home-muse", token: "home-token", operator: "owner",
				models: []protocol.ModelInfo{{Name: "muse-glimmer-1.5-30b-iq3", Roles: []string{"agent-muse"}, Slots: 1, Ctx: 81920}}})
		}
		r := museRig(t, nil, tok)
		muse(r)
		r.sessionsLabelled("short", shortProjectKey, "other", "", 2)
		if got := tierNums(t, r.demandNow(), "target"); !slices.Equal(got, []int{1, 0, 0, 0, 0}) {
			t.Fatalf("a Muse node covered unlabelled work at the default weights: %v", got)
		}
		r = museRig(t, weightOf(1), tok)
		muse(r)
		r.sessionsLabelled("short", shortProjectKey, "other", "", 2)
		if d := r.demandNow(); dnum(d, "target") != 0 {
			t.Fatalf("with a Muse weight a Muse node did not cover unlabelled work: %v", d)
		}
	})
	t.Run("a model's slots count for each family whose role it announces", func(t *testing.T) {
		r := museRig(t, nil, func(c *Config) { c.NodeTokens = map[string]NodeToken{"home-token": {Operator: "owner"}} })
		r.g.addNodeForTest(&nodeConn{id: "home-both", token: "home-token", operator: "owner",
			models: []protocol.ModelInfo{{Name: "x", Roles: []string{"agent-muse", "agent"}, Slots: 1, Ctx: 81920}}})
		r.sessionsLabelled("short", shortProjectKey, "other", "agent", 2)
		if d := r.demandNow(); dnum(d, "target") != 0 {
			t.Fatalf("a model announcing agent after agent-muse did not cover Qwen work: %v", d)
		}
	})
	t.Run("a Muse pilot covers no Qwen need", func(t *testing.T) {
		r := museRig(t, nil, nil)
		r.sessionsLabelled("short", shortProjectKey, "other", "", 2) // one standard pilot
		r.createTier("muse-std")
		d := r.demandNow()
		if tierNum(t, d, "muse-std", "cancel_unsent") != 1 || tierNum(t, d, "standard", "pilots_wanted") != 1 {
			t.Fatalf("%v", d)
		}
		checkFamilySums(t, d)
	})
	t.Run("chat and tierless pilots are the first family's", func(t *testing.T) {
		r := museRig(t, nil, func(c *Config) { c.Connectors[0].PilotsChatEnabled, c.Connectors[0].ChatHeadroom = true, 1 })
		if tier := r.demandNow()["chat"].(map[string]any)["tier"]; tier != "standard" {
			t.Fatalf("chat tier %v", tier)
		}
		id := r.createTier("-")
		if p, _ := r.g.sci.pilot("boinc", id); p.Tier != "big" {
			t.Fatalf("a pilot without a tier: %q", p.Tier)
		}
		// A host that ran only a Muse tier gets no chat pilot; one that ran a Qwen tier does.
		r.optIn("gh:6", "6", true)
		r.ranPilotOf("6", "muse-small")
		if w, _ := r.call("POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(time.Hour), "chat": true}, ""); w.Code != 409 {
			t.Fatalf("a chat pilot for a Muse-only host: HTTP %d %s", w.Code, w.Body)
		}
		r.ranPilotOf("6", "standard")
		if w, _ := r.call("POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(time.Hour), "chat": true, "tier": "muse-std"}, ""); w.Code != 400 {
			t.Fatalf("a chat pilot in a Muse tier: HTTP %d %s", w.Code, w.Body)
		}
		out := r.want(201, "POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(time.Hour), "chat": true, "tier": "standard"})
		if tier := out["pilot"].(map[string]any)["tier"]; tier != "standard" {
			t.Fatalf("chat pilot tier %v", tier)
		}
	})
}

// The model a real pilot announces (node/pilot: its tier's engine settings' one model) is the one the
// gateway holds a pilot of that tier to, for every tier of every family.
func TestPilotModelRefusalTiers(t *testing.T) {
	t.Parallel()
	for _, tier := range setup.AllTiers {
		announced := []protocol.ModelInfo{tier.Engine("llama-server", "model.gguf").ModelInfo()}
		if why := pilotModelRefusal(tier.Name, announced); why != "" {
			t.Errorf("%s: the real pilot's hello %v is refused: %s", tier.Name, announced, why)
		}
		if why := pilotModelRefusal(tier.Name, append(announced, protocol.ModelInfo{Name: "other", Slots: 1})); why == "" {
			t.Errorf("%s: a second model is accepted", tier.Name)
		}
		for _, other := range setup.AllTiers {
			if other.Alias != tier.Alias {
				if why := pilotModelRefusal(tier.Name, []protocol.ModelInfo{{Name: other.Alias, Slots: 1}}); why == "" {
					t.Errorf("%s: %s's model %s is accepted", tier.Name, other.Name, other.Alias)
				} else if len(why) > 123 {
					t.Errorf("%s: the reason does not fit a close frame: %q", tier.Name, why)
				}
			}
		}
	}
	// No tier (a connector without tiers), or one the node's tiers do not know: nothing to hold it to.
	for _, tier := range []string{"", "mid"} {
		if why := pilotModelRefusal(tier, []protocol.ModelInfo{{Name: "m", Slots: 1}}); why != "" {
			t.Errorf("tier %q: refused: %s", tier, why)
		}
	}
}

// dialPilotAs connects a raw pilot announcing models.
func dialPilotAs(t *testing.T, ctx context.Context, srv *httptest.Server, id, cred string, models ...string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/node/connect",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + cred}}})
	if err != nil {
		t.Fatal(err)
	}
	var infos []protocol.ModelInfo
	for _, m := range models {
		infos = append(infos, protocol.ModelInfo{Name: m, Roles: []string{"agent"}, Slots: 1, Ctx: 81920})
	}
	hello, _ := json.Marshal(protocol.Msg{Type: protocol.TypeHello, NodeID: id, Protocol: protocol.LegacyVersion, Models: infos})
	c.Write(ctx, websocket.MessageText, hello)
	return c
}

// A pilot connects only announcing its own tier's model: an honest Qwen or Muse pilot registers, one
// announcing a larger tier's model (which its answers would be priced by) is refused, and logged.
func TestPilotHelloMustAnnounceItsTierModel(t *testing.T) {
	t.Parallel()
	logs := &lockedBuf{}
	r := newPilotRigLog(t, func(c *Config) {
		c.Connectors[0].MaxPilots, c.Connectors[0].MintPerHour = 20, 100
		c.Connectors[0].PilotTiers = append(museTiers(nil), PilotTier{Name: "mid", Ctx: 131072, NodeTier: "big"})
	}, logs)
	srv := httptest.NewServer(r.g.Handler())
	defer srv.Close()
	alias := func(tier string) string {
		a, ok := tierAlias(tier)
		if !ok {
			t.Fatalf("no node tier %q", tier)
		}
		return a
	}
	create := func(tier string) (string, string) {
		out := r.want(201, "POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(48 * time.Hour), "tier": tier})
		id, cred := out["pilot"].(map[string]any)["id"].(string), out["credential"].(string)
		r.bind(id, "5")
		return id, cred
	}
	for _, tc := range []struct {
		tier     string
		announce []string
		ok       bool
	}{
		{"standard", []string{alias("standard")}, true},
		{"muse-small", []string{alias("muse-small")}, true},
		{"muse-std", []string{alias("muse-std")}, true},
		{"muse-small", []string{alias("muse-big")}, false},
		{"standard", []string{alias("big")}, false},
		{"muse-std", []string{alias("muse-std"), alias("muse-big")}, false},
		{"mid", []string{alias("big")}, true}, // its node_tier's model
		{"mid", []string{alias("standard")}, false},
	} {
		t.Run(tc.tier+" as "+strings.Join(tc.announce, "+"), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			id, cred := create(tc.tier)
			c := dialPilotAs(t, ctx, srv, id, cred, tc.announce...)
			defer c.CloseNow()
			if !tc.ok {
				if err := readClose(ctx, c); !strings.Contains(err.Error(), "announces its tier's model "+alias(nodeTierOf(r.g.connector("boinc"), tc.tier))+" alone") {
					t.Fatalf("closed with %v", err)
				}
				logged := false
				for _, l := range strings.Split(logs.String(), "\n") {
					logged = logged || strings.Contains(l, "pilot refused: announced model is not its tier's") && strings.Contains(l, "pilot="+id)
				}
				if !logged {
					t.Fatalf("no refusal logged for %s: %s", id, logs.String())
				}
				if p, _ := r.g.sci.pilot("boinc", id); p.First != nil {
					t.Fatal("the refused pilot's record was marked connected")
				}
				return
			}
			go readClose(ctx, c)
			testkit.Eventually(t, "the honest pilot to register", func() bool {
				var n *nodeConn
				r.g.editRoutingForTest(func(rs *routingView) { n = rs.node[id] })
				return n != nil
			})
		})
	}
}

// When a pilot's cap or its account's day cap keeps credit from an answer, the gateway logs it once
// per connection: the pilot, the cap and what it dropped, no account.
func TestPilotCapBindsLoggedOnce(t *testing.T) {
	t.Parallel()
	logs := &lockedBuf{}
	r := newPilotRigLog(t, nil, logs) // caps: 10 a pilot, 15 an account's day
	a, _ := r.create()
	b, _ := r.create()
	serve := func(n *nodeConn, credit float64) {
		r.g.pilotServed(n, &usageRecord{Time: r.clock(), Outcome: "ok", Credit: credit})
	}
	capped := func() []string {
		var out []string
		for _, l := range strings.Split(logs.String(), "\n") {
			if strings.Contains(l, "pilot credit capped") {
				out = append(out, l)
			}
		}
		return out
	}
	na := &nodeConn{id: a, pilot: a, connector: "boinc", account: "gh:5"}
	serve(na, 6)
	if l := capped(); len(l) != 0 {
		t.Fatalf("logged below the cap: %v", l)
	}
	serve(na, 6) // 4 of 6 fit under the pilot's 10
	serve(na, 6) // none fits
	l := capped()
	if len(l) != 1 || !strings.Contains(l[0], "pilot="+a) || !strings.Contains(l[0], "cap=pilot") ||
		!strings.Contains(l[0], "limit=10") || !strings.Contains(l[0], "dropped=2") || strings.Contains(l[0], "gh:5") {
		t.Fatalf("pilot cap: %v", l)
	}
	nb := &nodeConn{id: b, pilot: b, connector: "boinc", account: "gh:5"}
	serve(nb, 6) // the account has 10 today: 5 of 6 fit under its 15
	serve(nb, 6)
	l = capped()
	if len(l) != 2 || !strings.Contains(l[1], "pilot="+b) || !strings.Contains(l[1], "cap=account-day") ||
		!strings.Contains(l[1], "limit=15") || !strings.Contains(l[1], "dropped=1") {
		t.Fatalf("account-day cap: %v", l)
	}
	if p, _ := r.g.sci.pilot("boinc", a); p.Credit != 10 {
		t.Fatalf("pilot a's credit %v, want 10", p.Credit)
	}
	if p, _ := r.g.sci.pilot("boinc", b); p.Credit != 5 {
		t.Fatalf("pilot b's credit %v, want 5", p.Credit)
	}
}
