// Connectors: an outside system that brings machines to the
// network in bounded serving sessions, pilots (pilots.go). BOINC's bridge is the first; nothing here
// knows BOINC beyond the configuration. A connector exists only in the gateway config, has its own
// keys (by SHA-256) and an optional address allowlist, and its key opens only its own endpoints (their
// paths, bodies and answers are defined in protocol/connector.go, which the BOINC bridge uses too):
//
//	GET  /v1/connectors/{id}/demand                  how many pilots to create now (the formula below)
//	POST /v1/connectors/{id}/pilots                  create a pilot: {"deadline", "tier", "chat"} → id and credential (once)
//	GET  /v1/connectors/{id}/pilots?state=&limit=    its pilots, newest first
//	GET  /v1/connectors/{id}/pilots/{pid}            one pilot's record and totals
//	POST /v1/connectors/{id}/pilots/{pid}/bind       {"user", "host", "team"}: who runs it
//	POST /v1/connectors/{id}/pilots/{pid}/reported   {"outcome"}: the work item is done; the pilot ends
//	GET  /v1/connectors/{id}/pilots/{pid}/credit     its final credit, or not yet
//	POST /v1/connectors/{id}/pilots/{pid}/reported-host  what the connector knows of its machine (display only)
//	GET  /v1/connectors/{id}/requests                people's pending requests (connector_requests.go)
//	POST /v1/connectors/{id}/requests/{rid}          a request's result
//	GET  /v1/connectors/{id}/ban-notices             users of accounts banned with a rule, to be told once
//	POST /v1/connectors/{id}/ban-notices/{user}      {"email"}: the user's address; the gateway mails it once
//
// Pilots as nodes: a bound pilot is a node of the account its connector user maps to
// (account_links.go), under the same rules as any account node: no personal data, the share cap per
// operator, the guards, tools only past the account's probation (or, for a project with
// pilot_probation_ok, on pilots during it). It is never its account's "own" node, not even for
// personal data: the connector linked it, and the gateway cannot tell which machine holds a pilot
// credential (one copied in transit must not receive personal data). On top of that a pilot serves
// science only, not chat, agents or API calls, by default. It serves them too only when all hold:
//   - its account opted in ("also serve chat and API" on the account page, off by default: a
//     volunteer who attached a machine to BOINC agreed to science, not to strangers' prompts), and
//   - its connector user is not in no_chat_users (Science United's account: its hosts cannot reach
//     the switch), and
//   - pilots_chat_enabled is on for its connector (off by default). This keeps the rule that
//     people's prompts reach strangers' machines only after anti-retention measures and the privacy
//     notice are in place: the operator turns it on then.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/aisathome/aisathome/gateway/internal/capacity"
	"github.com/aisathome/aisathome/gateway/internal/routes"
	"github.com/aisathome/aisathome/protocol"
)

// Connector is an outside system that brings pilots (Config.Connectors).
type Connector struct {
	// ID names the connector in its endpoints ("boinc"): lower-case letters, digits and dashes.
	ID string `json:"id"`
	// KeySHA256 lists the SHA-256 (hex) of its keys (make one with `aisathome-gateway project-key`).
	KeySHA256 []string `json:"key_sha256"`
	// AllowFrom, if set, limits its endpoints to these addresses or prefixes ("203.0.113.7",
	// "2001:db8::/48"), as the client address is seen (behind a local reverse proxy, the last
	// X-Forwarded-For hop).
	AllowFrom []string `json:"allow_from,omitempty"`
	// MaxPilots: at most this many of its pilots that have not ended (0: it may create none).
	MaxPilots int `json:"max_pilots"`
	// MintPerHour: at most this many pilots created in an hour. Default 120.
	MintPerHour int `json:"mint_per_hour,omitempty"`
	// MaxDeadlineHours: a pilot's deadline at most this far ahead. Default 336 (14 days).
	MaxDeadlineHours int `json:"max_deadline_hours,omitempty"`
	// PilotsChatEnabled lets the pilots of accounts that opted in serve chat, agents and API calls
	// besides science. Off by default: science only for all, until the operator turns it on.
	PilotsChatEnabled bool `json:"pilots_chat_enabled,omitempty"`
	// NoChatUsers: its users whose pilots serve science only, whatever else says.
	NoChatUsers []string `json:"no_chat_users,omitempty"`
	// Models: the model names and roles its pilots serve. A request for one of them waits for
	// capacity (a pilot the demand asks for) while MaxPilots > 0, as for a model a node offered
	// recently, instead of failing as unknown (routing.go, pilotsMayServe). At most maxConnectorModels.
	Models []string `json:"models,omitempty"`
	// PilotTiers: the kinds of pilot it brings, by the context their model has ("standard" 16 GB cards
	// at 81,920, "big" 24 GB cards at 196,608). A pilot is created for one tier (POST .../pilots
	// "tier"), and the demand says how many of each are wanted (connector_demand.go): a project's
	// sessions need a tier whose context clears its min_node_ctx. None: one kind, as before tiers. At
	// most maxPilotTiers, names distinct. A tier may name the model family it runs (PilotTier.Family);
	// the family of the first tier listed is the first family, which gets all work no other family
	// claims. Tiers of no named family have distinct contexts; a named family's tiers may share one
	// with each other and with other families' (cards of different sizes, or another model).
	PilotTiers []PilotTier `json:"pilot_tiers,omitempty"`
	// LegacyTrustedUsers is the removed "trusted_users" (removed.go): accepted and ignored.
	LegacyTrustedUsers []string `json:"trusted_users,omitempty"`
	// ChatHeadroom: pilots to keep for chat, agents and API calls (demand), counted only while
	// PilotsChatEnabled and some account opted in (pilotsMayChat). They are chat pilots, each for one
	// host of an opted-in user (connector_chat.go).
	ChatHeadroom int `json:"chat_headroom,omitempty"`
	// SessionsPerSlot: science sessions one GPU slot keeps busy (they alternate model calls with
	// their own tools). Default 2. In measured mode, the most the measured number may be.
	SessionsPerSlot int `json:"sessions_per_slot,omitempty"`
	// SessionsPerSlotMode: "configured" (default) counts SessionsPerSlot as set; "measured" counts the
	// sessions per slot the gateway measures, times TargetUtilisation (internal/capacity, sessions.go). Both
	// numbers are in the demand answer and the log either way.
	SessionsPerSlotMode string `json:"sessions_per_slot_mode,omitempty"`
	// TargetUtilisation: in measured mode, the share of the time a slot should be busy: pilots are asked
	// for so that the slots run at it. 0.5 to 1; 0: 0.85.
	TargetUtilisation float64 `json:"target_utilisation,omitempty"`
	// UnsentBuffer: at most this many created pilots that no machine took yet. Default 2.
	UnsentBuffer int `json:"unsent_buffer,omitempty"`
	// ReachHeadroom: the pilot slots a runner pool is sized for beyond the pilots taken (reach,
	// connector_demand.go): the machines that can take a pilot at once and find a runner worker waiting.
	// Default 7; counted as at least UnsentBuffer.
	ReachHeadroom int `json:"reach_headroom,omitempty"`
	// MaxCreditPerPilot and MaxCreditPerAccountDay cap pilot credit (0: the defaults below; -1: none).
	MaxCreditPerPilot      float64 `json:"max_credit_per_pilot,omitempty"`
	MaxCreditPerAccountDay float64 `json:"max_credit_per_account_day,omitempty"`
	// CreditHoldMinutes: a pilot's credit becomes final this long after its last disconnect, once it
	// has ended (pilots.go). Default 1440 (a day), at least minCreditHoldMinutes. A connector may
	// set a shorter hold (the project's own BOINC connector uses 360, 6 hours), as long as it leaves
	// the time for a guard hold or a model check that lands after a pilot ends; a staging gateway
	// whose connector grants no credit can go lower, so that a test sees a pilot's credit reach BOINC
	// the same day.
	CreditHoldMinutes int `json:"credit_hold_minutes,omitempty"`
	// HoldHours: when one of its pilots is held (a guard stopped its answer, or the model check failed
	// it while withholding), the host it ran on is held this many hours: a pilot bound to it then is
	// ended at once, its credit withheld (hostholds.go). Unset: 72; 0: until the operator clears it.
	HoldHours *int `json:"hold_hours,omitempty"`
	// HoldUsers: such a hold also holds the pilot's connector user (all of that user's hosts).
	HoldUsers bool `json:"hold_users,omitempty"`
	// Accounts, if set, lets people link their account to this connector's users from the account
	// page (connector_requests.go): create a user, claim one, attach machines. Nil: only the
	// operator links (`accounts link`).
	Accounts *ConnectorAccounts `json:"accounts,omitempty"`
	// BanNotices: when the operator bans an account with the rule it broke (accounts ban <id> "<rule>"),
	// each of its users at this connector with a real address gets one email with the rule and the
	// appeal route (bannotice.go). The connector looks the address up; the gateway sends the mail with
	// its sign-in mail (accounts.email) and keeps no address. Off by default; needs accounts.email and
	// Accounts.AddressDomain (whose pseudonymous addresses get nothing).
	BanNotices bool `json:"ban_notices,omitempty"`
}

// PilotTier is one kind of pilot a connector brings: its name and the context (tokens per request)
// its model serves, and with a second model family, which family and work it serves
// (connector_demand.go, "Model families").
type PilotTier struct {
	Name string `json:"name"`
	Ctx  int    `json:"ctx"`
	// Family: the model family its pilots run ("qwen", "muse"); "" is a family too. The first tier's
	// family is the first family.
	Family string `json:"family,omitempty"`
	// Roles: the model roles its pilots announce that a task may ask for by its label "model"
	// ("agent-muse"). A role belongs to one family; a task labelled with a role no family lists is the
	// first family's work, as is every task while there is one family.
	Roles []string `json:"roles,omitempty"`
	// UnlabelledWeight: this tier's share of the work no label assigns (either family may run it),
	// against the other families' tiers of the same context. Unset: 1 for the first family's tiers,
	// 0 for the others', so all of it goes to the first family. 0 to maxUnlabelledWeight.
	UnlabelledWeight *int `json:"unlabelled_weight,omitempty"`
	// NodeTier: the node's tier (node/setup tiers.json) its pilots run, when its bridge names one
	// other than Name (the bridge's node_tier). Unset: Name. Its model name is the one its pilots
	// must announce (pilot_nodes.go, pilotModelRefusal).
	NodeTier string `json:"node_tier,omitempty"`
}

// maxPilotTiers caps a connector's pilot tiers; maxTierRoles a tier's roles; maxUnlabelledWeight its
// unlabelled_weight.
const (
	maxPilotTiers       = 8
	maxTierRoles        = 8
	maxUnlabelledWeight = 1000
)

// ConnectorAccounts is what the account page offers for a connector's users. Nothing in it is
// specific to BOINC: the BOINC project's values are in boinc/docs/bridge.md.
type ConnectorAccounts struct {
	// Name is the connector as people know it ("BOINC"): "Run on BOINC".
	Name string `json:"name"`
	// AttachURL is what people attach their machines to (BOINC's master URL), https.
	AttachURL string `json:"attach_url"`
	// AttachCommand, if set, is the one-line attach shown with the key: "{url}" and "{key}" are
	// replaced ("boinccmd --project_attach {url} {key}").
	AttachCommand string `json:"attach_command,omitempty"`
	// KeyURL, if set, is the page where people find the key to claim a user with (https).
	KeyURL string `json:"key_url,omitempty"`
	// TermsURL, if set, is the connector's terms of use (https). "Run on" then asks the person to accept
	// them, and the request carries the consent to the connector, which passes it on (BOINC:
	// create_account.php records it, as a project with account_creation_rpc_require_consent asks).
	TermsURL string `json:"terms_url,omitempty"`
	// AddressDomain: the domain of the pseudonymous addresses users made for people before 2026-12 have
	// ("nomail.aisathome.org"; mail to it should be dropped). New users get the person's own address
	// (connector_email.go), never one here.
	AddressDomain string `json:"address_domain"`
}

// Defaults of a connector's limits. The credit caps are sized for the base credit rates (a model
// credit factor of 1): about 1.3 times what a pilot serving all the time for 4 hours, and two such
// GPUs all day, earn at one early measurement on a 3090. A network that credits its models above
// factor 1 sets higher caps in the connector config (docs/credit.md, "Caps").
const (
	defaultMintPerHour       = 120
	defaultMaxDeadlineHours  = 14 * 24
	defaultSessionsPerSlot   = 2
	defaultUnsentBuffer      = 2
	defaultReachHeadroom     = 7 // one runner's workers (connector_demand.go, "Reach")
	defaultMaxCreditPerPilot = 150_000
	defaultMaxCreditPerDay   = 1_800_000
	defaultCreditHoldMinutes = 24 * 60
	// minCreditHoldMinutes leaves a guard hold or a model check that lands as a pilot ends the time to
	// withhold its credit before it is final.
	minCreditHoldMinutes = 10
	maxCreditHoldMinutes = 14 * 24 * 60
)

// connector is a checked Connector.
type connector struct {
	Connector
	keys   []string // hashes, lower case
	allow  []netip.Prefix
	noChat map[string]bool
	models map[string]bool // Models
	tiers  []PilotTier     // PilotTiers, smallest context first (the config's order on a tie); nil: no tiers
	// fam is each tier's family (as tiers), 0 the first family; nfam the families (1 without tiers);
	// roleFam the family of each role a tier lists; weight each tier's unlabelled weight (as tiers).
	fam     []int
	nfam    int
	roleFam map[string]int
	weight  []int
	// unlabelled: whether each family's pilots run unlabelled work (the first family, and a family with a
	// positive unlabelled_weight on some tier); nil without tiers.
	unlabelled []bool
}

// tier returns c's tier called name, or false.
func (c *connector) tier(name string) (PilotTier, bool) {
	for _, t := range c.tiers {
		if t.Name == name {
			return t, true
		}
	}
	return PilotTier{}, false
}

// largestTier is the name of c's first family's tier with the most context ("" without tiers): the tier
// of a pilot created without one (a connector from before tiers).
func (c *connector) largestTier() string {
	if len(c.tiers) == 0 {
		return ""
	}
	return c.tiers[c.largestFirst()].Name
}

// largestFirst is the index in c.tiers of the first family's tier with the most context (0 without tiers).
func (c *connector) largestFirst() int {
	for i := len(c.tiers) - 1; i > 0; i-- {
		if c.fam[i] == 0 {
			return i
		}
	}
	return 0
}

// familyOfRole is the family whose pilots serve work labelled with model role: the family that lists it,
// else the first (0), also for "" (the first family: a role that is no label, or no role).
func (c *connector) familyOfRole(role string) int {
	if f, ok := c.roleFam[role]; ok {
		return f
	}
	return 0
}

// checkTiers checks c's PilotTiers and sets tiers, fam, nfam, roleFam and weight.
func (c *connector) checkTiers() error {
	c.nfam = 1
	if len(c.PilotTiers) > maxPilotTiers {
		return fmt.Errorf("at most %d", maxPilotTiers)
	}
	famIdx := map[string]int{}
	roleFam := map[string]int{}
	fam := make([]int, len(c.PilotTiers))
	for i, pt := range c.PilotTiers {
		if !protocol.ValidTierName(pt.Name) || pt.Ctx <= 0 {
			return fmt.Errorf("%q: a name of 1-32 lower-case letters, digits, '_' or '-', and ctx > 0", pt.Name)
		}
		if pt.Family != "" && !protocol.ValidTierName(pt.Family) {
			return fmt.Errorf("%q: family %q: 1-32 lower-case letters, digits, '_' or '-'", pt.Name, pt.Family)
		}
		f, ok := famIdx[pt.Family]
		if !ok {
			f = len(famIdx)
			famIdx[pt.Family] = f
		}
		fam[i] = f
		for _, o := range c.PilotTiers[:i] {
			if o.Name == pt.Name {
				return fmt.Errorf("%q: names must differ", pt.Name)
			}
			if o.Ctx == pt.Ctx && o.Family == "" && pt.Family == "" {
				return fmt.Errorf("%q: contexts must differ among tiers that name no family", pt.Name)
			}
		}
		if len(pt.Roles) > maxTierRoles {
			return fmt.Errorf("%q: roles: at most %d", pt.Name, maxTierRoles)
		}
		for _, r := range pt.Roles {
			if !protocol.ValidTierName(r) {
				return fmt.Errorf("%q: role %q: 1-32 lower-case letters, digits, '_' or '-'", pt.Name, r)
			}
			if g, ok := roleFam[r]; ok && g != f {
				return fmt.Errorf("%q: role %q: listed by two families", pt.Name, r)
			}
			roleFam[r] = f
		}
		if pt.NodeTier != "" && !protocol.ValidTierName(pt.NodeTier) {
			return fmt.Errorf("%q: node_tier %q: 1-32 lower-case letters, digits, '_' or '-'", pt.Name, pt.NodeTier)
		}
		if w := pt.UnlabelledWeight; w != nil && (*w < 0 || *w > maxUnlabelledWeight) {
			return fmt.Errorf("%q: unlabelled_weight: 0 to %d", pt.Name, maxUnlabelledWeight)
		}
	}
	if len(c.PilotTiers) == 0 {
		return nil
	}
	order := make([]int, len(c.PilotTiers))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return c.PilotTiers[a].Ctx - c.PilotTiers[b].Ctx })
	c.nfam, c.roleFam = len(famIdx), roleFam
	for _, i := range order {
		pt := c.PilotTiers[i]
		w := 0
		if fam[i] == 0 {
			w = 1
		}
		if pt.UnlabelledWeight != nil {
			w = *pt.UnlabelledWeight
		}
		c.tiers = append(c.tiers, PilotTier{Name: pt.Name, Ctx: pt.Ctx, Family: pt.Family, Roles: slices.Clone(pt.Roles), UnlabelledWeight: pt.UnlabelledWeight, NodeTier: pt.NodeTier})
		c.fam = append(c.fam, fam[i])
		c.weight = append(c.weight, w)
	}
	c.unlabelled = make([]bool, c.nfam)
	c.unlabelled[0] = true
	for i, w := range c.weight {
		c.unlabelled[c.fam[i]] = c.unlabelled[c.fam[i]] || w > 0
	}
	return nil
}

// maxConnectorModels caps a connector's models: a handful of names and roles, not a catalogue.
const maxConnectorModels = 64

// creditHold is how long after its last disconnect an ended pilot's credit becomes final.
func (c *connector) creditHold() time.Duration {
	return time.Duration(c.CreditHoldMinutes) * time.Minute
}

func (c *connector) maxCredit() (perPilot, perDay float64) {
	perPilot, perDay = c.MaxCreditPerPilot, c.MaxCreditPerAccountDay
	if perPilot == 0 {
		perPilot = defaultMaxCreditPerPilot
	}
	if perDay == 0 {
		perDay = defaultMaxCreditPerDay
	}
	return max(perPilot, 0), max(perDay, 0) // -1: none (0 in meterPilot)
}

// connectorTable is replaced as a whole on reload.
type connectorTable struct {
	byID map[string]*connector
}

// newConnectorTable checks the connectors of a config; their keys must differ from the projects'.
func newConnectorTable(cs []Connector, projects *projectTable) (*connectorTable, error) {
	t := &connectorTable{byID: map[string]*connector{}}
	seen := map[string]bool{}
	for _, c := range cs {
		if !protocol.ValidConnectorID(c.ID) {
			return nil, fmt.Errorf("connector %q: id must be 1-32 lower-case letters, digits or dashes", c.ID)
		}
		if t.byID[c.ID] != nil {
			return nil, fmt.Errorf("connector %q is defined twice", c.ID)
		}
		if c.MaxPilots < 0 || c.MintPerHour < 0 || c.MaxDeadlineHours < 0 || c.ChatHeadroom < 0 || c.SessionsPerSlot < 0 || c.UnsentBuffer < 0 || c.ReachHeadroom < 0 {
			return nil, fmt.Errorf("connector %q: limits must not be negative", c.ID)
		}
		if c.CreditHoldMinutes != 0 && (c.CreditHoldMinutes < minCreditHoldMinutes || c.CreditHoldMinutes > maxCreditHoldMinutes) {
			return nil, fmt.Errorf("connector %q: credit_hold_minutes: %d to %d, or 0 for the default (%d)",
				c.ID, minCreditHoldMinutes, maxCreditHoldMinutes, defaultCreditHoldMinutes)
		}
		if c.BanNotices && c.Accounts == nil {
			return nil, fmt.Errorf("connector %q: ban_notices needs accounts (its address_domain)", c.ID)
		}
		if c.HoldHours != nil && (*c.HoldHours < 0 || *c.HoldHours > maxHoldHours) {
			return nil, fmt.Errorf("connector %q: hold_hours: 0 (until cleared) to %d, or unset for %d", c.ID, maxHoldHours, defaultHoldHours)
		}
		for _, v := range []float64{c.MaxCreditPerPilot, c.MaxCreditPerAccountDay} {
			if math.IsNaN(v) || math.IsInf(v, 0) || (v < 0 && v != -1) {
				return nil, fmt.Errorf("connector %q: credit caps are positive, 0 (default) or -1 (none)", c.ID)
			}
		}
		cc := &connector{Connector: c, noChat: map[string]bool{}}
		if cc.MintPerHour == 0 {
			cc.MintPerHour = defaultMintPerHour
		}
		if cc.MaxDeadlineHours == 0 {
			cc.MaxDeadlineHours = defaultMaxDeadlineHours
		}
		if cc.SessionsPerSlot == 0 {
			cc.SessionsPerSlot = defaultSessionsPerSlot
		}
		switch cc.SessionsPerSlotMode {
		case "":
			cc.SessionsPerSlotMode = capacity.ModeConfigured
		case capacity.ModeConfigured, capacity.ModeMeasured:
		default:
			return nil, fmt.Errorf("connector %q: sessions_per_slot_mode: %q or %q", c.ID, capacity.ModeConfigured, capacity.ModeMeasured)
		}
		if cc.TargetUtilisation == 0 {
			cc.TargetUtilisation = capacity.DefaultTarget
		}
		if !(cc.TargetUtilisation >= 0.5 && cc.TargetUtilisation <= 1) {
			return nil, fmt.Errorf("connector %q: target_utilisation: 0.5 to 1, or 0 for %g", c.ID, capacity.DefaultTarget)
		}
		if cc.UnsentBuffer == 0 {
			cc.UnsentBuffer = defaultUnsentBuffer
		}
		if cc.ReachHeadroom == 0 {
			cc.ReachHeadroom = defaultReachHeadroom
		}
		if cc.CreditHoldMinutes == 0 {
			cc.CreditHoldMinutes = defaultCreditHoldMinutes
		}
		if len(c.KeySHA256) == 0 {
			return nil, fmt.Errorf("connector %q has no key_sha256", c.ID)
		}
		for _, h := range c.KeySHA256 {
			h = strings.ToLower(strings.TrimSpace(h))
			if len(h) != 64 || strings.Trim(h, "0123456789abcdef") != "" {
				return nil, fmt.Errorf("connector %q: key_sha256 entries must be 64 hex characters", c.ID)
			}
			if seen[h] || (projects != nil && projects.byHash[h] != nil) {
				return nil, fmt.Errorf("connector %q: a key hash is listed twice, or is also a project's", c.ID)
			}
			seen[h] = true
			cc.keys = append(cc.keys, h)
		}
		for _, a := range c.AllowFrom {
			p, err := netip.ParsePrefix(a)
			if err != nil {
				addr, aerr := netip.ParseAddr(a)
				if aerr != nil {
					return nil, fmt.Errorf("connector %q: allow_from %q is not an address or prefix", c.ID, a)
				}
				p = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
			}
			cc.allow = append(cc.allow, p.Masked())
		}
		for _, u := range c.NoChatUsers {
			if !protocol.ValidExtID(u) {
				return nil, fmt.Errorf("connector %q: user %q: 1-64 letters, digits, '.', '_', ':' or '-'", c.ID, u)
			}
			cc.noChat[u] = true
		}
		if len(c.Models) > maxConnectorModels {
			return nil, fmt.Errorf("connector %q: models: at most %d", c.ID, maxConnectorModels)
		}
		cc.models = map[string]bool{}
		for _, m := range c.Models {
			if m == "" || len(m) > 128 || strings.TrimSpace(m) != m || strings.ContainsFunc(m, unicode.IsControl) {
				return nil, fmt.Errorf("connector %q: models: %q: 1-128 characters, no surrounding spaces", c.ID, m)
			}
			if cc.models[m] {
				return nil, fmt.Errorf("connector %q: models: %q is listed twice", c.ID, m)
			}
			cc.models[m] = true
		}
		if err := cc.checkTiers(); err != nil {
			return nil, fmt.Errorf("connector %q: pilot_tiers: %w", c.ID, err)
		}
		if a := c.Accounts; a != nil {
			if err := a.check(); err != nil {
				return nil, fmt.Errorf("connector %q: accounts: %w", c.ID, err)
			}
		}
		t.byID[c.ID] = cc
	}
	return t, nil
}

var addressDomainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

func (a *ConnectorAccounts) check() error {
	if n := strings.TrimSpace(a.Name); n == "" || len(n) > 40 || n != a.Name {
		return errors.New("name: 1-40 characters")
	}
	for _, u := range []struct{ field, v string }{{"attach_url", a.AttachURL}, {"key_url", a.KeyURL}, {"terms_url", a.TermsURL}} {
		if u.v == "" && u.field != "attach_url" {
			continue
		}
		p, err := url.Parse(u.v)
		if err != nil || p.Scheme != "https" || p.Host == "" || p.User != nil {
			return fmt.Errorf("%s: an https URL", u.field)
		}
	}
	if len(a.AttachCommand) > 200 || strings.ContainsAny(a.AttachCommand, "\n\r") {
		return errors.New("attach_command: one line, at most 200 characters")
	}
	if !addressDomainRe.MatchString(a.AddressDomain) {
		return errors.New("address_domain: a lower-case domain name")
	}
	return nil
}

// connector returns connector id of the current config, or nil.
func (g *Gateway) connector(id string) *connector {
	if t := g.connCfgs.Load(); t != nil {
		return t.byID[id]
	}
	return nil
}

// connectorFor authenticates a call to connector id's endpoints: its own key, from an allowed
// address. Anything else is answered here.
func (g *Gateway) connectorFor(w http.ResponseWriter, r *http.Request) *connector {
	c := g.connector(r.PathValue("id"))
	h := keyHash(bearer(r))
	ok := false
	if c != nil && bearer(r) != "" {
		for _, k := range c.keys {
			ok = ok || subtle.ConstantTimeCompare([]byte(k), []byte(h)) == 1
		}
	}
	if !ok {
		apiError(w, http.StatusUnauthorized, "unknown connector or key")
		return nil
	}
	if len(c.allow) > 0 {
		addr, aok := g.requestAddr(r)
		if !aok || !slices.ContainsFunc(c.allow, func(p netip.Prefix) bool { return p.Contains(addr) }) {
			g.log.Warn("connector call from an address not in allow_from", "connector", c.ID, "addr", addr)
			apiError(w, http.StatusForbidden, "this connector's key is not accepted from this address")
			return nil
		}
	}
	if g.sci == nil || g.accounts == nil {
		apiError(w, http.StatusServiceUnavailable, "pilots need accounts and the science database")
		return nil
	}
	return c
}

func (g *Gateway) connectorRoutes(rt *routes.Table) {
	// route is the pattern of a connector's call: its method, and its path under /v1/connectors/{id}.
	route := func(method, path string) string { return method + " " + protocol.ConnectorPrefix + "{id}" + path }
	rt.Handle(route("GET", protocol.ConnectorDemandPath), routes.ConnectorKey, g.handleConnectorDemand)
	rt.Handle(route("POST", protocol.ConnectorPilotsPath), routes.ConnectorKey, g.handlePilotCreate)
	rt.Handle(route("GET", protocol.ConnectorPilotsPath), routes.ConnectorKey, g.handlePilotList)
	rt.Handle(route("GET", protocol.ConnectorPilotPath), routes.ConnectorKey, g.handlePilotGet)
	rt.Handle(route("POST", protocol.ConnectorBindPath), routes.ConnectorKey, g.handlePilotBind)
	rt.Handle(route("POST", protocol.ConnectorReportedPath), routes.ConnectorKey, g.handlePilotReported)
	rt.Handle(route("GET", protocol.ConnectorCreditPath), routes.ConnectorKey, g.handlePilotCredit)
	rt.Handle(route("POST", protocol.ConnectorReportedHostPath), routes.ConnectorKey, hostsAPI{g}.reportedHost)
	rt.Handle(route("POST", "/users/{user}/operator-terms"), routes.ConnectorKey, g.handleConnectorTerms) // chatrules.go; no connector here calls it
	rt.Handle(route("GET", protocol.ConnectorRequestsPath), routes.ConnectorKey, g.handleRequestList)
	rt.Handle(route("POST", protocol.ConnectorRequestPath), routes.ConnectorKey, g.handleRequestResult)
	bans := &banNoticeAPI{g: g} // bannotice.go
	rt.Handle(route("GET", protocol.ConnectorBanNoticesPath), routes.ConnectorKey, bans.list)
	rt.Handle(route("POST", protocol.ConnectorBanNoticePath), routes.ConnectorKey, bans.post)
	rt.Handle(route("POST", protocol.ConnectorHostsPath), routes.ConnectorKey, hostsAPI{g}.post) // connector_demand.go
}

const maxConnectorBody = protocol.ConnectorBodyMax

// pilotNow is the pilots' clock (tests set Config.PilotsNow).
func (g *Gateway) pilotNow() time.Time {
	if g.cfg.PilotsNow != nil {
		return g.cfg.PilotsNow()
	}
	return time.Now()
}

func (g *Gateway) handlePilotCreate(w http.ResponseWriter, r *http.Request) {
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	var body protocol.PilotCreateRequest // Chat: for one opted-in user's machines (connector_chat.go)
	if !decodeTaskBody(w, r, maxConnectorBody, &body) {
		return
	}
	now := g.pilotNow()
	if !body.Deadline.After(now) || body.Deadline.Sub(now) > time.Duration(c.MaxDeadlineHours)*time.Hour {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("deadline: an RFC 3339 time in the next %d hours", c.MaxDeadlineHours))
		return
	}
	tier := body.Tier
	switch {
	case len(c.tiers) == 0 && tier != "":
		apiError(w, http.StatusBadRequest, "tier: this connector has no pilot_tiers")
		return
	case tier == "":
		tier = c.largestTier() // a connector from before tiers: its pilots are the largest kind
	default:
		if _, ok := c.tier(tier); !ok {
			names := make([]string, len(c.tiers))
			for i, t := range c.tiers {
				names[i] = t.Name
			}
			apiError(w, http.StatusBadRequest, "tier: one of "+strings.Join(names, ", "))
			return
		}
	}
	var target chatHost
	if body.Chat {
		if i := slices.IndexFunc(c.tiers, func(t PilotTier) bool { return t.Name == tier }); i >= 0 && c.fam[i] != 0 {
			apiError(w, http.StatusBadRequest, "tier: a chat pilot is of the first family's tiers")
			return
		}
		var err error
		if target, err = pickChatHost(g, c, now); err != nil {
			taskError(w, err)
			return
		}
		tier = c.chatTier(target, tier) // the host's card may run a larger tier (connector_chat.go)
	}
	p, cred, err := g.sci.createPilot(c.ID, tier, target.user, target.host, body.Deadline, c.MaxPilots, c.MintPerHour, now)
	if err != nil {
		taskError(w, err)
		return
	}
	g.log.Info("pilot created", "connector", c.ID, "pilot", p.ID, "tier", p.Tier, "chat", p.TargetHost != "", "deadline", p.Deadline)
	writeJSON(w, http.StatusCreated, protocol.NewPilot{Pilot: g.pilotView(p), Credential: cred})
}

func (g *Gateway) handlePilotList(w http.ResponseWriter, r *http.Request) {
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	state := r.URL.Query().Get(protocol.PilotListState)
	if state != "" && !slices.Contains(pilotStates, state) {
		apiError(w, http.StatusBadRequest, "state: "+strings.Join(pilotStates, ", "))
		return
	}
	limit := protocol.PilotListDefault
	if v := r.URL.Query().Get(protocol.PilotListLimit); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > protocol.PilotListMax {
			apiError(w, http.StatusBadRequest, fmt.Sprintf("limit: 1 to %d", protocol.PilotListMax))
			return
		}
		limit = n
	}
	ps, err := g.sci.pilots(c.ID, state, limit)
	if err != nil {
		taskError(w, err)
		return
	}
	out := protocol.PilotList{Pilots: make([]protocol.Pilot, len(ps))}
	for i, p := range ps {
		out.Pilots[i] = g.pilotView(p)
		// Not in the list: 500 reports of up to ReportedHostBodyMax each would outgrow what a connector
		// reads of one answer. GET .../pilots/{pid} has it.
		out.Pilots[i].ReportedHost = nil
	}
	writeJSON(w, http.StatusOK, out)
}

func (g *Gateway) handlePilotGet(w http.ResponseWriter, r *http.Request) {
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	p, err := g.sci.pilot(c.ID, r.PathValue("pid"))
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.PilotAnswer{Pilot: g.pilotView(p)})
}

// pilotView is p as its connector sees it, with what its account is (linked or unclaimed), never which.
func (g *Gateway) pilotView(p *Pilot) protocol.Pilot {
	if p.account != "" && g.accounts != nil {
		p.AccountKind = protocol.PilotAccountLinked
		if a, _, ok := g.accounts.Get(p.account); ok && a.Status == StatusUnclaimed {
			p.AccountKind = protocol.PilotAccountUnclaimed
		}
	}
	return p.Pilot
}

func (g *Gateway) handlePilotBind(w http.ResponseWriter, r *http.Request) {
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	var body protocol.PilotBindRequest
	if !decodeTaskBody(w, r, maxConnectorBody, &body) {
		return
	}
	if !protocol.ValidExtID(body.User) || !protocol.ValidExtID(body.Host) || (body.Team != "" && !protocol.ValidExtID(body.Team)) {
		apiError(w, http.StatusBadRequest, "user and host (team optional): the connector's own ids, 1-64 letters, digits, '.', '_', ':' or '-'")
		return
	}
	pid := r.PathValue("pid")
	p, err := g.sci.pilot(c.ID, pid)
	if err != nil {
		taskError(w, err)
		return
	}
	now := g.pilotNow()
	account := p.account
	g.linkMu.Lock() // no claim moves the user's link between the mapping and the bind
	defer g.linkMu.Unlock()
	if p.State == PilotCreated { // map the user to its account only for a bind that can succeed
		var aerr error
		if account, _, aerr = g.accounts.pilotAccount(c.ID, body.User, now); aerr != nil {
			g.log.Error("pilot bind: accounts file not written", "connector", c.ID, "pilot", pid, "err", aerr)
			taskError(w, terr(http.StatusServiceUnavailable, "accounts unavailable, try again"))
			return
		}
	}
	// Its host or user held (hostholds.go): bound and ended in one write, so its credential is never usable.
	if p, err = bindPilotHeld(g, c, pid, body.User, body.Host, body.Team, account, now); err != nil {
		taskError(w, err)
		return
	}
	if p.TargetHost != "" && (p.User != p.TargetUser || p.Host != p.TargetHost) {
		// The connector did not keep the chat pilot to its target host (a test bridge's target_host
		// does that). It serves chat only if this user's account opted in, as any pilot does.
		g.log.Warn("chat pilot bound to another host than its target", "connector", c.ID, "pilot", pid)
	}
	g.log.Info("pilot bound", "connector", c.ID, "pilot", pid)
	writeJSON(w, http.StatusOK, protocol.PilotAnswer{Pilot: g.pilotView(p)})
}

// reportedHost is POST /v1/connectors/{id}/pilots/{pid}/reported-host: what the connector says about a bound
// pilot's machine (protocol.ReportedHost), reported, not checked, kept for display only (pilots.go). 204. On
// hostsAPI, the other call about the connector's machines, so the Gateway gets no method for it.
func (h hostsAPI) reportedHost(w http.ResponseWriter, r *http.Request) {
	g := h.g
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	var body protocol.ReportedHost
	if !decodeTaskBody(w, r, protocol.ReportedHostBodyMax, &body) {
		return
	}
	if err := g.sci.setReportedHost(c.ID, r.PathValue("pid"), body); err != nil {
		taskError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (g *Gateway) handlePilotReported(w http.ResponseWriter, r *http.Request) {
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	var body protocol.PilotReportRequest
	if !decodeTaskBody(w, r, maxConnectorBody, &body) {
		return
	}
	if !slices.Contains(pilotOutcomes, body.Outcome) {
		apiError(w, http.StatusBadRequest, "outcome: "+strings.Join(pilotOutcomes, ", "))
		return
	}
	pid := r.PathValue("pid")
	p, err := g.sci.pilot(c.ID, pid)
	if err == errNoPilot {
		taskError(w, err)
		return
	}
	if err == nil {
		p, err = g.sci.endPilot(c.ID, pid, "reported: "+body.Outcome, g.pilotNow())
	}
	// Dropped whatever the database said: a reported pilot has exited, and one that failed to end in
	// the record must not keep serving until its deadline. Its own connection says whose it is.
	g.dropPilot(c.ID, pid, "pilot reported")
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.PilotAnswer{Pilot: g.pilotView(p)})
}

func (g *Gateway) handlePilotCredit(w http.ResponseWriter, r *http.Request) {
	c := g.connectorFor(w, r)
	if c == nil {
		return
	}
	p, err := g.sci.pilot(c.ID, r.PathValue("pid"))
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pilotCreditNow(g, p, c.creditHold(), g.pilotNow()))
}
