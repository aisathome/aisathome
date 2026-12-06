// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An accounts file from before the merged settings: each account's machines serve chat and API only if
// it allowed that for nodes and pilots alike, and its requests reach other people's nodes no more than
// before. The migration is written once and not done again.
func TestMigrateSettings(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	terms := &Acceptance{Version: OperatorTermsVersion, At: at, Via: ViaNodeCreated}
	old := &Acceptance{Version: "2026-01-01", At: at}
	link := []AccountLink{{Connector: "boinc", User: "5", Linked: at}}
	for _, c := range []struct {
		name      string
		a         Account
		wantServe string
		wantPref  string
	}{
		{"nodes, terms accepted, no BOINC", Account{OperatorTerms: terms}, ServeChat, NodePrefOwn},
		{"older terms, no BOINC: chat once accepted again", Account{OperatorTerms: old}, ServeChat, NodePrefOwn},
		{"science only on my nodes", Account{TermsWithdrawn: &at}, ServeScience, NodePrefOwn},
		{"terms and BOINC, pilots science only (the contradiction)", Account{OperatorTerms: terms, Links: link}, ServeScience, NodePrefOwn},
		{"terms and BOINC, chat on pilots", Account{OperatorTerms: terms, Links: link, PilotChatOn: true}, ServeChat, NodePrefOwn},
		{"chat on pilots, no terms", Account{Links: link, PilotChatOn: true}, ServeScience, NodePrefOwn},
		{"withdrawn, chat on pilots", Account{TermsWithdrawn: &at, Links: link, PilotChatOn: true}, ServeScience, NodePrefOwn},
		{"nothing chosen", Account{}, "", NodePrefOwn},
		{"BOINC only, nothing chosen", Account{Links: link}, ServeScience, NodePrefOwn},
		{"own only stays", Account{NodePref: NodePrefOnly, Keys: []AccountKey{{Hash: "h1", Agents: true}}}, "", NodePrefOnly},
		{"any node, keys allow tools", Account{NodePref: NodePrefAny, Keys: []AccountKey{{Hash: "h1", Agents: true}}}, "", NodePrefAny},
		{"a key without consent: only my nodes", Account{NodePref: NodePrefAny, Keys: []AccountKey{{Hash: "h1", Agents: true}, {Hash: "h2"}}}, "", NodePrefOnly},
		{"own first, a key without consent", Account{Keys: []AccountKey{{Hash: "h1"}}}, "", NodePrefOnly},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "accounts.json")
			a := c.a
			a.ID, a.Status, a.Created = "gh:1", StatusActive, at
			raw, _ := json.Marshal(map[string]any{"settings": AccountSettings{MaxActive: 10}, "accounts": []Account{a}})
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := OpenAccountStore(path)
			if err != nil {
				t.Fatal(err)
			}
			got, _, _ := s.Get("gh:1")
			if got.Serve != c.wantServe || got.NodePref != c.wantPref || got.PilotChatOn {
				t.Fatalf("serve %q, node pref %q, pilot_chat_on %v; want %q, %q", got.Serve, got.NodePref, got.PilotChatOn, c.wantServe, c.wantPref)
			}
			if got.OperatorTerms != nil != (c.a.OperatorTerms != nil) {
				t.Error("the migration changed the acceptance record")
			}
			written, _ := os.ReadFile(path)
			if !strings.Contains(string(written), `"schema": 1`) || strings.Contains(string(written), "pilot_chat_on") {
				t.Errorf("file after the migration:\n%s", written)
			}
			// Done once: a choice made afterwards is not migrated again.
			if err := s.SetServe("gh:1", ServeChat); err != nil {
				t.Fatal(err)
			}
			s2, err := OpenAccountStore(path)
			if err != nil {
				t.Fatal(err)
			}
			if got, _, _ := s2.Get("gh:1"); got.Serve != ServeChat || got.NodePref != c.wantPref {
				t.Errorf("migrated again: %q %q", got.Serve, got.NodePref)
			}
		})
	}
}

// A key follows its account: requests with tools may reach other people's nodes unless the account uses
// only its own nodes. New keys say so to an older gateway too (Agents).
func TestKeysFollowTheAccount(t *testing.T) {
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
				if a.servesChat() != want {
					t.Fatalf("%s: servesChat %v, want %v", id, a.servesChat(), want)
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
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	if w := r.form("gh:1", "/account/operator", url.Values{"serve": {"chat"}, "version": {"2020-01-01"}}); w.Code != 400 {
		t.Fatalf("a form with other terms: HTTP %d", w.Code)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.Serve != "" || a.OperatorTerms != nil {
		t.Fatalf("a stale form changed the setting: %+v", a)
	}
	r.form("gh:1", "/account/operator", url.Values{"serve": {"chat"}, "version": {OperatorTermsVersion}})
	if a, _, _ := r.g.accounts.Get("gh:1"); !a.servesChat() {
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
	if a, _, _ := r.g.accounts.Get("gh:2"); a.Serve != ServeChat || !a.servesChat() {
		t.Errorf("a first node did not choose chat: %+v", a)
	}
}
