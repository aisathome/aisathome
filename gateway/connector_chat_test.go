// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"net/http"
	"slices"
	"testing"
	"time"
)

// chatRig: chat on the boinc connector's pilots, one pilot of headroom, two users opted in ("6", "7")
// and one whose account chose science only ("5").
func chatRig(t *testing.T) *pilotRig {
	r := newPilotRig(t, func(c *Config) {
		c.Connectors[0].MaxPilots, c.Connectors[0].MintPerHour, c.Connectors[0].UnsentBuffer = 6, 20, 2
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
	return r
}

func (r *pilotRig) chatDemand() map[string]any {
	r.t.Helper()
	return r.want(200, "GET", "/v1/connectors/boinc/demand", testConnectorKey, nil)["chat"].(map[string]any)
}

// createChat makes a chat pilot; it returns its id, credential and target user.
func (r *pilotRig) createChat() (string, string, string) {
	r.t.Helper()
	out := r.want(201, "POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(48 * time.Hour), "chat": true})
	p := out["pilot"].(map[string]any)
	return p["id"].(string), out["credential"].(string), p["target_user"].(string)
}

func cancelled(d map[string]any) []string {
	var out []string
	for _, v := range d["cancel"].([]any) {
		out = append(out, v.(string))
	}
	return out
}

// The chat headroom is made of chat pilots, each for one opted-in user; the demand counts them apart
// from the others, and the next one goes to the user who had one least recently.
func TestChatPilots(t *testing.T) {
	r := chatRig(t)
	d := r.chatDemand()
	if dnum(d, "pilots") != 1 || dnum(d, "pilots_wanted") != 1 || dnum(d, "users") != 2 || len(cancelled(d)) != 0 {
		t.Fatalf("one chat pilot of headroom, two users: %v", d)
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
	if p, _ := r.g.sci.pilot("boinc", a); p.TargetUser != "6" {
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
	r := chatRig(t)
	a, _, ua := r.createChat()
	if ua != "6" {
		t.Fatalf("target %q", ua)
	}
	if err := r.g.accounts.SetServe("gh:6", ServeScience); err != nil {
		t.Fatal(err)
	}
	if d := r.chatDemand(); !slices.Equal(cancelled(d), []string{a}) || dnum(d, "users") != 1 || dnum(d, "pilots_wanted") != 1 {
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
	if d := r.chatDemand(); dnum(d, "users") != 1 || dnum(d, "outstanding") != 1 || !slices.Equal(cancelled(d), []string{a}) {
		t.Fatalf("opted in again: %v", d)
	}
	cfg := r.g.cfg
	cfg.Connectors = testConnectors()
	cfg.Connectors[0].MaxPilots, cfg.Connectors[0].MintPerHour, cfg.Connectors[0].ChatHeadroom = 6, 20, 1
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

// Without tiers the chat pilots have none; with them, the smallest, and a chat pilot's tier is checked as
// any pilot's.
func TestChatPilotTier(t *testing.T) {
	r := pilotTierRig(t, func(c *Config) { c.Connectors[0].PilotsChatEnabled, c.Connectors[0].ChatHeadroom = true, 1 })
	r.optIn("gh:6", "6", true)
	if d := r.chatDemand(); d["tier"] != "standard" {
		t.Fatalf("%v", d)
	}
	out := r.want(201, "POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(48 * time.Hour), "chat": true, "tier": "standard"})
	if p := out["pilot"].(map[string]any); p["tier"] != "standard" || p["target_user"] != "6" {
		t.Fatalf("%v", p)
	}
	// It is not in the tier's numbers.
	if d := r.demandNow(); tierNum(t, d, "standard", "outstanding") != 0 || tierNum(t, d, "standard", "unsent") != 0 {
		t.Fatalf("chat pilot in the tier's numbers: %v", d)
	}
	r.want(400, "POST", pilotsPath, testConnectorKey, map[string]any{"deadline": r.clock().Add(48 * time.Hour), "chat": true, "tier": "huge"})
}
