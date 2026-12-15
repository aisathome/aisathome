// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"net/http"
	"slices"
	"testing"
	"time"
)

// ranPilot has a pilot of user run on its host "h"+user (bind, connect) and end: that host has run a
// pilot, as a chat pilot's target must have.
func (r *pilotRig) ranPilot(user string) { r.ranPilotOf(user, "-") }

// ranPilotOf is ranPilot with a pilot of tier ("-": none given, the largest).
func (r *pilotRig) ranPilotOf(user, tier string) {
	r.t.Helper()
	id := r.createTier(tier)
	r.bind(id, user)
	if ok, err := r.g.sci.pilotConnected(id, "aisathome-node/0.7.0", r.clock()); !ok || err != nil {
		r.t.Fatalf("connect: %v %v", ok, err)
	}
	r.want(200, "POST", pilotsPath+"/"+id+"/reported", testConnectorKey, map[string]any{"outcome": "success"})
}

// chatRig: chat on the boinc connector's pilots, one pilot of headroom, two users opted in ("6", "7")
// and one whose account chose science only ("5"), each with a host that ran a pilot.
func chatRig(t *testing.T) *pilotRig {
	r := newPilotRig(t, func(c *Config) {
		c.Connectors[0].MaxPilots, c.Connectors[0].MintPerHour, c.Connectors[0].UnsentBuffer = 6, 40, 2
		c.Connectors[0].PilotsChatEnabled, c.Connectors[0].ChatHeadroom = true, 1
	})
	r.optIn("gh:7", "7", true)
	r.optIn("gh:6", "6", true)
	if err := r.g.accounts.AddAccount("gh:5", r.clock()); err != nil {
		t.Fatal(err)
	}
	if err := r.g.accounts.Link("gh:5", "boinc", "5", r.clock()); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"5", "6", "7"} {
		r.ranPilot(u)
	}
	return r
}

func (r *pilotRig) chatDemand() map[string]any {
	r.t.Helper()
	return r.want(200, "GET", "/v1/connectors/boinc/demand", testConnectorKey, nil)["chat"].(map[string]any)
}

// createChat makes a chat pilot; it returns its id, credential and target user (its host is "h"+user).
func (r *pilotRig) createChat() (string, string, string) {
	r.t.Helper()
	out := r.want(201, "POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(48 * time.Hour), "chat": true})
	p := out["pilot"].(map[string]any)
	if p["target_host"] != "h"+p["target_user"].(string) {
		r.t.Fatalf("chat pilot's target: %v", p)
	}
	return p["id"].(string), out["credential"].(string), p["target_user"].(string)
}

func cancelled(d map[string]any) []string {
	var out []string
	for _, v := range d["cancel"].([]any) {
		out = append(out, v.(string))
	}
	return out
}

// The chat headroom is made of chat pilots, each for one host of an opted-in user that ran a pilot; the
// demand counts them apart from the others, and the next one goes to the host that had one least
// recently.
func TestChatPilots(t *testing.T) {
	t.Parallel()
	r := chatRig(t)
	d := r.chatDemand()
	if dnum(d, "pilots") != 1 || dnum(d, "pilots_wanted") != 1 || dnum(d, "hosts") != 2 || len(cancelled(d)) != 0 {
		t.Fatalf("one chat pilot of headroom, two hosts: %v", d)
	}
	// An ordinary pilot is no chat pilot: it has no target, and covers no headroom.
	if id, _ := r.create(); id == "" {
		t.Fatal("no pilot")
	}
	if d := r.chatDemand(); dnum(d, "pilots_wanted") != 1 {
		t.Fatalf("an ordinary pilot counted as headroom: %v", d)
	}
	a, _, ua := r.createChat()
	if ua != "6" {
		t.Fatalf("first chat pilot for user %q, want 6 (none had one; by id)", ua)
	}
	if p, _ := r.g.sci.pilot("boinc", a); p.TargetUser != "6" || p.TargetHost != "h6" {
		t.Fatalf("record: %+v", p)
	}
	full := r.want(200, "GET", "/v1/connectors/boinc/demand", testConnectorKey, nil)
	if d := full["chat"].(map[string]any); dnum(d, "outstanding") != 1 || dnum(d, "pilots_wanted") != 0 {
		t.Fatalf("one chat pilot unsent: %v", d)
	}
	// Not in unsent_buffer (2): the ordinary pilots still have one place.
	if dnum(full["pilots"].(map[string]any), "created") != 2 {
		t.Fatalf("pilots by state: %v", full)
	}
	// A second one goes to the user without one; the oldest unsent beyond the headroom is to be cancelled.
	r.advance(time.Minute)
	b, _, ub := r.createChat()
	if ub != "7" {
		t.Fatalf("second chat pilot for user %q, want 7", ub)
	}
	if d := r.chatDemand(); dnum(d, "outstanding") != 1 || !slices.Equal(cancelled(d), []string{a}) {
		t.Fatalf("two chat pilots, headroom 1: %v", d)
	}
	r.want(200, "POST", pilotsPath+"/"+a+"/reported", testConnectorKey, map[string]any{"outcome": "cancelled"})
	// Nobody took b for chatUnsentWindow, and user 6 has none: b is cancelled and the next goes to 6.
	r.advance(chatUnsentWindow - time.Minute)
	if d := r.chatDemand(); len(cancelled(d)) != 0 || dnum(d, "pilots_wanted") != 0 {
		t.Fatalf("b unsent for less than the window: %v", d)
	}
	r.advance(time.Minute)
	if d := r.chatDemand(); !slices.Equal(cancelled(d), []string{b}) || dnum(d, "pilots_wanted") != 1 {
		t.Fatalf("b unsent for the window: %v", d)
	}
	r.want(200, "POST", pilotsPath+"/"+b+"/reported", testConnectorKey, map[string]any{"outcome": "cancelled"})
	c, _, uc := r.createChat()
	if uc != "6" {
		t.Fatalf("after 7's was not taken: user %q, want 6 (its last chat pilot is older)", uc)
	}
	// With no other user free, a chat pilot waiting past the window is kept: 7 has none, so make one
	// for 7 too and let both wait.
	r.advance(chatUnsentWindow)
	if d := r.chatDemand(); !slices.Equal(cancelled(d), []string{c}) {
		t.Fatalf("c waited, 7 free: %v", d)
	}
	_, _, ud := r.createChat()
	r.advance(chatUnsentWindow)
	if d := r.chatDemand(); ud != "7" || !slices.Equal(cancelled(d), []string{c}) {
		// c is the oldest of two counted: cancelled as the surplus, not for its wait.
		t.Fatalf("both users have one: %s %v", ud, d)
	}
	// Taken and bound by its user: it counts until it fails to connect in pilotConnectWindow.
	r.bind(c, "6")
	if d := r.chatDemand(); dnum(d, "outstanding") != 1 || len(cancelled(d)) != 1 {
		t.Fatalf("c bound, d unsent: %v", d)
	}
	r.advance(pilotConnectWindow)
	if d := r.chatDemand(); dnum(d, "outstanding") != 1 || len(cancelled(d)) != 0 {
		t.Fatalf("c unconnected, d unsent: %v", d)
	}
}

// A chat pilot's user who opts out (or chat on pilots goes off) has its unsent chat pilots cancelled, and
// no chat pilot is made while nobody may have one.
func TestChatPilotsFollowTheOptIn(t *testing.T) {
	t.Parallel()
	r := chatRig(t)
	a, _, ua := r.createChat()
	if ua != "6" {
		t.Fatalf("target %q", ua)
	}
	if err := r.g.accounts.SetServe("gh:6", ServeScience); err != nil {
		t.Fatal(err)
	}
	if d := r.chatDemand(); !slices.Equal(cancelled(d), []string{a}) || dnum(d, "hosts") != 1 || dnum(d, "pilots_wanted") != 1 {
		t.Fatalf("its user opted out: %v", d)
	}
	if _, _, u := r.createChat(); u != "7" {
		t.Fatalf("after 6 opted out: user %q", u)
	}
	if err := r.g.accounts.SetServe("gh:7", ServeScience); err != nil {
		t.Fatal(err)
	}
	if d := r.chatDemand(); dnum(d, "pilots") != 0 || dnum(d, "pilots_wanted") != 0 || len(cancelled(d)) != 2 {
		t.Fatalf("nobody opted in: %v", d)
	}
	if w, _ := r.call("POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(48 * time.Hour), "chat": true}, ""); w.Code != http.StatusConflict {
		t.Fatalf("chat pilot with nobody opted in: HTTP %d", w.Code)
	}
	// Opted in again, but chat on pilots off for the connector: none either.
	if err := r.g.accounts.ChooseServe("gh:7", ServeChat, ViaAccountPage, true, r.clock()); err != nil {
		t.Fatal(err)
	}
	// Its unsent chat pilot (not cancelled yet) counts again; 6's is still to be cancelled.
	if d := r.chatDemand(); dnum(d, "hosts") != 1 || dnum(d, "outstanding") != 1 || !slices.Equal(cancelled(d), []string{a}) {
		t.Fatalf("opted in again: %v", d)
	}
	cfg := r.g.cfg
	cfg.Connectors = testConnectors()
	cfg.Connectors[0].MaxPilots, cfg.Connectors[0].MintPerHour, cfg.Connectors[0].ChatHeadroom = 6, 40, 1
	r.g.Reload(cfg)
	if w, _ := r.call("POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(48 * time.Hour), "chat": true}, ""); w.Code != http.StatusConflict {
		t.Fatalf("chat pilot with pilots_chat_enabled off: HTTP %d", w.Code)
	}
	if d := r.chatDemand(); dnum(d, "pilots") != 0 || len(cancelled(d)) != 2 {
		t.Fatalf("chat off: %v", d)
	}
}

// A chat pilot that a connector let a science-only user's machine take serves science only: the target
// is the connector's to keep, and the gateway's rules for a pilot hold whatever it did.
func TestChatPilotOnAScienceOnlyHost(t *testing.T) {
	t.Parallel()
	r := chatRig(t)
	id, cred, _ := r.createChat()
	r.bind(id, "5")
	pl, _, _ := r.g.authPilot(cred)
	if pl == nil || !pl.scienceOnly {
		t.Fatalf("chat pilot bound to a science-only user: %+v", pl)
	}
	n := r.pilotNode(cred, 1)
	if (&route{class: ClassChat}).allows(n, r.clock()) {
		t.Error("a science-only user's machine got chat")
	}
	if !(&route{class: ClassScience, project: "lab"}).allows(n, r.clock()) {
		t.Error("and no science")
	}
	// Its target's machine, opted in: chat.
	id, cred, u := r.createChat()
	r.bind(id, u)
	if pl, _, _ := r.g.authPilot(cred); pl == nil || pl.scienceOnly {
		t.Fatalf("chat pilot on its target's machine: %+v", pl)
	}
}

// Without tiers the chat pilots have none; with them, the demand asks for the smallest, and a chat pilot's
// tier is checked as any pilot's. The gateway gives a chat pilot the largest tier its target host ran a
// pilot of, never a smaller one than asked for.
func TestChatPilotTier(t *testing.T) {
	t.Parallel()
	r := pilotTierRig(t, func(c *Config) { c.Connectors[0].PilotsChatEnabled, c.Connectors[0].ChatHeadroom = true, 1 })
	r.optIn("gh:6", "6", true)
	r.ranPilotOf("6", "standard")
	if d := r.chatDemand(); d["tier"] != "standard" {
		t.Fatalf("%v", d)
	}
	chatTier := func(asked string) string {
		t.Helper()
		out := r.want(201, "POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(48 * time.Hour), "chat": true, "tier": asked})
		p := out["pilot"].(map[string]any)
		if p["target_user"] != "6" {
			t.Fatalf("%v", p)
		}
		r.want(200, "POST", pilotsPath+"/"+p["id"].(string)+"/reported", testConnectorKey, map[string]any{"outcome": "cancelled"})
		return p["tier"].(string)
	}
	// A host that ran standard pilots only (a 16 GB card): standard, or what is asked.
	if got := chatTier("standard"); got != "standard" {
		t.Fatalf("a standard host: %q", got)
	}
	if got := chatTier("big"); got != "big" {
		t.Fatalf("big asked for: %q", got)
	}
	// A pilot of a tier the config no longer has says nothing about the card.
	if _, err := r.g.sci.db.Exec(`UPDATE pilots SET tier = 'gone' WHERE target_host = '' AND ext_host = 'h6'`); err != nil {
		t.Fatal(err)
	}
	if got := chatTier("standard"); got != "standard" {
		t.Fatalf("a removed tier: %q", got)
	}
	// It ran a big pilot (a 24 GB card): big chat pilots, with the long context.
	r.ranPilotOf("6", "big")
	if got := chatTier("standard"); got != "big" {
		t.Fatalf("a host that ran a big pilot: %q", got)
	}
	r.want(201, "POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(48 * time.Hour), "chat": true, "tier": "standard"})
	// It is not in the tier's numbers.
	if d := r.demandNow(); tierNum(t, d, "standard", "outstanding") != 0 || tierNum(t, d, "standard", "unsent") != 0 {
		t.Fatalf("chat pilot in the tier's numbers: %v", d)
	}
	r.want(400, "POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(48 * time.Hour), "chat": true, "tier": "huge"})
}

// A chat pilot's target is a host that ran a pilot in the last chatHostDays and that no hold covers: an
// opted-in user whose machines never ran one gets none, nor does a held host.
func TestChatPilotHosts(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, func(c *Config) {
		c.Connectors[0].MaxPilots, c.Connectors[0].MintPerHour = 6, 40
		c.Connectors[0].PilotsChatEnabled, c.Connectors[0].ChatHeadroom = true, 1
	})
	r.optIn("gh:6", "6", true)
	if d := r.chatDemand(); dnum(d, "opt_ins") != 1 || dnum(d, "hosts") != 0 || dnum(d, "pilots") != 0 {
		t.Fatalf("opted in, no host ran a pilot: %v", d)
	}
	if w, _ := r.call("POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(48 * time.Hour), "chat": true}, ""); w.Code != http.StatusConflict {
		t.Fatalf("chat pilot without a host: HTTP %d", w.Code)
	}
	// Bound but never connected: not yet.
	id, _ := r.create()
	r.bind(id, "6")
	if d := r.chatDemand(); dnum(d, "hosts") != 0 {
		t.Fatalf("a host whose pilot never connected: %v", d)
	}
	r.ranPilot("6")
	if d := r.chatDemand(); dnum(d, "hosts") != 1 || dnum(d, "pilots") != 1 {
		t.Fatalf("a host that ran a pilot: %v", d)
	}
	// Held: none.
	until := r.clock().Add(24 * time.Hour)
	if err := r.g.accounts.HoldHost(HostHold{Connector: "boinc", Kind: HoldHost, ID: "h6", User: "6", Rule: "model-check",
		Pilot: id, At: r.clock(), Until: &until}); err != nil {
		t.Fatal(err)
	}
	if d := r.chatDemand(); dnum(d, "hosts") != 0 {
		t.Fatalf("a held host: %v", d)
	}
	if err := r.g.accounts.ClearHostHold("boinc", HoldHost, "h6"); err != nil {
		t.Fatal(err)
	}
	// Its last pilot connected longer ago than chatHostDays: none.
	r.advance(chatHostDays*24*time.Hour + time.Minute)
	if d := r.chatDemand(); dnum(d, "hosts") != 0 {
		t.Fatalf("a host that ran a pilot %d days ago: %v", chatHostDays, d)
	}
}
