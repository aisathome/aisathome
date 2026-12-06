// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An accounts file from before the merged settings: every account starts at science only and is asked
// to choose, whatever it served before; its acceptance of the terms is kept. An account with a key that
// did not allow other people's nodes uses only its own nodes, and is told why. Written once, not again.
func TestMigrateSettings(t *testing.T) {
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
			if got.Serve != ServeScience || !got.ServeAsk || got.servesChat() || got.PilotChatOn {
				t.Errorf("serve %q, ask %v, serves chat %v, pilot_chat_on %v: want science only, asked", got.Serve, got.ServeAsk, got.servesChat(), got.PilotChatOn)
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
	if strings.Count(page, "We simplified this. Choose what your machines serve.") != 1 || strings.Count(page, `id="serve"`) != 1 ||
		strings.Index(page, `id="serve"`) > strings.Index(page, "you-title") {
		t.Error("the question is not once, with the setting, at the top")
	}
	if !strings.Contains(page, "Set to Only my nodes because one of your API keys didn't allow other people's nodes. Change it here.") {
		t.Error("no note on where requests run")
	}
	if !strings.Contains(page, "Your machines serve science only until you choose") {
		t.Error("the node form says the account chose")
	}
	if _, _, _, err := r.g.accounts.addNode("gh:1", "n", time.Now(), nil, true); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := r.g.accounts.Get("gh:1"); a.servesChat() || !a.ServeAsk {
		t.Errorf("a node made before the choice: %+v", a)
	}
	r.form("gh:1", "/account/operator", url.Values{"serve": {"chat"}, "version": {OperatorTermsVersion}})
	r.form("gh:2", "/account/operator", url.Values{"serve": {"science"}})
	for id, chat := range map[string]bool{"gh:1": true, "gh:2": false} {
		a, _, _ := r.g.accounts.Get(id)
		if a.ServeAsk || a.servesChat() != chat {
			t.Errorf("%s after choosing: ask %v, serves chat %v", id, a.ServeAsk, a.servesChat())
		}
		page := r.page(id)
		if strings.Contains(page, "We simplified this") || strings.Index(page, `id="serve"`) < strings.Index(page, "you-title") {
			t.Errorf("%s: still asked", id)
		}
	}
	r.form("gh:1", "/account/nodes/pref", url.Values{"form": {"where"}, "pref": {NodePrefOnly}})
	if strings.Contains(r.page("gh:1"), "Set to Only my nodes because") || !strings.Contains(r.page("gh:2"), "Set to Only my nodes because") {
		t.Error("the note did not end with a save of the setting, or ended without one")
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

// Forms from a page opened before the merged settings (review, 2026-12-06): the per-key box, the old
// node preference and the old "Accept the operator terms" covered less than the settings now do, so they
// change nothing; the old "Science only on my nodes" still chooses science only.
func TestStaleFormsChangeNothing(t *testing.T) {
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
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	early := time.Now().Add(-time.Hour)
	r.g.accounts.EditForTest(func(f *AccountsFile) error {
		a := f.find("gh:1")
		a.Serve, a.OperatorTerms = ServeChat, &Acceptance{Version: OperatorTermsVersion, At: early, Via: "boinc"}
		return nil
	})
	if err := r.g.accounts.ChooseServe("gh:1", ServeChat, ViaAccountPage, time.Now()); err != nil {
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
	if n := strings.Count(r.page("gh:1"), "Your pilots will serve science, chat and API, as you chose"); n != 2 {
		t.Errorf("the Run and Claim forms say what pilots will serve %d times, want 2", n)
	}
	r.claim("gh:1", "5")
	r.yes(r.onlyPending()["id"].(string))
	page = r.page("gh:1")
	if strings.Contains(page, "Claim it") || !strings.Contains(page, "Changed your BOINC password or email? Update the key") ||
		!strings.Contains(page, `data-copy="attach-boinc-5"`) || !strings.Contains(page, `id="attach-boinc-5"`) {
		t.Error("the linked card")
	}
}
