// The account's two settings: what its machines serve, its nodes and its connector
// pilots alike (Account.Serve), and where its own requests run (Account.NodePref), which its API keys
// follow. They replace four switches that answered the same two questions and could contradict each other
// on one page: the operator terms card and the pilots' own "also serve chat and API" for the first, the
// account's node preference and a per-key "run requests through nodes operated by other people" for the
// second.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"errors"
	"fmt"
	"time"
)

// What an account's machines serve (Account.Serve).
const (
	ServeScience = "science"
	ServeChat    = "chat" // science, chat and API
)

// accountsSchema is the accounts file's current Schema: 2 from the merged settings. 1 was an earlier
// form of the same migration, which never shipped; a file it wrote is migrated again (the reset below
// is the same for it).
const accountsSchema = 2

// migrate brings a file from before accountsSchema up to it, once.
//
// What its machines serve (Serve): every account starts at science only and the page asks it to choose
// (ServeAsk), whatever its nodes, pilots or terms did before. The acceptance of the operator terms is
// kept, so choosing chat and API later needs no other step.
//
// Where its requests run (NodePref): "only my nodes" stays; an account with an API key whose box
// "Run requests through nodes operated by other people" was unticked gets "only my nodes", since the box's
// words said so and a key now follows the account for everything, and the page says why (PrefFromKeys).
// Any other account keeps its preference.
func (f *AccountsFile) migrate() {
	if f.Schema >= accountsSchema {
		return
	}
	for _, a := range f.Accounts {
		a.Serve, a.ServeAsk, a.PilotChatOn = ServeScience, true, false
		for _, k := range a.Keys {
			if !k.Agents && a.NodePref != NodePrefOnly {
				a.NodePref, a.PrefFromKeys = NodePrefOnly, true
			}
		}
	}
	f.Schema = accountsSchema
}

// servesChat is the one rule for what account a's machines serve under the chat rules (chatrules.go):
// people's requests (chat, agents, API) as well as science only if it chose ServeChat and has accepted the
// current operator terms. Its nodes (nodeRules.terms), its pilots (the same, and pilotScienceOnly), the
// node rows and the account page all read it here. version is the operator terms version in force
// (AccountStore.terms, Config.termsVersion).
func (a *Account) servesChat(version string) bool {
	return a.Serve == ServeChat && termsCurrent(a.OperatorTerms, version)
}

// scienceChosen reports whether a chose science only (or kept it from migrate).
func (a *Account) scienceChosen() bool { return a.Serve == ServeScience }

// scienceOnly reports whether a's machines are on science by its choice: it chose science only, or, never
// having chosen either way, it withdrew the operator terms (optedOut, from before the merged setting). A
// withdrawal does not undo a later choice of chat (made where no terms are shown or recorded: the API,
// or the page with chat_rules_off): that choice then waits for the terms, not for another choice.
func (a *Account) scienceOnly() bool {
	return a.scienceChosen() || (a.Serve == "" && a.optedOut())
}

// serveRules is what routing needs of account id for its nodes (nodeRules): whether its machines serve
// people's requests under the chat rules (servesChat), and whether it has not chosen science, chat and
// API, which keeps its machines on science whatever the rules (an unknown account: science only), as its
// pilots (pilotAccountState) and the page say. With chat_rules_off, creating or linking a node chooses
// chat under the line that says so (chooseOnNodeCreate), as with the rules on.
func (s *AccountStore) serveRules(id string) (terms, science bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.f.find(id)
	if a == nil {
		return false, true
	}
	return a.servesChat(s.terms), a.Serve != ServeChat
}

var errServe = errors.New("serve: science or chat")

// SetServe sets what account id's machines serve: ServeChat serves people's requests only once the
// current terms are accepted (servesChat), which only the page records; ServeScience withdraws them, as
// on the page, so the file says the same to an older gateway and to migrate. The account page uses
// ChooseServe; this is for the API and the CLI.
func (s *AccountStore) SetServe(id, serve string) error {
	if serve != ServeScience && serve != ServeChat {
		return errServe
	}
	return s.update(func(f *AccountsFile) error {
		a := f.find(id)
		if a == nil || !runsPilots(a.Status) {
			return fmt.Errorf("no active, waitlisted or unclaimed account %s", id)
		}
		a.Serve, a.ServeAsk = serve, false
		if serve == ServeScience {
			a.withdrawTerms(time.Now())
		}
		return nil
	})
}

// ChooseServe is the account page's choice, in one write: ServeChat with accept (the form showed the
// current operator terms and the line that choosing accepts them) accepts them anew, so no older record (a
// connector's, stamped earlier) stands in for this choice; without accept (chat_rules_off: the form shows
// no terms) it records no acceptance, so a later start with the rules on finds none it did not see.
// ServeScience withdraws them, as "Science only on my nodes" did (an older gateway reading the file then
// serves science only too).
func (s *AccountStore) ChooseServe(id, serve, via string, accept bool, now time.Time) error {
	if serve != ServeScience && serve != ServeChat {
		return errServe
	}
	return s.update(func(f *AccountsFile) error {
		a := f.find(id)
		if a == nil {
			return errNoOperator
		}
		if serve == ServeChat {
			if a.Status != StatusActive {
				return errNoOperator
			}
			a.Serve, a.ServeAsk = serve, false
			if accept {
				a.OperatorTerms = &Acceptance{Version: s.terms, At: now.UTC(), Via: via}
			}
			return nil
		}
		a.Serve, a.ServeAsk = serve, false
		a.withdrawTerms(now)
		return nil
	})
}
