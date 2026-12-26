// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/protocol"
)

// An accounts file from before the merged settings: every account starts at science only and is asked
// to choose, whatever it served before; its acceptance of the terms is kept. An account with a key that
// did not allow other people's nodes uses only its own nodes, and is told why. Written once, not again.
func TestMigrateSettings(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	terms := &Acceptance{Version: OperatorTermsVersion, At: at, Via: ViaNodeCreated}
	link := []AccountLink{{Connector: "boinc", User: "5", Linked: at}}
	for _, c := range []struct {
		name     string
		a        Account
		wantPref string
		fromKeys bool
		schema   int
	}{
		{"nodes, terms accepted", Account{OperatorTerms: terms}, NodePrefOwn, false, 0},
		{"terms and chat on pilots", Account{OperatorTerms: terms, Links: link, PilotChatOn: true}, NodePrefOwn, false, 0},
		{"science only on my nodes", Account{TermsWithdrawn: &at}, NodePrefOwn, false, 0},
		{"nothing chosen", Account{}, NodePrefOwn, false, 0},
		{"own only stays", Account{NodePref: NodePrefOnly, Keys: []AccountKey{{Hash: "h1"}}}, NodePrefOnly, false, 0},
		{"any node, keys allow tools", Account{NodePref: NodePrefAny, Keys: []AccountKey{{Hash: "h1", Agents: true}}}, NodePrefAny, false, 0},
		{"a key without consent", Account{NodePref: NodePrefAny, Keys: []AccountKey{{Hash: "h1", Agents: true}, {Hash: "h2"}}}, NodePrefOnly, true, 0},
		{"chat from the earlier form (schema 1)", Account{Serve: ServeChat, OperatorTerms: terms}, NodePrefOwn, false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "accounts.json")
			a := c.a
			a.ID, a.Status, a.Created = "gh:1", StatusActive, at
			raw, _ := json.Marshal(map[string]any{"settings": AccountSettings{MaxActive: 10}, "accounts": []Account{a}, "schema": c.schema})
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := OpenAccountStore(path)
			if err != nil {
				t.Fatal(err)
			}
			got, _, _ := s.Get("gh:1")
			if got.Serve != ServeScience || !got.ServeAsk || got.servesChat(OperatorTermsVersion) || got.PilotChatOn {
				t.Errorf("serve %q, ask %v, serves chat %v, pilot_chat_on %v: want science only, asked", got.Serve, got.ServeAsk, got.servesChat(OperatorTermsVersion), got.PilotChatOn)
			}
			if got.NodePref != c.wantPref || got.PrefFromKeys != c.fromKeys {
				t.Errorf("node pref %q (from keys %v), want %q (%v)", got.NodePref, got.PrefFromKeys, c.wantPref, c.fromKeys)
			}
			if (got.OperatorTerms == nil) != (c.a.OperatorTerms == nil) || (got.OperatorTerms != nil && *got.OperatorTerms != *c.a.OperatorTerms) {
				t.Errorf("the migration changed the acceptance record: %+v", got.OperatorTerms)
			}
			written, _ := os.ReadFile(path)
			if !strings.Contains(string(written), `"schema": 2`) || strings.Contains(string(written), "pilot_chat_on") {
				t.Errorf("file after the migration:\n%s", written)
			}
			// Done once: a choice made afterwards is not migrated again, and it ends the question.
			if err := s.SetServe("gh:1", ServeChat); err != nil {
				t.Fatal(err)
			}
			s2, err := OpenAccountStore(path)
			if err != nil {
				t.Fatal(err)
			}
			if got, _, _ := s2.Get("gh:1"); got.Serve != ServeChat || got.ServeAsk || got.NodePref != c.wantPref {
				t.Errorf("migrated again: %q %v %q", got.Serve, got.ServeAsk, got.NodePref)
			}
		})
	}
}

// After the migration the page asks once, with the setting at the top, until the account chooses either
// way; a node made meanwhile serves science only. The note on "Where your requests run" stays until the
// account saves that setting. Choosing chat needs no other step when the kept terms are current.
func TestMigratedAccountIsAsked(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	for _, id := range []string{"gh:1", "gh:2"} {
		r.addAccount(id, StatusActive)
		r.g.accounts.EditForTest(func(f *AccountsFile) error {
			a := f.find(id)
			a.Serve, a.ServeAsk, a.NodePref, a.PrefFromKeys = ServeScience, true, NodePrefOnly, true
			a.OperatorTerms = &Acceptance{Version: OperatorTermsVersion, At: r.clock(), Via: ViaNodeCreated}
			return nil
		})
	}
	page := r.page("gh:1")
	if strings.Count(page, "data-serve-ask><strong>Choose what your nodes serve.</strong>") != 1 || strings.Contains(page, "We simplified this") || strings.Count(page, `id="serve"`) != 1 ||
		strings.Index(page, `id="serve"`) > strings.Index(page, `id="nodes"`) || !strings.Contains(page, "data-serve-change open") {
		t.Error("the question is not once, with the setting, at the top")
	}
	if !strings.Contains(r.tab("gh:1", "use"), "Set to Only my nodes because one of your API keys didn't allow other people's nodes. Change it here.") {
		t.Error("no note on where requests run")
	}
	if !strings.Contains(page, "Your machines serve science only until you choose") {
		t.Error("the node form says the account chose")
	}
	if _, _, _, err := r.g.accounts.addNode("gh:1", "n", time.Now(), nil, true); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.servesChat(OperatorTermsVersion) || !a.ServeAsk {
		t.Errorf("a node made before the choice: %+v", a)
	}
	r.form("gh:1", "/account/operator", url.Values{"serve": {"chat"}, "version": {OperatorTermsVersion}})
	r.form("gh:2", "/account/operator", url.Values{"serve": {"science"}})
	for id, chat := range map[string]bool{"gh:1": true, "gh:2": false} {
		a, _, _ := r.g.accounts.Get(id)
		if a.ServeAsk || a.servesChat(OperatorTermsVersion) != chat {
			t.Errorf("%s after choosing: ask %v, serves chat %v", id, a.ServeAsk, a.servesChat(OperatorTermsVersion))
		}
		page := r.page(id)
		if strings.Contains(page, "data-serve-ask") || strings.Contains(page, "<strong>Choose what your nodes serve.</strong>") || strings.Index(page, `id="serve"`) < strings.Index(page, `id="nodes"`) ||
			strings.Contains(page, "data-serve-change open") {
			t.Errorf("%s: still asked", id)
		}
	}
	r.form("gh:1", "/account/nodes/pref", url.Values{"form": {"where"}, "pref": {NodePrefOnly}})
	if strings.Contains(r.tab("gh:1", "use"), "Set to Only my nodes because") || !strings.Contains(r.tab("gh:2", "use"), "Set to Only my nodes because") {
		t.Error("the note did not end with a save of the setting, or ended without one")
	}
}

// A key follows its account: requests with tools may reach other people's nodes unless the account uses
// only its own nodes. New keys say so to an older gateway too (Agents).
func TestKeysFollowTheAccount(t *testing.T) {
	t.Parallel()
	s, err := OpenAccountStore(filepath.Join(t.TempDir(), "accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := s.AddAccount("gh:1", now); err != nil {
		t.Fatal(err)
	}
	key, err := s.AddKey("gh:1", 3, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a, _, _ := s.Get("gh:1"); !a.Keys[0].Agents {
		t.Error("a new key does not say it allows tools on other people's nodes")
	}
	for _, c := range []struct {
		pref   string
		agents bool
	}{{NodePrefOwn, true}, {NodePrefAny, true}, {NodePrefOnly, false}} {
		if err := s.SetNodePref("gh:1", c.pref); err != nil {
			t.Fatal(err)
		}
		if _, agents, ok := s.keyAccount(key); !ok || agents != c.agents {
			t.Errorf("node pref %q: agents %v, want %v", c.pref, agents, c.agents)
		}
	}
}

// One source of truth for what an account's machines serve: its nodes' routing, its pilots' routing,
// the count of chat opt-ins and the account page all follow Account.servesChat, for every combination of
// the choice, the acceptance and a BOINC link. The page shows one badge, which agrees.
func TestServesOneSourceOfTruth(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, func(c *Config) { c.Connectors[0].PilotsChatEnabled = true })
	at := r.clock()
	for i, serve := range []string{"", ServeScience, ServeChat} {
		for j, terms := range []*Acceptance{nil, {Version: OperatorTermsVersion, At: at}, {Version: "2020-01-01", At: at}} {
			for _, linked := range []bool{false, true} {
				id := "gh:" + string(rune('1'+i)) + string(rune('1'+j))
				if linked {
					id += "0"
				}
				r.addAccount(id, StatusActive)
				r.g.accounts.EditForTest(func(f *AccountsFile) error {
					a := f.find(id)
					a.Serve, a.OperatorTerms = serve, terms
					if linked {
						a.Links = []AccountLink{{Connector: "boinc", User: id[3:], Linked: at}}
					}
					return nil
				})
				a, _, _ := r.g.accounts.Get(id)
				want := serve == ServeChat && terms != nil && terms.Version == OperatorTermsVersion
				if a.servesChat(OperatorTermsVersion) != want {
					t.Fatalf("%s: servesChat %v, want %v", id, a.servesChat(OperatorTermsVersion), want)
				}
				node := r.g.rulesFor(id, NodeToken{}).terms
				var pilot bool
				if linked {
					_, chatOn, live := r.g.accounts.pilotAccountState(id, "boinc", id[3:])
					pilot = live && !pilotScienceOnly(r.g.connector("boinc"), id[3:], chatOn) && node
					if pilot != want {
						t.Errorf("%s: a pilot serves chat %v, want %v", id, pilot, want)
					}
				}
				if node != want {
					t.Errorf("%s: a node serves chat %v, want %v", id, node, want)
				}
				d := r.g.accountData(id)
				if d.ServesChat != want {
					t.Errorf("%s: the page says serves chat %v, want %v", id, d.ServesChat, want)
				}
				page := r.page(id)
				on, off := strings.Count(page, `<span class="badge on">Science, chat and API</span>`), strings.Count(page, `<span class="badge off">Science only</span>`)
				if (want && (on != 1 || off != 0)) || (!want && (on != 0 || off != 1)) {
					t.Errorf("%s: badges on %d, off %d, want serves chat %v", id, on, off, want)
				}
				if strings.Contains(page, "Science only on my pilots") || strings.Contains(page, "Also serve chat and API") || strings.Contains(page, "Science only on my nodes") {
					t.Errorf("%s: a second switch is on the page", id)
				}
			}
		}
	}
	// Opt-ins that count for pilots' chat headroom: the linked accounts that serve chat, and only those.
	if n := r.g.accounts.pilotChatOptIns("boinc", nil, true); n != 1 {
		t.Errorf("chat opt-ins: %d, want 1", n)
	}
}

// Choosing on the page: chat and API accepts the current terms (only from a form that showed them);
// science only withdraws them, and a node created afterwards keeps science only; a node created by an
// account that never chose accepts and chooses chat, under the line that says so.
func TestChooseServeOnThePage(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	if w := r.form("gh:1", "/account/operator", url.Values{"serve": {"chat"}, "version": {"2020-01-01"}}); w.Code != 400 {
		t.Fatalf("a form with other terms: HTTP %d", w.Code)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.Serve != "" || a.OperatorTerms != nil {
		t.Fatalf("a stale form changed the setting: %+v", a)
	}
	r.form("gh:1", "/account/operator", url.Values{"serve": {"chat"}, "version": {OperatorTermsVersion}})
	if a, _, _ := r.g.accounts.Get("gh:1"); !a.servesChat(OperatorTermsVersion) {
		t.Fatalf("chat chosen: %+v", a)
	}
	r.form("gh:1", "/account/operator", url.Values{"serve": {"science"}})
	a, _, _ := r.g.accounts.Get("gh:1")
	if a.Serve != ServeScience || a.OperatorTerms != nil || a.TermsWithdrawn == nil {
		t.Fatalf("science chosen: %+v", a)
	}
	if !strings.Contains(r.page("gh:1"), "Your machines serve science only, as you chose; a new node does too.") {
		t.Error("the node form does not keep science only")
	}
	if _, _, _, err := r.g.accounts.addNode("gh:1", "n", time.Now(), nil, true); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.Serve != ServeScience || a.OperatorTerms != nil {
		t.Errorf("a new node undid science only: %+v", a)
	}
	// Never chosen: creating a node under the line accepts and chooses chat.
	r.addAccount("gh:2", StatusActive)
	if !strings.Contains(r.page("gh:2"), "your machines serve science, chat and API") {
		t.Error("the node form does not say what creating a node chooses")
	}
	if _, _, recorded, err := r.g.accounts.addNode("gh:2", "n", time.Now(), nil, true); err != nil || !recorded {
		t.Fatal(recorded, err)
	}
	if a, _, _ := r.g.accounts.Get("gh:2"); a.Serve != ServeChat || !a.servesChat(OperatorTermsVersion) {
		t.Errorf("a first node did not choose chat: %+v", a)
	}
}

// Forms from a page opened before the merged settings (review, 2026-12-06): the per-key box, the old
// node preference and the old "Accept the operator terms" covered less than the settings now do, so they
// change nothing; the old "Science only on my nodes" still chooses science only.
func TestStaleFormsChangeNothing(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	r.g.accounts.EditForTest(func(f *AccountsFile) error {
		f.find("gh:1").Links = []AccountLink{{Connector: "boinc", User: "5", Linked: r.clock()}}
		return nil
	})
	m := hmac.New(sha256.New, []byte(r.g.acfg.SessionSecret))
	fmt.Fprintf(m, "create|%s|%d", "gh:1", 0)
	old := hex.EncodeToString(m.Sum(nil)[:12])
	if w := r.form("gh:1", "/account/keys", url.Values{"once": {old}}); w.Code != http.StatusSeeOther {
		t.Errorf("a key form with the per-key box: HTTP %d", w.Code)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); len(a.Keys) != 0 {
		t.Error("a key form from before keys followed the account made a key")
	}
	r.form("gh:1", "/account/nodes/pref", url.Values{"pref": {NodePrefAny}})
	if a, _, _ := r.g.accounts.Get("gh:1"); a.NodePref != NodePrefOwn {
		t.Errorf("the old node preference form set %q", a.NodePref)
	}
	r.form("gh:1", "/account/nodes/pref", url.Values{"form": {"where"}, "pref": {NodePrefAny}})
	if a, _, _ := r.g.accounts.Get("gh:1"); a.NodePref != NodePrefAny {
		t.Errorf("the form set %q", a.NodePref)
	}
	if w := r.form("gh:1", "/account/operator", url.Values{"action": {"accept"}, "version": {OperatorTermsVersion}}); w.Code != 400 ||
		!strings.Contains(w.Body.String(), "This page changed since you opened it") {
		t.Errorf("the old accept form: HTTP %d", w.Code)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.Serve != "" || a.OperatorTerms != nil {
		t.Errorf("the old accept form chose for the pilots too: %+v", a)
	}
	r.form("gh:1", "/account/operator", url.Values{"action": {"withdraw"}})
	if a, _, _ := r.g.accounts.Get("gh:1"); a.Serve != ServeScience {
		t.Errorf("the old science-only form: %q", a.Serve)
	}
}

// The API's science only withdraws the terms as the page does, so a gateway from before the merged
// settings, or a migration after its rewrite, reads science only too; the page's chat choice accepts anew.
func TestServeChoicesAgreeInTheFile(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	early := time.Now().Add(-time.Hour)
	r.g.accounts.EditForTest(func(f *AccountsFile) error {
		a := f.find("gh:1")
		a.Serve, a.OperatorTerms = ServeChat, &Acceptance{Version: OperatorTermsVersion, At: early, Via: "boinc"}
		return nil
	})
	if err := r.g.accounts.ChooseServe("gh:1", ServeChat, ViaAccountPage, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.OperatorTerms.Via != ViaAccountPage || !a.OperatorTerms.At.After(early) {
		t.Errorf("the page's choice kept the connector's record: %+v", a.OperatorTerms)
	}
	if err := r.g.accounts.SetServe("gh:1", ServeScience); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.OperatorTerms != nil || !a.optedOut() {
		t.Errorf("science only through the API kept the terms: %+v", a)
	}
}

// A linked BOINC card says what its pilots serve and offers to update the attach key (a new password or
// email at BOINC changes it) instead of "Claim it"; the Copy button names its own connector's command.
func TestLinkedCardUpdatesTheKey(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	pid, _ := r.create()
	r.bind(pid, "5")
	r.addAccount("gh:1", StatusActive)
	page := r.page("gh:1")
	if !strings.Contains(page, "Already have a BOINC account? Claim it") || !strings.Contains(page, `data-pilots-serve>science only<`) {
		t.Error("the card before linking")
	}
	// The pilots inherit the account's setting: linking says so where it happens (review, 2026-12-06).
	r.g.accounts.EditForTest(func(f *AccountsFile) error {
		a := f.find("gh:1")
		a.Serve, a.OperatorTerms = ServeChat, &Acceptance{Version: OperatorTermsVersion, At: r.clock(), Via: ViaNodeCreated}
		return nil
	})
	// This connector's pilots serve science only (pilots_chat_enabled off): the forms do not promise chat
	// (review of #221); with it on they follow the account's choice.
	if n := strings.Count(r.page("gh:1"), "Your BOINC tasks will serve science only for now, whatever you choose"); n != 2 {
		t.Errorf("pilots_chat_enabled off: the Run and Claim forms say what pilots will serve %d times, want 2", n)
	}
	on := newLinkRig(t, func(c *Config) { c.Connectors[0].PilotsChatEnabled = true })
	on.addAccount("gh:1", StatusActive)
	on.g.accounts.EditForTest(func(f *AccountsFile) error {
		a := f.find("gh:1")
		a.Serve, a.OperatorTerms = ServeChat, &Acceptance{Version: OperatorTermsVersion, At: on.clock(), Via: ViaNodeCreated}
		return nil
	})
	if n := strings.Count(on.page("gh:1"), "Your BOINC tasks will serve science, chat and API, as you chose"); n != 2 {
		t.Errorf("pilots_chat_enabled on: the Run and Claim forms say what pilots will serve %d times, want 2", n)
	}
	r.claim("gh:1", "5")
	r.yes(r.onlyPending()["id"].(string))
	page = r.page("gh:1")
	if strings.Contains(page, "Claim it") || !strings.Contains(page, "Changed your BOINC password or email? Update the key") ||
		!strings.Contains(page, `data-copy="attach-boinc:5"`) || !strings.Contains(page, `id="attach-boinc:5"`) {
		t.Error("the linked card")
	}
}

// accountNode is a connected node of account id serving "deep" with one slot, its rules as the sweep
// computes them. It returns the node as connected.
func (r *pilotRig) accountNode(id string) *nodeConn {
	r.t.Helper()
	token, nodeID, _, err := r.g.accounts.addNode(id, "", time.Now(), nil, false)
	if err != nil {
		r.t.Fatal(err)
	}
	n := &nodeConn{id: nodeID, token: token, operator: r.g.pseudonym(id), account: id, pending: map[string]*pendingReq{},
		closed: make(chan struct{}), models: []protocol.ModelInfo{{Name: "m", Roles: []string{"deep"}, Slots: 1}}}
	n.routing.rules = r.g.rulesFor(id, NodeToken{})
	r.g.addNodeForTest(n)
	return n
}

// chatAllowed reports whether a chat request of account from may go to n now.
func (r *pilotRig) chatAllowed(from string, n *nodeConn) bool {
	rt := r.g.routeFor("deep", map[string]any{}, KeyInfo{}, from, false)
	rt.class = ClassChat
	var ok bool
	r.g.editRoutingForTest(func(*routingView) { ok = rt.allows(n, time.Now()) })
	return ok
}

// "Only my nodes" saved while a request waits for its first node holds at its next pick (review of #217):
// the slot of a stranger's node that frees afterwards does not get it. The save sets it on the waiting
// request itself, under the routing lock, so no read made before the save can win. Saved the other way,
// the request may go to any node at once, and with "My nodes first" its own node first.
func TestWaitingRequestFollowsWhereRequestsRun(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, from, to string }{
		{"to only my nodes", NodePrefAny, NodePrefOnly},
		{"to anywhere", NodePrefOnly, NodePrefAny},
		{"to my nodes first", NodePrefOnly, NodePrefOwn},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newLinkRig(t, nil)
			r.addAccount("gh:1", StatusActive)
			r.addAccount("gh:2", StatusActive)
			r.g.accounts.EditForTest(func(f *AccountsFile) error {
				a := f.find("gh:2")
				a.Serve, a.OperatorTerms = ServeChat, &Acceptance{Version: OperatorTermsVersion, At: r.clock()}
				f.find("gh:1").NodePref = c.from
				return nil
			})
			stranger := r.accountNode("gh:2")
			nodes := []*nodeConn{stranger}
			var own *nodeConn
			if c.to == NodePrefOwn {
				own = r.accountNode("gh:1")
				nodes = []*nodeConn{own, stranger} // both free at once (below): only the preference picks its own
			}
			for _, n := range nodes {
				n.mu.Lock()
				n.inflight = 1 // busy
				n.mu.Unlock()
			}
			rt := r.g.routeFor("deep", map[string]any{}, KeyInfo{}, "gh:1", false)
			rt.class = ClassChat
			got := make(chan *nodeConn, 1)
			go func() {
				n, _, _ := r.g.pickWait(t.Context(), rt, time.Now().Add(testkit.D(2*time.Second)))
				got <- n
			}()
			testkit.Eventually(t, "the request to wait", func() bool { return r.g.queued.Load() == 1 })
			r.form("gh:1", "/account/nodes/pref", url.Values{"form": {"where"}, "pref": {c.to}})
			var only bool
			r.g.editRoutingForTest(func(*routingView) { only = rt.selfOnly() })
			if only != (c.to == NodePrefOnly) {
				t.Fatalf("the save did not reach the waiting request: only my nodes %v", only)
			}
			// Freed together under the routing lock, so no pick (the save woke the request already) sees
			// one free and the other busy: "My nodes first" must choose its own over a free stranger's.
			r.g.editRoutingForTest(func(*routingView) {
				for _, n := range nodes {
					n.mu.Lock()
					n.inflight = 0
					n.mu.Unlock()
				}
			})
			r.g.signal()
			p := <-got
			switch c.to {
			case NodePrefOnly:
				if p != nil {
					t.Fatal("a request waiting when the account chose only its own nodes went to a stranger's node")
				}
			case NodePrefAny:
				if p != stranger {
					t.Fatalf("got %v, want the stranger's node once any node may take it", p)
				}
			default:
				if p != own {
					t.Fatalf("got %v, want its own node first", p)
				}
			}
		})
	}
}

// The operations warning names science only as the reason a node serves no stranger's chat, not the
// operator terms its operator may well have accepted (review of #221).
func TestNoChatWhyScienceOnly(t *testing.T) {
	t.Parallel()
	n := &nodeConn{id: "n-1", routing: nodeRouting{rules: nodeRules{terms: true, science: true}}}
	if why := noChatWhy(&route{class: ClassChat}, n, time.Now(), OperatorTermsVersion); why != whyScience {
		t.Fatalf("why %q, want %q", why, whyScience)
	}
}

// Science only means science only with chat_rules_off too (review of #217): a standalone node of an
// account that has not chosen chat and API serves nobody's chat but its owner's, as its pilots do, and the
// page and the API say so; creating a node under the line that says so chooses chat, as with the rules on.
// The forms show no operator terms with the rules off, so choosing chat there records no acceptance: a
// later start with the rules on finds none.
func TestScienceOnlyWithChatRulesOff(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, func(c *Config) { c.ChatRulesOff = true })
	for _, id := range []string{"gh:1", "gh:2", "gh:3"} {
		r.addAccount(id, StatusActive)
	}
	r.g.accounts.EditForTest(func(f *AccountsFile) error {
		a := f.find("gh:2")
		a.Serve, a.OperatorTerms = ServeScience, &Acceptance{Version: OperatorTermsVersion, At: r.clock()}
		return nil
	})
	science := r.accountNode("gh:2")
	if r.chatAllowed("gh:1", science) {
		t.Error("a node of an account that chose science only got another account's chat")
	}
	never := r.accountNode("gh:3")
	if r.chatAllowed("gh:1", never) {
		t.Error("a node of an account that never chose got another account's chat")
	}
	if page := r.page("gh:3"); !strings.Contains(page, `<span class="badge off">Science only</span>`) ||
		!strings.Contains(page, `<input type="hidden" name="serve" value="chat"><p class="hint" id="terms-on-create">By creating this node your machines serve science, chat and API.</p>`) ||
		strings.Contains(page, `name="version"`) || strings.Contains(page, `name="terms"`) {
		t.Error("the page of an account that never chose, with the rules off")
	}
	a3, _, _ := r.g.accounts.Get("gh:3")
	if w := r.form("gh:3", "/account/nodes", url.Values{"once": {r.g.nodeFormToken("gh:3", a3.NodeSeq)}, "serve": {"chat"}}); w.Code != http.StatusOK {
		t.Fatalf("a node under the line: HTTP %d", w.Code)
	}
	if a, _, _ := r.g.accounts.Get("gh:3"); a.Serve != ServeChat || a.OperatorTerms != nil {
		t.Fatalf("a node under the line with the rules off: serve %q, terms %+v", a.Serve, a.OperatorTerms)
	}
	r.g.sweepNodes()
	if !r.chatAllowed("gh:1", never) {
		t.Error("chat chosen by creating a node: its other node still refuses chat")
	}
	if !r.chatAllowed("gh:2", science) {
		t.Error("its owner's own chat was refused")
	}
	if w := r.form("gh:2", "/account/operator", url.Values{"serve": {"chat"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("choosing chat with the rules off: HTTP %d", w.Code)
	}
	a, _, _ := r.g.accounts.Get("gh:2")
	if a.Serve != ServeChat || a.OperatorTerms == nil || a.OperatorTerms.Via == ViaAccountPage {
		t.Fatalf("chat chosen on a form without the terms: serve %q, terms %+v (want the earlier record untouched)", a.Serve, a.OperatorTerms)
	}
	r.g.sweepNodes()
	if !r.chatAllowed("gh:1", science) {
		t.Error("a node of an account that chose chat refused chat with the rules off")
	}
	r.form("gh:2", "/account/operator", url.Values{"serve": {"science"}})
	r.g.sweepNodes()
	if r.chatAllowed("gh:1", science) {
		t.Error("science only chosen again: the node still got another account's chat")
	}
	if !strings.Contains(r.page("gh:2"), `<span class="badge off">Science only</span>`) {
		t.Error("the page's badge after science only")
	}
	// Chat again after that withdrawal (review of #221): the withdrawal does not outlast the choice.
	r.form("gh:2", "/account/operator", url.Values{"serve": {"chat"}})
	r.g.sweepNodes()
	if !r.chatAllowed("gh:1", science) || !strings.Contains(r.page("gh:2"), `name="serve" value="chat" checked`) {
		t.Error("chat chosen after science only: the node or the page still says science only")
	}
	r.form("gh:3", "/account/operator", url.Values{"serve": {"chat"}})
	if a, _, _ := r.g.accounts.Get("gh:3"); a.Serve != ServeChat || a.OperatorTerms != nil {
		t.Errorf("chat chosen on a form without the terms recorded an acceptance: %+v", a.OperatorTerms)
	}
	if !strings.Contains(r.page("gh:3"), `<span class="badge on">Science, chat and API</span>`) {
		t.Error("the page's badge does not say what the nodes serve")
	}
}

// A model served only by nodes whose operators chose science only is refused for that reason, not for the
// operator terms they accepted (review of #217).
func TestScienceOnlyRefusalSaysSo(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	r.addAccount("gh:2", StatusActive)
	r.g.accounts.EditForTest(func(f *AccountsFile) error {
		a := f.find("gh:2")
		a.Serve, a.OperatorTerms = ServeScience, &Acceptance{Version: OperatorTermsVersion, At: r.clock()}
		return nil
	})
	r.accountNode("gh:2")
	rt := r.g.routeFor("deep", map[string]any{}, KeyInfo{}, "gh:1", false)
	rt.class = ClassChat
	w := httptest.NewRecorder()
	r.g.unavailable(w, rt, timedOut)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "serve science only: their operators have not chosen science, chat and API") ||
		strings.Contains(w.Body.String(), "accepted the operator terms") {
		t.Fatalf("HTTP %d %s", w.Code, w.Body)
	}
}

// A link that expires while its approval creates the node leaves the account as it was: the node is
// revoked, and neither the setting nor the operator terms are recorded (review of #217), so the account's
// other machines do not start serving chat on an approval that failed. A link that does not expire records
// both.
func TestExpiredLinkApprovalRecordsNothing(t *testing.T) {
	t.Parallel()
	var expire atomic.Bool
	r := newLinkRig(t, func(c *Config) {
		c.LinkNow = func() time.Time {
			if expire.Load() && calledFrom("(*nodeLinks).finish") {
				return time.Now().Add(time.Hour)
			}
			return time.Now()
		}
	})
	r.addAccount("gh:1", StatusActive)
	approve := func() *httptest.ResponseRecorder {
		_, code, err := r.g.links.start("198.51.100.7", LinkInfo{Name: "rig"})
		if err != nil {
			t.Fatal(err)
		}
		v, err := r.g.links.lookup("gh:1", "192.0.2.1", code)
		if err != nil {
			t.Fatal(err)
		}
		return r.form("gh:1", "/link", url.Values{"action": {"approve"}, "code": {code}, "link": {v.ID},
			"once": {r.g.linkFormToken("gh:1", v.ID)}, "terms": {OperatorTermsVersion}, "name": {"rig"}})
	}
	expire.Store(true)
	if w := approve(); w.Code != http.StatusBadRequest {
		t.Fatalf("an approval that outlived its link: HTTP %d", w.Code)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); len(a.Nodes) != 0 || a.Serve != "" || a.OperatorTerms != nil {
		t.Fatalf("the failed approval left: nodes %d, serve %q, terms %+v", len(a.Nodes), a.Serve, a.OperatorTerms)
	}
	expire.Store(false)
	if w := approve(); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "link-approved") {
		t.Fatalf("an approval: HTTP %d", w.Code)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); len(a.Nodes) != 1 || !a.servesChat(OperatorTermsVersion) || a.OperatorTerms.Via != ViaNodeLinked {
		t.Fatalf("after an approval: nodes %d, serve %q, terms %+v", len(a.Nodes), a.Serve, a.OperatorTerms)
	}
}

// calledFrom reports whether a function whose name ends in fn is on the caller's stack.
func calledFrom(fn string) bool {
	pc := make([]uintptr, 16)
	frames := runtime.CallersFrames(pc[:runtime.Callers(2, pc)])
	for {
		f, more := frames.Next()
		if strings.HasSuffix(f.Function, fn) {
			return true
		}
		if !more {
			return false
		}
	}
}

// A connector card says what its own pilots serve (review of #217): science only while that connector
// does not let pilots chat, whatever another connector does, and for a linked user it keeps on science
// (no_chat_users). The Copy target names connector and user unambiguously: connector ids hold no ':'.
func TestConnectorCardSaysWhatItsPilotsServe(t *testing.T) {
	t.Parallel()
	for _, chat := range []bool{false, true} {
		r := newLinkRig(t, func(c *Config) {
			c.Connectors[0].PilotsChatEnabled = chat
			c.Connectors[1].PilotsChatEnabled = true // no card: it must not speak for the card's connector
		})
		r.addAccount("gh:1", StatusActive)
		r.g.accounts.EditForTest(func(f *AccountsFile) error {
			a := f.find("gh:1")
			a.Serve, a.OperatorTerms = ServeChat, &Acceptance{Version: OperatorTermsVersion, At: r.clock()}
			a.Links = []AccountLink{{Connector: "boinc", User: "900", AttachKey: "900_k", Linked: r.clock()},
				{Connector: "boinc", User: "gpu-42", AttachKey: "k2", Linked: r.clock()}}
			return nil
		})
		page := r.page("gh:1")
		if want := map[bool]string{false: "science only", true: "science, chat and API"}[chat]; !strings.Contains(page, "data-pilots-serve>"+want+"<") {
			t.Errorf("pilots_chat_enabled %v: the card does not say %q", chat, want)
		}
		if strings.Contains(page, "data-pilots-science-only") == chat {
			t.Errorf("pilots_chat_enabled %v: the science-only note", chat)
		}
		if strings.Contains(page, "data-link-science-only") != chat || strings.Count(page, "data-link-science-only") > 1 {
			t.Errorf("pilots_chat_enabled %v: the no_chat_users user's note", chat)
		}
		if !strings.Contains(page, `id="attach-boinc:gpu-42"`) || !strings.Contains(page, `data-copy="attach-boinc:gpu-42"`) {
			t.Error("the Copy target")
		}
	}
}

// The hint under a card's pilots states its connector's own credit hold, not a fixed day.
func TestPilotCreditHintStatesTheConnectorsHold(t *testing.T) {
	t.Parallel()
	for minutes, want := range map[int]string{0: "24 hours", 360: "6 hours", 30: "30 minutes"} {
		r := newLinkRig(t, func(c *Config) { c.Connectors[0].CreditHoldMinutes = minutes })
		r.addAccount("gh:1", StatusActive)
		if err := r.g.accounts.Link("gh:1", "boinc", "5", r.clock()); err != nil {
			t.Fatal(err)
		}
		pid, _ := r.create()
		r.bind(pid, "5")
		if page := r.page("gh:1"); !strings.Contains(page, "Its credit is final "+want+" after that: BOINC grants it then") {
			t.Errorf("credit_hold_minutes %d: the hint does not say %q", minutes, want)
		}
	}
	for d, want := range map[time.Duration]string{time.Hour: "1 hour", 90 * time.Minute: "90 minutes", 48 * time.Hour: "48 hours"} {
		if got := holdWords(d); got != want {
			t.Errorf("holdWords(%s) = %q, want %q", d, got, want)
		}
	}
}

// Pilots of a connector without self-service (an operator linked the user; no card) still show on the
// account page, with their credit (review of #217).
func TestPilotsWithoutACardShow(t *testing.T) {
	t.Parallel()
	r := newPilotRig(t, nil) // its connectors have no accounts section: no card
	r.addAccount("gh:1", StatusActive)
	if err := r.g.accounts.Link("gh:1", "boinc", "5", r.clock()); err != nil {
		t.Fatal(err)
	}
	pid, _ := r.create()
	r.bind(pid, "5")
	page := r.page("gh:1")
	if !strings.Contains(page, `data-host="boinc:h5"`) || !strings.Contains(page, `data-pilot-id="`+pid+`"`) {
		t.Fatal("the operator-linked pilot is not on the account page")
	}
	if strings.Contains(page, `id="connector-boinc"`) {
		t.Error("a card for a connector without self-service")
	}
	// A waitlisted account may run such pilots too (runsPilots): its page lists them (review of #221).
	r.g.accounts.SetStatus("gh:1", StatusWaitlisted)
	if page := r.page("gh:1"); !strings.Contains(page, "You are on the waitlist") || !strings.Contains(page, `data-pilot-id="`+pid+`"`) {
		t.Error("the operator-linked pilot is not on the waitlisted account's page")
	}
}

// An agent request of an account key waiting under "Only my nodes" may reach other people's nodes once
// the account saves "Any node": the key's consent follows the setting as it is now (review of #221).
func TestWaitingAgentFollowsConsent(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	r.addAccount("gh:2", StatusActive)
	long := r.clock().Add(-365 * 24 * time.Hour)
	r.g.accounts.EditForTest(func(f *AccountsFile) error {
		a := f.find("gh:2")
		a.Serve, a.OperatorTerms, a.FirstNode = ServeChat, &Acceptance{Version: OperatorTermsVersion, At: r.clock()}, &long
		f.find("gh:1").NodePref = NodePrefOnly
		return nil
	})
	stranger := r.accountNode("gh:2")
	r.g.sweepNodes() // its probation from the account's first node, long past
	stranger.mu.Lock()
	stranger.inflight = 1
	stranger.mu.Unlock()
	rt := r.g.routeFor("deep", map[string]any{}, KeyInfo{}, "gh:1", false) // consent as at authentication: none
	rt.class, rt.tools, rt.consentPref = ClassAgent, true, true
	got := make(chan *nodeConn, 1)
	go func() {
		n, _, _ := r.g.pickWait(t.Context(), rt, time.Now().Add(testkit.D(2*time.Second)))
		got <- n
	}()
	testkit.Eventually(t, "the request to wait", func() bool { return r.g.queued.Load() == 1 })
	r.form("gh:1", "/account/nodes/pref", url.Values{"form": {"where"}, "pref": {NodePrefAny}})
	stranger.mu.Lock()
	stranger.inflight = 0
	stranger.mu.Unlock()
	r.g.signal()
	if p := <-got; p != stranger {
		t.Fatalf("got %v, want the stranger's node once the account allows other people's nodes", p)
	}
}

// A form from a page opened while chat_rules_off hid the terms, sent after a restart with the rules on,
// records no acceptance and chooses nothing (review of #221): its line names no terms version.
func TestRulesOffFormsAfterRulesOn(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	a, _, _ := r.g.accounts.Get("gh:1")
	if w := r.form("gh:1", "/account/nodes", url.Values{"once": {r.g.nodeFormToken("gh:1", a.NodeSeq)}, "serve": {"chat"}}); w.Code != http.StatusOK {
		t.Fatalf("a node from a rules-off form: HTTP %d", w.Code)
	}
	if w := r.form("gh:1", "/account/operator", url.Values{"serve": {"chat"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("a rules-off serve form: HTTP %d, want a refusal", w.Code)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.Serve == ServeChat || a.OperatorTerms != nil || len(a.Nodes) != 1 {
		t.Fatalf("rules-off forms with the rules on: serve %q, terms %+v, %d nodes", a.Serve, a.OperatorTerms, len(a.Nodes))
	}
}

// The account page has three tabs, rendered by the server: Contribute (the default, and what an unknown
// name shows), Use and Account. Each part is on one tab only; a form's answer comes back to the form's
// tab, also when it is refused; and an old link to a part that moved (/account#keys lands on Contribute)
// finds a note there that says where it went.
func TestAccountTabs(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	parts := map[string][]string{
		"":        {`id="nodes"`, `id="serve"`, `id="connector-boinc"`},
		"use":     {`<div class="card" id="use">`, `<div class="card" id="routing">`, `<div class="card" id="keys">`, `id="user-rule"`},
		"account": {`<div class="card" id="username-card">`, `<div class="card" id="contact">`, `id="sign-in"`, `action="/account/logout"`},
	}
	current := map[string]string{"": `aria-current="true">Contribute<`, "use": `aria-current="true">Use<`, "account": `aria-current="true">Account<`}
	for tab := range parts {
		page := r.tab("gh:1", tab)
		for other, ids := range parts {
			for _, id := range ids {
				if strings.Contains(page, id) != (other == tab) {
					t.Errorf("tab %q: has %s: %v", tab, id, other != tab)
				}
			}
		}
		if strings.Count(page, `aria-current="true"`) != 1 || !strings.Contains(page, current[tab]) {
			t.Errorf("tab %q does not mark itself, alone, as the one shown", tab)
		}
	}
	if page := r.tab("gh:1", "nonsense"); !strings.Contains(page, current[""]) || !strings.Contains(page, `id="nodes"`) {
		t.Error("an unknown tab does not show the default")
	}
	// The parts that moved off the default tab leave a note there, shown only as the target of an old link.
	page := r.page("gh:1")
	for id, href := range map[string]string{"use": "/account?tab=use#use", "keys": "/account?tab=use#keys", "routing": "/account?tab=use#routing",
		"username-card": "/account?tab=account#username-card", "contact": "/account?tab=account#contact"} {
		if !strings.Contains(page, `<p class="card moved" id="`+id+`" role="status">`) || !strings.Contains(page, `<a href="`+href+`">`) {
			t.Errorf("no note on the default tab for the old link #%s", id)
		}
	}
	if !strings.Contains(pageStyle, ".card.moved{display:none") || !strings.Contains(pageStyle, ".card.moved:target{display:block}") {
		t.Error("the notes for old links do not show only as a link's target")
	}
	// A form comes back to its tab.
	key, err := r.g.accounts.AddKey("gh:1", 3, r.clock(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		path string
		form url.Values
		want string
	}{
		{"/account/username", url.Values{"username": {"ada"}}, "/account?tab=account#username-card"},
		{"/account/nodes/pref", url.Values{"form": {"where"}, "pref": {NodePrefOnly}}, "/account?tab=use#routing"},
		{"/account/keys/revoke", url.Values{"prefix": {key[:11]}}, "/account?tab=use#keys"},
		{"/account/contact/off", nil, "/account?tab=account#contact"},
		{"/account/operator", url.Values{"serve": {"science"}}, "/account#serve"},
	} {
		if w := r.form("gh:1", f.path, f.form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "https://site.test"+f.want {
			t.Errorf("POST %s: HTTP %d to %q, want %q", f.path, w.Code, w.Header().Get("Location"), f.want)
		}
	}
	for path, tab := range map[string]string{"/account/username": "account", "/account/keys/revoke": "use", "/account/nodes/revoke": ""} {
		w := r.form("gh:1", path, url.Values{"username": {"see https://example.org"}, "prefix": {"none"}, "id": {"none"}})
		if body := w.Body.String(); w.Code != http.StatusBadRequest || !strings.Contains(body, current[tab]) || !strings.Contains(body, `class="card err"`) {
			t.Errorf("POST %s refused: HTTP %d, not on tab %q with the error", path, w.Code, tab)
		}
	}
	// The theme control and a dismissed notice return to the tab shown.
	if !strings.Contains(r.tab("gh:1", "use"), `name="back" value="/account?tab=use"`) || !strings.Contains(page, `name="back" value="/account"`) {
		t.Error("the theme control does not return to the tab shown")
	}
}

// The page lists the account's newest accountPilotsShown tasks only, but which computers it has, which of
// them work and whether a first task has run are read from all of its pilots: a computer still serving
// stays listed and counted, a computer without final credit stays listed, and the card stays one line,
// after more than that many newer tasks on another computer.
func TestComputersDoNotDependOnTheTaskHistory(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, func(c *Config) { c.Connectors[0].MintPerHour = 0 })
	r.addAccount("gh:1", StatusActive)
	r.claim("gh:1", "5")
	r.yes(r.onlyPending()["id"].(string))
	old, _ := r.create()
	r.bindOn(old, "5", "398")
	r.endPilotIdle(old) // ended, with no credit in the ledger
	serving, _ := r.create()
	r.bindOn(serving, "5", "412")
	if ok, err := r.g.sci.pilotConnected(serving, "", r.clock()); !ok || err != nil {
		t.Fatalf("connect: %v %v", ok, err)
	}
	for i := 0; i < accountPilotsShown+1; i++ {
		id, _ := r.create()
		r.bindOn(id, "5", "415")
		r.endPilotIdle(id)
	}
	page := r.page("gh:1")
	if strings.Contains(page, `data-pilot-id="`+serving+`"`) || strings.Contains(page, `data-pilot-id="`+old+`"`) {
		t.Fatal("the test's older tasks are still among the tasks listed")
	}
	for _, want := range []string{`data-host="boinc:412"`, `data-host="boinc:398"`, `data-host="boinc:415"`, `data-nodes-working="1/3"`,
		`<span class="badge online">working</span>`, "data-connector-set-up>BOINC is set up."} {
		if !strings.Contains(page, want) {
			t.Errorf("after %d newer tasks on another computer the page lacks %q", accountPilotsShown+1, want)
		}
	}
	if strings.Contains(page, "data-no-tasks") {
		t.Error("the card says no task has run")
	}
	if at := func(s string) int { return strings.Index(page, s) }; !(at(`data-host="boinc:415"`) < at(`data-host="boinc:412"`) &&
		at(`data-host="boinc:412"`) < at(`data-host="boinc:398"`)) {
		t.Error("the computers are not in the order of their newest task")
	}
}

// One table for every node: installer nodes and the BOINC computers the account's tasks ran on, a row
// each with its credit, and its tasks under Details. Once the account is linked and a first task has run,
// the BOINC card is one line, with the attach command behind "Add a computer"; before that it shows the
// steps. A summary line counts the nodes.
func TestNodesTableAndSetUpCard(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, func(c *Config) { c.Connectors[0].CreditHoldMinutes = 360 })
	r.addAccount("gh:1", StatusActive)
	r.claim("gh:1", "5")
	r.yes(r.onlyPending()["id"].(string))
	page := r.page("gh:1")
	if strings.Contains(page, "data-connector-set-up") || strings.Contains(page, "data-connector-manage") ||
		!strings.Contains(page, "data-attach-command>boinccmd") || !strings.Contains(page, "data-no-tasks") ||
		strings.Contains(page, "data-host=") || strings.Contains(page, `id="summary"`) {
		t.Error("linked, no task yet: the card is not the setup steps, or the page lists a computer")
	}
	if _, _, err := r.g.accounts.AddNode("gh:1", "basement", r.clock(), nil); err != nil {
		t.Fatal(err)
	}
	a, _ := r.create()
	r.bindOn(a, "5", "412")
	b, _ := r.create()
	r.bindOn(b, "5", "415")
	now := time.Now()
	r.g.credit.grantPilot("pc-000000000001", "boinc:412:gh:1", "gh:1", 1200, now, now, now, now)
	r.g.credit.grantPilot("pc-000000000002", "boinc:398:gh:1", "gh:1", 300, now, now, now.Add(-time.Hour), now) // no task lately
	page = r.page("gh:1")
	for _, want := range []string{`data-nodes-working="0/4"`, "0 of 4 nodes are working", `<dt>Credit in total</dt><dd>1,500</dd>`,
		`data-host="boinc:412"`, `data-host="boinc:415"`, `data-host="boinc:398"`, "BOINC, computer 412", "No task lately",
		`data-pilot-id="` + a + `"`, `data-pilot-id="` + b + `"`, "Its credit is final 6 hours after that",
		`data-connector-set-up>BOINC is set up. Linked to BOINC user <strong>5</strong> (claimed).`,
		`<details class="manage" data-connector-manage><summary>`, "<strong>1,500</strong> credit here"} {
		if !strings.Contains(page, want) {
			t.Errorf("two computers: page lacks %q", want)
		}
	}
	at := func(s string) int { return strings.Index(page, s) }
	if !(at(`id="summary"`) < at(`id="nodes"`) && at(`id="nodes"`) < at(`id="serve"`) && at(`id="serve"`) < at(`id="connector-boinc"`)) {
		t.Error("the nodes are not above the settings and the BOINC card")
	}
	if !(at("data-connector-manage") < at("data-attach-command") && at(`data-host="boinc:415"`) < at(`data-host="boinc:398"`) &&
		at(`data-host="boinc:412"`) < at(`data-host="boinc:398"`)) {
		t.Error("the attach command is not behind the card's disclosure, or a computer without a recent task is not last")
	}
	if n := strings.Count(page, `<tr class="node-main"`); n != 4 || strings.Count(page, "data-attach-command") != 1 {
		t.Errorf("%d rows of nodes, want 4 (one installer node, three computers)", n)
	}
	for _, old := range []string{"Your pilots", `id="pilots"`, `id="other-pilots"`, "<th>Pilot</th>"} {
		if strings.Contains(page, old) {
			t.Errorf("the page still has %q", old)
		}
	}
	// A refused form of the card shows its steps open again; the other tabs carry no attach command.
	if w := r.form("gh:1", "/account/connectors/boinc/claim", url.Values{"key": {"not a key"}}); !strings.Contains(w.Body.String(), "data-connector-manage open") {
		t.Error("a refused claim leaves the card's forms closed")
	}
	for _, tab := range []string{"use", "account"} {
		if p := r.tab("gh:1", tab); strings.Contains(p, weakKey("5")) || strings.Contains(p, "<script") {
			t.Errorf("tab %q carries the attach key or a script", tab)
		}
	}
	if p := r.tab("gh:1", "account"); !strings.Contains(p, `data-linked-user="5"`) || !strings.Contains(p, "<strong>GitHub</strong>") {
		t.Error("the Account tab does not list the sign-in and the linked BOINC user")
	}
}
