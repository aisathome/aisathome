// The account's two settings (owner, 2026-12-06): what its machines serve, its nodes and its connector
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

// accountsSchema is the accounts file's current Schema: 1 from the merged settings (2026-12-06).
const accountsSchema = 1

// migrate brings a file from before accountsSchema up to it. Each setting takes the safe value: an
// account's machines serve chat and API only if it allowed that for every kind of machine it could have
// had, and its requests reach other people's nodes no more than before.
//
// What its machines serve (Serve):
//   - it had switched its nodes to science only (a withdrawal of the operator terms, none since): science;
//   - it had accepted the operator terms (any version: a node with an older one already served science
//     only until accepted again) and, if it had a connector's user (so pilots), had also turned on chat and
//     API on its pilots: chat;
//   - it had a connector's user, but not both of those: science (its pilots served science only, or its
//     nodes did);
//   - else (no choice yet, no connector's user): not chosen, as before. Its next node accepts the terms
//     and serves chat under the line that says so, as before.
//
// Where its requests run (NodePref): "only my nodes" stays; an account with an API key whose box
// "Run requests through nodes operated by other people" was unticked gets "only my nodes", since the
// box's words said so (it kept only requests with tools off other people's nodes, and a key now follows
// the account for everything); any other account keeps its preference.
func (f *AccountsFile) migrate() {
	if f.Schema >= accountsSchema {
		return
	}
	for _, a := range f.Accounts {
		if a.Serve == "" {
			switch {
			case a.optedOut():
				a.Serve = ServeScience
			case a.OperatorTerms != nil && (a.PilotChatOn || len(a.Links) == 0):
				a.Serve = ServeChat
			case len(a.Links) > 0:
				a.Serve = ServeScience
			}
		}
		a.PilotChatOn = false
		for _, k := range a.Keys {
			if !k.Agents {
				a.NodePref = NodePrefOnly
			}
		}
	}
	f.Schema = accountsSchema
}

// servesChat is the one rule for what account a's machines serve under the chat rules (chatrules.go):
// people's requests (chat, agents, API) as well as science only if it chose ServeChat and has accepted the
// current operator terms. Its nodes (nodeRules.terms), its pilots (the same, and pilotScienceOnly), the
// node rows and the account page all read it here.
func (a *Account) servesChat() bool { return a.Serve == ServeChat && termsCurrent(a.OperatorTerms) }

// scienceChosen reports whether a chose science only (or kept it from migrate).
func (a *Account) scienceChosen() bool { return a.Serve == ServeScience }

// servesChat reports Account.servesChat for account id.
func (s *AccountStore) servesChat(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.f.find(id)
	return a != nil && a.servesChat()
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
		a.Serve = serve
		if serve == ServeScience {
			a.withdrawTerms(time.Now())
		}
		return nil
	})
}

// ChooseServe is the account page's choice, in one write: ServeChat accepts the current operator terms
// (version, which the form showed) anew, so no older record (a connector's, stamped earlier) stands in for
// this choice; ServeScience withdraws them, as
// "Science only on my nodes" did (an older gateway reading the file then serves science only too).
func (s *AccountStore) ChooseServe(id, serve, via string, now time.Time) error {
	if serve != ServeScience && serve != ServeChat {
		return errServe
	}
	return s.update(func(f *AccountsFile) error {
		a := f.find(id)
		if a == nil {
			return errNoOperator
		}
		a.Serve = serve
		if serve == ServeChat {
			if a.Status != StatusActive {
				return errNoOperator
			}
			a.OperatorTerms = &Acceptance{Version: OperatorTermsVersion, At: now.UTC(), Via: via}
			return nil
		}
		a.withdrawTerms(now)
		return nil
	})
}
