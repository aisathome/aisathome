// Accounts: self-service sign-in with GitHub, Google or email, API keys and a waitlist.
// The gateway stores only the provider's user id: GitHub's numeric
// id ("gh:<id>") or Google's account identifier ("google:<sub>"). Email accounts get a random
// id ("em:<hex>") and keep only a keyed hash of the address (email.go). No name, no password,
// no token, and no address unless the user opts in to notices (contact.go). Accounts beyond
// the operator's limit wait in a first-come waitlist and are let in automatically when room
// appears.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AccountsConfig enables accounts. Everything about who may use the network lives in the
// accounts file, which the operator changes with `aisathome-gateway accounts ...` while the
// gateway runs.
type AccountsConfig struct {
	File               string       `json:"file"`                       // accounts and key hashes (writable volume)
	PublicURL          string       `json:"public_url"`                 // e.g. https://aisathome.org
	CookieDomain       string       `json:"cookie_domain"`              // e.g. aisathome.org, so the chat sees the session
	SessionSecret      string       `json:"session_secret"`             // at least 32 characters; signs session cookies
	GitHubClientID     string       `json:"github_client_id,omitempty"` // GitHub sign-in: both or neither
	GitHubClientSecret string       `json:"github_client_secret,omitempty"`
	GoogleClientID     string       `json:"google_client_id,omitempty"` // Google sign-in: both or neither
	GoogleClientSecret string       `json:"google_client_secret,omitempty"`
	Email              *EmailConfig `json:"email,omitempty"`     // email sign-in (one-time code and link)
	ChatURL            string       `json:"chat_url,omitempty"`  // where "next=chat" leads after sign-in
	Limits             UserLimits   `json:"limits"`              // per account: rpm, concurrent, tokens_per_day
	LegacyMinTrust     string       `json:"min_trust,omitempty"` // removed (removed.go): accepted and ignored
	MaxKeys            int          `json:"max_keys,omitempty"`  // API keys per account; default 3
	Admins             []string     `json:"admins,omitempty"`    // account ids ("gh:123", "google:<sub>", "em:<hex>") that are chat admins
	// NodeProbation is how long after an account's first node token its nodes serve chats
	// but no agents (requests with tools). A Go duration; default "0" (none: since
	// 2026-10-12 all nodes serve all requests from the start).
	NodeProbation string `json:"node_probation,omitempty"`
	probation     time.Duration

	// GitHub and Google endpoints; tests point them at fakes.
	GitHubAuthURL   string `json:"-"`
	GitHubTokenURL  string `json:"-"`
	GitHubUserURL   string `json:"-"`
	GitHubEmailsURL string `json:"-"` // the user's addresses; asked only with the user's consent (contact.go)
	GoogleAuthURL   string `json:"-"`
	GoogleTokenURL  string `json:"-"`
	GoogleCertsURL  string `json:"-"` // Google's signing keys (JWKS)
	GoogleIssuerURL string `json:"-"` // the "iss" ID tokens must carry
}

// githubOn and googleOn report whether a sign-in provider is configured.
func (c *AccountsConfig) githubOn() bool { return c.GitHubClientID != "" && c.GitHubClientSecret != "" }
func (c *AccountsConfig) googleOn() bool { return c.GoogleClientID != "" && c.GoogleClientSecret != "" }

func (c *AccountsConfig) defaults() error {
	if c.File == "" || c.PublicURL == "" {
		return errors.New("accounts: file and public_url are required")
	}
	// Half a provider is a typo, not a choice: say so instead of hiding its button.
	if (c.GitHubClientID == "") != (c.GitHubClientSecret == "") {
		return errors.New("accounts: set both github_client_id and github_client_secret, or neither")
	}
	if (c.GoogleClientID == "") != (c.GoogleClientSecret == "") {
		return errors.New("accounts: set both google_client_id and google_client_secret, or neither")
	}
	if c.Email != nil {
		if err := c.Email.check(); err != nil {
			return err
		}
	}
	if !c.githubOn() && !c.googleOn() && c.Email == nil {
		return errors.New("accounts: configure GitHub, Google or email sign-in")
	}
	if len(c.SessionSecret) < 32 {
		return errors.New("accounts: session_secret must be at least 32 characters")
	}
	c.PublicURL = strings.TrimRight(c.PublicURL, "/")
	if c.MaxKeys == 0 {
		c.MaxKeys = 3
	}
	if c.NodeProbation == "" {
		c.NodeProbation = "0"
	}
	p, err := time.ParseDuration(c.NodeProbation)
	if err != nil || p < 0 {
		return errors.New("accounts: node_probation must be a duration such as 168h")
	}
	c.probation = p
	if c.GitHubAuthURL == "" {
		c.GitHubAuthURL = "https://github.com/login/oauth/authorize"
	}
	if c.GitHubTokenURL == "" {
		c.GitHubTokenURL = "https://github.com/login/oauth/access_token"
	}
	if c.GitHubUserURL == "" {
		c.GitHubUserURL = "https://api.github.com/user"
	}
	if c.GitHubEmailsURL == "" {
		c.GitHubEmailsURL = "https://api.github.com/user/emails"
	}
	if c.GoogleAuthURL == "" {
		c.GoogleAuthURL = "https://accounts.google.com/o/oauth2/v2/auth"
	}
	if c.GoogleTokenURL == "" {
		c.GoogleTokenURL = "https://oauth2.googleapis.com/token"
	}
	if c.GoogleCertsURL == "" {
		c.GoogleCertsURL = "https://www.googleapis.com/oauth2/v3/certs"
	}
	if c.GoogleIssuerURL == "" {
		c.GoogleIssuerURL = "https://accounts.google.com"
	}
	return nil
}

// Account states.
const (
	StatusActive     = "active"
	StatusWaitlisted = "waitlisted"
	StatusBanned     = "banned"
	// StatusUnclaimed: an account a connector's pilot created for one of its users who has no
	// account here yet (connector.go). It has no sign-in, keys or node tokens and does not count
	// against max_active; its pilots serve under it, and its user claims it later. A node without an
	// account (anon.go) is one too, with id "ax:<hex>" and its one node token.
	StatusUnclaimed = "unclaimed"
)

// DefaultMaxActive is the limit a new accounts file starts with.
const DefaultMaxActive = 100

// AccountSettings are the operator's switches, kept in the accounts file.
type AccountSettings struct {
	MaxActive int  `json:"max_active"`       // active accounts at most; the rest wait
	Closed    bool `json:"closed,omitempty"` // no new accounts at all ("raid mode")
	// Self-registered nodes (nodes.go).
	MaxNodes           int    `json:"max_nodes,omitempty"`             // node tokens over all accounts; 0 = DefaultMaxNodes
	MaxNodesPerAccount int    `json:"max_nodes_per_account,omitempty"` // node tokens per account; 0 = DefaultMaxNodesPerAccount
	NodesClosed        bool   `json:"nodes_closed,omitempty"`          // no new node tokens (existing ones keep working)
	Routing            string `json:"routing,omitempty"`               // RoutingOwnOnly: every request only to the requester's own nodes; "" or "any" = normal
	// Nodes without an account (anon.go): their pool, apart from max_nodes (0 = DefaultMaxAnonNodes), and
	// the switch that stops new ones (nodes_closed stops them too).
	MaxAnonNodes int  `json:"max_anon_nodes,omitempty"`
	AnonClosed   bool `json:"anon_closed,omitempty"`
	// Notice is the operator's banner on the account pages and in the chat (contact.go).
	Notice *Notice `json:"notice,omitempty"`
}

// Account is one user.
type Account struct {
	ID        string       `json:"id"` // "gh:<numeric GitHub id>", "google:<sub>" or "em:<random hex>"
	Status    string       `json:"status"`
	Created   time.Time    `json:"created"`
	Activated *time.Time   `json:"activated,omitempty"`
	Held      bool         `json:"held,omitempty"`    // put back on the waitlist by the operator; not let in automatically
	KeySeq    int          `json:"key_seq,omitempty"` // counts created keys; the "create a key" form is tied to it
	Keys      []AccountKey `json:"keys,omitempty"`
	EmailMACs []EmailMAC   `json:"email_macs,omitempty"` // email accounts: the address as a keyed hash
	// Nodes the account registered itself (nodes.go). FirstNode is when it created its first
	// node token; probation counts from there and is not reset by revoking and recreating.
	NodeSeq   int           `json:"node_seq,omitempty"` // counts created node tokens; the form is tied to it
	Nodes     []AccountNode `json:"nodes,omitempty"`
	FirstNode *time.Time    `json:"first_node,omitempty"`
	// NodePref is where the account's own requests run (the account page's "Where your requests run"):
	// NodePrefOwn (default: my nodes first), NodePrefOnly or NodePrefAny. Its keys follow it, also for
	// requests with tools (keyAccount).
	NodePref string `json:"node_pref,omitempty"`
	// Username is public: setting one is the consent to appear in the leaderboard, the
	// BOINC-format statistics and tasks' served_by (username.go). Empty = anonymous, in totals only.
	Username string `json:"username,omitempty"`
	// The address the user asked us to write to about important changes and outages, when
	// (contact.go). Only with the user's consent; deleted when they turn it off. Never shown
	// publicly, logged, or sent to nodes.
	ContactEmail     string     `json:"contact_email,omitempty"`
	ContactConsentAt *time.Time `json:"contact_consent_at,omitempty"`
	ContactSource    string     `json:"contact_source,omitempty"` // ContactGoogle, ContactGitHub or ContactEmail
	// Links are the connectors' users this account is (connector.go): a BOINC user id, never an
	// address. At most one account holds a given connector and user.
	Links []AccountLink `json:"links,omitempty"`
	// Serve is what the account's machines serve, its nodes and its connector pilots alike (the account
	// page's "What your machines serve", chatrules.go): ServeChat (science, chat and API, once the current
	// operator terms are accepted), ServeScience, or "" (not chosen yet: science only; creating or linking a
	// node under the line that says so chooses ServeChat). servesChat is the one rule that reads it.
	Serve string `json:"serve,omitempty"`
	// ServeAsk: migrate reset Serve to science only (accountsSchema 2); the account page asks until the
	// account chooses (ChooseServe or SetServe clear it).
	ServeAsk bool `json:"serve_ask,omitempty"`
	// PrefFromKeys: migrate set NodePref to only my nodes because a key had not allowed other people's
	// nodes; the page says so until the account saves "Where your requests run" (SetNodePref clears it).
	PrefFromKeys bool `json:"pref_from_keys,omitempty"`
	// PilotChatOn is the pilots' own switch before Serve replaced it (accountsSchema 2): read once by
	// migrate, then dropped.
	PilotChatOn bool `json:"pilot_chat_on,omitempty"`
	// The chat rules (chatrules.go). OperatorTerms: the account accepted the operator terms (its nodes
	// and pilots may serve people's requests); TermsWithdrawn: when it last withdrew them (a connector's
	// record of an acceptance from before then does not bring it back).
	OperatorTerms  *Acceptance `json:"operator_terms,omitempty"`
	TermsWithdrawn *time.Time  `json:"terms_withdrawn,omitempty"`
	// Ban is a ban the operator gave with the rule broken (BanAccount, bannotice.go): when, which rule,
	// and the one email each of its connector users may get. Nil for a ban without a rule; gone once the
	// account is let in again.
	Ban *AccountBan `json:"ban,omitempty"`
}

// AccountLink says that an account is user User of connector Connector.
type AccountLink struct {
	Connector string    `json:"connector"`
	User      string    `json:"user"`
	Linked    time.Time `json:"linked"`
	// AttachKey is the connector's attach-only key for that user (BOINC's weak account key: it can
	// attach machines to the user and nothing else), kept so that the account page can show the
	// attach steps at any time. "" for a link the operator made.
	AttachKey string `json:"attach_key,omitempty"`
	// Via says how the link came: LinkCreated (the connector made the user from the account page),
	// LinkClaimed (the person proved it with the attach key), or "" (the operator).
	Via string `json:"via,omitempty"`
	// OwnEmail: the connector's user has the person's own address (chosen at creation or later),
	// not the pseudonymous one. Which address is never stored here.
	OwnEmail bool `json:"own_email,omitempty"`
	// CreateRequest: the create_link request that made the user (LinkCreated); OwnPassword: the person
	// chose its password then. A user made without one has a password the connector derived from that
	// request's id, which "Show my BOINC password" asks for (connector_requests.go).
	CreateRequest string `json:"create_request,omitempty"`
	OwnPassword   bool   `json:"own_password,omitempty"`
}

// How a link came (AccountLink.Via).
const (
	LinkCreated = "created"
	LinkClaimed = "claimed"
)

// EmailMAC is an email address as HMAC-SHA256 (hex) under the email key with KeyID.
type EmailMAC struct {
	KeyID string `json:"key_id"`
	MAC   string `json:"mac"`
}

// AccountKey is an API key of an account; only its hash is stored.
type AccountKey struct {
	Hash    string    `json:"sha256"`
	Prefix  string    `json:"prefix"`
	Created time.Time `json:"created"`
	// Agents: before accountsSchema 2, the key's own consent to volunteer nodes for requests with tools
	// (migrate maps a key without it to NodePrefOnly). Keys follow the account's NodePref now; new keys
	// still say true, so that an older gateway reading the file treats them as the account allows.
	Agents bool `json:"agents,omitempty"`
}

// AccountsFile is the accounts file's format.
type AccountsFile struct {
	// Schema is the version of the accounts' settings the file holds (accountsSchema); an older file is
	// migrated when read (migrate).
	Schema    int             `json:"schema,omitempty"`
	Settings  AccountSettings `json:"settings"`
	Accounts  []*Account      `json:"accounts"`
	NodeHolds []NodeHold      `json:"node_holds,omitempty"` // nodes stopped by a guard, until the operator clears them
	HostHolds []HostHold      `json:"host_holds,omitempty"` // connector hosts and users of held pilots (hostholds.go)
	Funnel    *Funnel         `json:"funnel,omitempty"`     // daily counts for the ops page's funnel card (funnel.go)

	// byID is the accounts by id, for the store's own copy of the file (apply), which nothing changes
	// in place. Nil for a file being changed (update): accounts come and go there, and find scans.
	byID map[string]*Account
	// newer says why the file is from a newer release than this binary, or "" (readAccounts). Such a
	// file is read and never written.
	newer string
}

// ErrAccountsNewer: a change to an accounts file from a newer release was refused. Writing the file
// back would drop what that release keeps in it and this binary does not know (a consent, a setting).
var ErrAccountsNewer = errors.New("the accounts file is from a newer release and was not changed")

// promote lets waiting accounts in, oldest first, while there is room.
func (f *AccountsFile) promote(now time.Time) {
	active := 0
	var waiting []*Account
	for _, a := range f.Accounts {
		switch a.Status {
		case StatusActive:
			active++
		case StatusWaitlisted:
			if !a.Held {
				waiting = append(waiting, a)
			}
		}
	}
	sort.SliceStable(waiting, func(i, j int) bool { return waiting[i].Created.Before(waiting[j].Created) })
	for _, a := range waiting {
		if active >= f.Settings.MaxActive {
			return
		}
		t := now
		a.Status, a.Activated = StatusActive, &t
		active++
	}
}

// Find returns the account with id, or nil.
func (f *AccountsFile) Find(id string) *Account { return f.find(id) }

// find returns the account with id, or nil.
func (f *AccountsFile) find(id string) *Account {
	if f.byID != nil {
		return f.byID[id]
	}
	for _, a := range f.Accounts {
		if a.ID == id {
			return a
		}
	}
	return nil
}

// position is a waiting account's place in the queue (1 = next), or 0.
// Held accounts (put back by the operator) have no place and are not counted, because
// promote skips them too: a place must match the order accounts are let in.
func (f *AccountsFile) position(id string) int {
	var waiting []*Account
	for _, a := range f.Accounts {
		if a.Status == StatusWaitlisted && !a.Held {
			waiting = append(waiting, a)
		}
	}
	sort.SliceStable(waiting, func(i, j int) bool { return waiting[i].Created.Before(waiting[j].Created) })
	for i, a := range waiting {
		if a.ID == id {
			return i + 1
		}
	}
	return 0
}

// AccountStore is the accounts file with a lock: the gateway and the operator's CLI both
// change it, so every change locks the file, rereads it, applies itself and writes it back.
type AccountStore struct {
	path string

	mu     sync.Mutex
	f      AccountsFile
	sum    [32]byte
	byKey  map[string]*Account // key hash → account
	byNode map[string]nodeRef  // node token hash → account and node
	held   map[string]bool     // node id → held by a guard

	own func(account string) bool // the project's own accounts, for the funnel counts (SetOwn)
	// terms is the operator terms version accounts must have accepted: OperatorTermsVersion, or the
	// gateway config's stand-in (Config.OperatorTermsVersion, tests), set before the store is used.
	terms string
}

// OpenAccountStore opens (or starts) the accounts file at path.
func OpenAccountStore(path string) (*AccountStore, error) {
	s := &AccountStore{path: path, terms: OperatorTermsVersion}
	err := s.update(func(f *AccountsFile) error { f.startFunnel(time.Now()); return nil })
	if errors.Is(err, ErrAccountsNewer) {
		// A file from a newer release that the start would change (it has no funnel counters): it is
		// read as it is, so that the gateway starts and `accounts list` works.
		err = s.Refresh()
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

func readAccounts(path string) (AccountsFile, [32]byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return AccountsFile{Schema: accountsSchema, Settings: AccountSettings{MaxActive: DefaultMaxActive}}, [32]byte{}, nil
	}
	if err != nil {
		return AccountsFile{}, [32]byte{}, err
	}
	f, err := decodeAccounts(raw)
	if err != nil {
		return AccountsFile{}, [32]byte{}, fmt.Errorf("accounts file %s: %w", path, err)
	}
	f.migrate()
	return f, sha256.Sum256(raw), nil
}

// decodeAccounts reads an accounts file. One that a newer release wrote, with a higher schema or a key
// this binary has no field for, is read as far as this binary knows it and marked newer: update
// refuses to write it, because the file is written whole and what this binary did not read would be
// gone from it.
func decodeAccounts(raw []byte) (AccountsFile, error) {
	var f AccountsFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	err := dec.Decode(&f)
	if err == nil {
		if _, err := dec.Token(); err != io.EOF {
			return AccountsFile{}, errors.New("more than one JSON value")
		}
	} else if key, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		f = AccountsFile{}
		if err := json.Unmarshal(raw, &f); err != nil {
			return AccountsFile{}, err
		}
		f.newer = "it has the key " + key + ", which this release does not know"
	} else {
		return AccountsFile{}, err
	}
	if f.Schema > accountsSchema {
		f.newer = fmt.Sprintf("its schema is %d, this release knows %d", f.Schema, accountsSchema)
	}
	return f, nil
}

// update changes the accounts file under its lock and lets waiting accounts in afterwards. Only the
// store's own operations call it, each doing one thing; callers use those operations.
func (s *AccountStore) update(fn func(*AccountsFile) error) error {
	unlock, err := lockFile(s.path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	f, was, err := readAccounts(s.path)
	if err != nil {
		return err
	}
	var before []byte // a newer file as this binary read it, to tell a change from none
	if f.newer != "" {
		if before, err = marshalAccounts(f); err != nil {
			return err
		}
	}
	if err := fn(&f); err != nil {
		return err
	}
	if f.newer == "" { // letting a waiting account in is a change, which a newer file does not take
		f.promote(time.Now().UTC())
	}
	raw, err := marshalAccounts(f)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	switch {
	case f.newer != "":
		if !bytes.Equal(raw, before) {
			return fmt.Errorf("%w: %s (%s); run this change with the release that wrote the file", ErrAccountsNewer, s.path, f.newer)
		}
		sum = was
	case sum != was: // most calls change something; one that does not (a sign-in again) writes nothing
		if err := writeFileAtomic(s.path, raw); err != nil {
			return err
		}
	default:
		// A write makes the file private again (0600) whatever mode it was restored with; so does this.
		if st, err := os.Stat(s.path); err == nil && st.Mode().Perm() != 0o600 {
			if err := os.Chmod(s.path, 0o600); err != nil {
				return err
			}
		}
	}
	s.mu.Lock()
	same := sum == s.sum && s.f.byID != nil
	s.mu.Unlock()
	if !same {
		s.apply(f, sum)
	}
	return nil
}

func marshalAccounts(f AccountsFile) ([]byte, error) {
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// NewerFile says why the accounts file is from a newer release than this binary, or "". While it is,
// the accounts are read and every change is refused (ErrAccountsNewer).
func (s *AccountStore) NewerFile() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.f.newer
}

// EditForTest changes the accounts file directly, as update does, for tests that set up a state no
// operation makes (a backdated time, a record from an older release). Never call it outside tests.
func (s *AccountStore) EditForTest(fn func(*AccountsFile) error) error { return s.update(fn) }

// Refresh rereads the file if someone else (the CLI) changed it. A broken file keeps the
// accounts in use.
func (s *AccountStore) Refresh() error {
	unlock, err := lockFile(s.path + ".lock") // never apply a read that an update overtook
	if err != nil {
		return err
	}
	defer unlock()
	// The gateway asks every few seconds, and the file is nearly always the one in use: compare its
	// bytes before parsing it.
	if raw, err := os.ReadFile(s.path); err == nil {
		sum := sha256.Sum256(raw)
		s.mu.Lock()
		same := sum == s.sum
		s.mu.Unlock()
		if same {
			return nil
		}
	}
	f, sum, err := readAccounts(s.path)
	if err != nil {
		return err
	}
	s.mu.Lock()
	same := sum == s.sum
	s.mu.Unlock()
	if !same {
		s.apply(f, sum)
	}
	return nil
}

func (s *AccountStore) apply(f AccountsFile, sum [32]byte) {
	byKey, byNode, held := map[string]*Account{}, map[string]nodeRef{}, map[string]bool{}
	f.byID = make(map[string]*Account, len(f.Accounts))
	for _, a := range f.Accounts {
		if _, dup := f.byID[a.ID]; !dup { // the first, as a scan finds it
			f.byID[a.ID] = a
		}
		for _, k := range a.Keys {
			byKey[k.Hash] = a
		}
		for i := range a.Nodes {
			byNode[a.Nodes[i].Hash] = nodeRef{a, &a.Nodes[i]}
		}
	}
	for _, p := range f.NodeHolds {
		held[p.Node] = true
	}
	s.mu.Lock()
	s.f, s.sum, s.byKey, s.byNode, s.held = f, sum, byKey, byNode, held
	s.mu.Unlock()
}

// Get returns a copy of the account with id, and its waitlist position.
func (s *AccountStore) Get(id string) (Account, int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.f.find(id)
	if a == nil {
		return Account{}, 0, false
	}
	pos := 0
	if a.Status == StatusWaitlisted && !a.Held { // only these have a place; finding it sorts the waitlist
		pos = s.f.position(id)
	}
	return *a, pos, true
}

// Snapshot returns a copy of the whole file, for tests that check what it holds.
func (s *AccountStore) Snapshot() AccountsFile {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, _ := json.Marshal(s.f)
	var f AccountsFile
	json.Unmarshal(raw, &f)
	return f
}

// Accounts returns a copy of every account, in the file's order (the CLI's listings).
func (s *AccountStore) Accounts() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, _ := json.Marshal(s.f.Accounts)
	var l []Account
	json.Unmarshal(raw, &l)
	return l
}

// keyAccount returns the active account that owns key, and whether its requests with tools may reach
// other people's nodes: the account's NodePref allows other people's nodes (any, or own first). The key
// has no say of its own any more (accountsSchema 2).
func (s *AccountStore) keyAccount(key string) (id string, agents bool, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := keyHash(key)
	a := s.byKey[h]
	if a == nil || a.Status != StatusActive {
		return "", false, false
	}
	return a.ID, a.NodePref != NodePrefOnly, true
}

// active reports whether id is an active account.
func (s *AccountStore) active(id string) bool {
	a, _, ok := s.Get(id)
	return ok && a.Status == StatusActive
}

// SignIn returns the account for id, creating it (waitlisted, then let in if there is room)
// unless sign-up is closed.
func (s *AccountStore) SignIn(id string, now time.Time) (Account, error) {
	err := s.update(func(f *AccountsFile) error {
		if f.find(id) != nil {
			return nil
		}
		if f.Settings.Closed {
			return errSignupClosed
		}
		f.Accounts = append(f.Accounts, &Account{ID: id, Status: StatusWaitlisted, Created: now.UTC()})
		return nil
	})
	if err != nil {
		return Account{}, err
	}
	a, _, _ := s.Get(id)
	return a, nil
}

// SignInEmail returns the email account whose stored hash matches one of macs (the address
// under each key of the ring, current key first), creating one with a random id unless
// sign-up is closed. A match under an older key is rewritten under the current key, so a key
// can be retired once every active account has signed in since.
func (s *AccountStore) SignInEmail(macs []EmailMAC, now time.Time) (Account, error) {
	if len(macs) == 0 {
		return Account{}, errors.New("no email hash")
	}
	var id string
	existing := false
	err := s.update(func(f *AccountsFile) error {
		id, existing = "", false
		for _, a := range f.Accounts {
			if emailMatch(a.EmailMACs, macs) {
				id, existing = a.ID, true
				if len(a.EmailMACs) != 1 || a.EmailMACs[0] != macs[0] {
					a.EmailMACs = []EmailMAC{macs[0]}
				}
				return nil
			}
		}
		if f.Settings.Closed {
			return errSignupClosed
		}
		for id == "" || f.find(id) != nil {
			id = newEmailAccountID()
		}
		f.Accounts = append(f.Accounts, &Account{ID: id, Status: StatusWaitlisted, Created: now.UTC(),
			EmailMACs: []EmailMAC{macs[0]}})
		return nil
	})
	if existing && errors.Is(err, ErrAccountsNewer) {
		// The account exists; only moving its hash to the current email key was refused (a file from a
		// newer release). It signs in, and the hash moves at a sign-in under that release.
		err = nil
	}
	if err != nil {
		return Account{}, err
	}
	a, _, _ := s.Get(id)
	return a, nil
}

func emailMatch(stored, macs []EmailMAC) bool {
	for _, s := range stored {
		for _, m := range macs {
			if s.KeyID == m.KeyID && hmac.Equal([]byte(s.MAC), []byte(m.MAC)) {
				return true
			}
		}
	}
	return false
}

// newEmailAccountID is "em:" and 16 random bytes in lowercase hex. It is never derived from
// the address, and lowercase because the chat lowercases the addresses it is given.
func newEmailAccountID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return "em:" + hex.EncodeToString(b)
}

var (
	errSignupClosed = errors.New("sign-up is closed for now")
	errStaleForm    = errors.New("this form was already used; reload the page")
)

// AddKey creates an API key for an active account and returns it (shown once). valid checks
// the form's one-time token against the account's KeySeq inside the file lock, and KeySeq
// then goes up, so two concurrent posts of one form cannot both create a key, and revoking a
// key never makes an old form valid again. nil skips the check (CLI, tests).
// The key follows the account's "where your requests run" (NodePref).
func (s *AccountStore) AddKey(id string, max int, now time.Time, valid func(seq int) bool) (string, error) {
	key, err := newAPIKey()
	if err != nil {
		return "", err
	}
	err = s.update(func(f *AccountsFile) error {
		a := f.find(id)
		switch {
		case a == nil || a.Status != StatusActive:
			return errors.New("only active accounts can create keys")
		case len(a.Keys) >= max:
			return fmt.Errorf("at most %d keys; revoke one first", max)
		case valid != nil && !valid(a.KeySeq):
			return errStaleForm
		}
		a.KeySeq++
		a.Keys = append(a.Keys, AccountKey{Hash: keyHash(key), Prefix: key[:keyPrefixLen], Created: now.UTC(), Agents: true})
		return nil
	})
	return key, err
}

// RevokeKey removes the account's key with prefix.
func (s *AccountStore) RevokeKey(id, prefix string) error {
	return s.update(func(f *AccountsFile) error {
		a := f.find(id)
		if a == nil {
			return errors.New("no such account")
		}
		for i, k := range a.Keys {
			if k.Prefix == prefix {
				a.Keys = append(a.Keys[:i], a.Keys[i+1:]...)
				return nil
			}
		}
		return errors.New("no such key")
	})
}

// SetStatus activates, waitlists or bans an account (operator). A banned account keeps its
// record, so signing in again does not create a fresh one; its keys, node tokens and contact
// address are deleted (the gateway drops its connected nodes within seconds). An account that is merely
// waitlisted keeps its node tokens, but they work only while it is active.
func (s *AccountStore) SetStatus(id, status string) error {
	return s.update(func(f *AccountsFile) error {
		a := f.find(id)
		if a == nil {
			return fmt.Errorf("no account %s", id)
		}
		if status == StatusActive && a.Status != StatusActive {
			t := time.Now().UTC()
			a.Activated = &t
		}
		a.Status, a.Held = status, status == StatusWaitlisted // only the operator waitlists an account by hand
		if status == StatusBanned {
			a.closeForBan()
		} else {
			a.Ban = nil // let in again: a later ban is a new one, with its own email
		}
		return nil
	})
}

// closeForBan deletes what a banned account loses: its keys, node tokens and contact address.
func (a *Account) closeForBan() {
	a.Keys, a.Nodes = nil, nil
	a.clearContact()
}

// AddAccount creates the account id, active from now (operator).
func (s *AccountStore) AddAccount(id string, now time.Time) error {
	return s.update(func(f *AccountsFile) error {
		if f.find(id) != nil {
			return fmt.Errorf("%s exists", id)
		}
		now := now.UTC()
		f.Accounts = append(f.Accounts, &Account{ID: id, Status: StatusActive, Created: now, Activated: &now})
		return nil
	})
}

// setSetting changes one of the operator's switches.
func (s *AccountStore) setSetting(set func(*AccountSettings)) error {
	return s.update(func(f *AccountsFile) error { set(&f.Settings); return nil })
}

// SetMaxActive sets how many accounts may be active; the rest wait.
func (s *AccountStore) SetMaxActive(n int) error {
	return s.setSetting(func(st *AccountSettings) { st.MaxActive = n })
}

// SetClosed closes or opens sign-up.
func (s *AccountStore) SetClosed(closed bool) error {
	return s.setSetting(func(st *AccountSettings) { st.Closed = closed })
}

// SetNodesClosed stops or allows new node tokens.
func (s *AccountStore) SetNodesClosed(closed bool) error {
	return s.setSetting(func(st *AccountSettings) { st.NodesClosed = closed })
}

// SetMaxNodes sets the node tokens over all accounts (0: DefaultMaxNodes).
func (s *AccountStore) SetMaxNodes(n int) error {
	return s.setSetting(func(st *AccountSettings) { st.MaxNodes = n })
}

// SetMaxNodesPerAccount sets the node tokens per account (0: DefaultMaxNodesPerAccount).
func (s *AccountStore) SetMaxNodesPerAccount(n int) error {
	return s.setSetting(func(st *AccountSettings) { st.MaxNodesPerAccount = n })
}

// SetAnonClosed stops or allows new nodes without an account.
func (s *AccountStore) SetAnonClosed(closed bool) error {
	return s.setSetting(func(st *AccountSettings) { st.AnonClosed = closed })
}

// SetMaxAnonNodes sets the pool of nodes without an account (0: DefaultMaxAnonNodes).
func (s *AccountStore) SetMaxAnonNodes(n int) error {
	return s.setSetting(func(st *AccountSettings) { st.MaxAnonNodes = n })
}

// SetRouting sets the routing switch: RoutingOwnOnly, or "" for normal routing.
func (s *AccountStore) SetRouting(routing string) error {
	return s.setSetting(func(st *AccountSettings) { st.Routing = routing })
}

// newAPIKey returns an "ak-" key, the form the gateway's redaction recognises.
func newAPIKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "ak-" + base64.RawURLEncoding.EncodeToString(b), nil
}

// ---------------------------------------------------------------- sessions

const (
	sessionCookie = "aisathome_session"
	sessionTTL    = 30 * 24 * time.Hour
)

// signSession returns a cookie value for id that expires at exp: payload.mac, both base64.
func signSession(secret, id string, exp time.Time) string {
	payload := id + "|" + strconv.FormatInt(exp.Unix(), 10)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// verifySession returns the account id in a valid, unexpired cookie value.
func verifySession(secret, v string, now time.Time) (string, bool) {
	p, mac, ok := strings.Cut(v, ".")
	if !ok {
		return "", false
	}
	strict := base64.RawURLEncoding.Strict() // one encoding per value: no variants in unused bits
	payload, err1 := strict.DecodeString(p)
	sum, err2 := strict.DecodeString(mac)
	if err1 != nil || err2 != nil {
		return "", false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(payload)
	if !hmac.Equal(sum, m.Sum(nil)) {
		return "", false
	}
	id, expS, ok := strings.Cut(string(payload), "|")
	exp, err := strconv.ParseInt(expS, 10, 64)
	if !ok || err != nil || now.Unix() >= exp {
		return "", false
	}
	return id, true
}

// accountInfo is the KeyInfo of an account's requests (API key or chat); the caller adds the
// account's consent for agents (VolunteerAgents: keyAccount, from its NodePref).
func (g *Gateway) accountInfo(id string) KeyInfo {
	l := g.acfg.Limits
	return KeyInfo{User: g.pseudonym(id), RPM: l.RPM, MaxConcurrent: l.MaxConcurrent, TokensPerDay: l.TokensPerDay}
}

// pseudonym names an account in the usage log without its GitHub, Google or email id; with
// the session secret the operator can still map an account to its records (e.g. to delete
// them, and `accounts list` sums them: AccountPseudonym).
func (g *Gateway) pseudonym(id string) string { return AccountPseudonym(g.acfg.SessionSecret, id) }
