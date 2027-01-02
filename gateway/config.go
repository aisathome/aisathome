// Gateway configuration and node credentials.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/jsonkeys"
)

// Config holds gateway settings. In M1 keys and tokens come from a config file; accounts and
// payments come later.
type Config struct {
	GatewayID  string               `json:"gateway_id"`
	APIKeys    map[string]string    `json:"api_keys"`    // API key → user id (no limits)
	Keys       map[string]KeyInfo   `json:"keys"`        // API key → user and limits
	NodeTokens map[string]NodeToken `json:"node_tokens"` // node token → operator (and node id)
	UsageLog   string               `json:"usage_log"`   // JSONL file, one line per request
	// FrontendAddr is a private listener (e.g. ":8081") for the trusted front end (Open
	// WebUI). Keys with forward_users work only there, never on the public listener, so a
	// leaked front-end key cannot speak for other users. Empty = no front end.
	FrontendAddr string `json:"frontend_addr"`
	// KeysFile holds per-user keys (stored hashed) managed with `aisathome-gateway keys`;
	// changes apply within a few seconds, without a reload. Empty = none.
	KeysFile string `json:"keys_file"`
	// StateDir keeps state that must survive a restart (daily token budgets), so a restart
	// does not hand every key a fresh day. Empty = memory only.
	StateDir string `json:"state_dir"`
	// SiteStatsFile is the site statistics file tools/sitestats writes on the same host (daily
	// aggregates only), read for the funnel card on /account/ops; never written. Empty = the card
	// shows the gateway's own counts only.
	SiteStatsFile string `json:"site_stats_file,omitempty"`
	// Accounts enables GitHub and/or Google sign-in, self-service API keys and the waitlist
	// (see accounts.go).
	Accounts *AccountsConfig `json:"accounts,omitempty"`
	// QueueTimeoutSec is how long a request waits for a free slot, or for a node serving a
	// recently seen model to (re)connect, before failing with 503. Default 30.
	QueueTimeoutSec int `json:"queue_timeout_seconds"`
	// MaxQueued caps the requests waiting at once; more fail at once with 503. Default 64.
	MaxQueued int `json:"max_queued"`
	// MaxNodesPerToken caps simultaneous node connections per node token. Default 8.
	MaxNodesPerToken int `json:"max_nodes_per_token"`
	// MaxNodeCreditPerAccountDay caps the credit the installed nodes of one account (or of one
	// config-token operator) are granted per UTC day (credit.go, creditLedger.grant). 0: the default, that
	// of a connector's max_credit_per_account_day; -1: none.
	MaxNodeCreditPerAccountDay float64 `json:"max_node_credit_per_account_day,omitempty"`
	// NodeHellosPerMinute and NodeHelloBurst limit how often one node token (a config token, an
	// account's node token, a node without an account's token, a pilot's credential: each its own)
	// may connect: a token bucket per token, refilled at NodeHellosPerMinute and holding at most
	// NodeHelloBurst. A connection over it is refused with 429 and Retry-After before it is upgraded,
	// and the node agent tries again with its usual backoff. Defaults: 8 per connection the token may
	// hold (8 × max_nodes_per_token) for both, so 64 and 64 (the reasoning is in New); -1 in either
	// turns the limit off.
	NodeHellosPerMinute int `json:"node_hellos_per_minute"`
	NodeHelloBurst      int `json:"node_hello_burst"`
	// NodeProtocolMin and NodeProtocolMax are the node protocol versions the gateway accepts
	// (protocol.Version; a node that announces none speaks version 1). Others are refused at
	// connect with a message the node shows its volunteer. Defaults: the gateway's own version
	// and the one before it, so the current and the previous node release both work. Max
	// cannot exceed the gateway's own version; raising min retires old nodes.
	NodeProtocolMin int `json:"node_protocol_min"`
	NodeProtocolMax int `json:"node_protocol_max"`
	// DefaultMaxTokens is applied when a request sets no max_tokens/max_completion_tokens,
	// so one request cannot generate (or think) until a volunteer's context is full.
	// Default 16384; -1 disables it.
	DefaultMaxTokens int `json:"default_max_tokens"`
	// MaxMaxTokens caps what a client may request. Default 32768.
	MaxMaxTokens int `json:"max_max_tokens"`
	// FirstChunkTimeoutSec and IdleTimeoutSec end a request whose node stalls (before the
	// first chunk, and between chunks); before any output it is retried on another node.
	// Slightly longer than the node agent's own engine timeouts. Defaults 330 and 150.
	FirstChunkTimeoutSec int `json:"first_chunk_timeout_seconds"`
	IdleTimeoutSec       int `json:"idle_timeout_seconds"`
	// CancelAckTimeoutSec bounds how long a cancelled request keeps its node's slot: the slot
	// is freed when the node ends the request (its engine has stopped), when the node leaves,
	// or after this long (a node that never answers a cancel). Default 120.
	CancelAckTimeoutSec int `json:"cancel_ack_timeout_seconds"`
	// PreemptAfterSec: a chat or agent request that has waited this long for a node stops a
	// science request on a node it could use and takes its slot (preempt.go). Default 1 (was 8
	// until 2026-10-25: a science step takes about 70 s, so waiting longer rarely let it finish and
	// only delayed the person); -1 turns preemption off (0 is the default, as for every setting here).
	PreemptAfterSec int `json:"preempt_after_seconds"`
	// TokenizerFile is the model's tokenizer.json (Qwen3.8's; README "Credit"). With it the
	// gateway counts the tokens of each answer itself, for credit; without it credit uses the
	// node's reported counts, clamped, and the usage log says counted "node".
	TokenizerFile string `json:"tokenizer_file"`
	// TokenizerSHA256, if set, must match the tokenizer file (hex), or the gateway won't start.
	TokenizerSHA256 string `json:"tokenizer_sha256"`
	// Verify sets the answer checks (verify.go): mode observe (default), enforce or off, the
	// speed ceiling and the nodes' default reasoning budget.
	Verify VerifyConfig `json:"verify"`
	// Models sets counting and credit per model, by the name nodes announce (models.go): a credit
	// factor, and whether the gateway or the node counts its tokens. A model not named is counted and
	// credited as without the block.
	Models map[string]ModelSettings `json:"models,omitempty"`
	// HeartbeatTimeout drops nodes that stay silent for longer than this.
	HeartbeatTimeout time.Duration `json:"-"`
	// GuardKnownAddresses are web addresses the guards (internal/guard) count as known (not flagged) in tool
	// calls from nodes even when the request does not name them: "host" (and its subdomains)
	// or "host/path" (that host, the path and below), lower case, no scheme. Absent or null: the
	// built-in list of Lean and Mathlib sources (defaultKnownAddrs); [] turns it off; a list
	// replaces it.
	GuardKnownAddresses []string `json:"guard_known_addresses"`
	// GuardOfficialInstallers are install scripts (internal/guard/official.go) whose download piped into a
	// shell still stops a node's answer but does not hold the node: "host" (and its
	// subdomains) or "host/path" (that path and below), https only, as guard_known_addresses.
	// Absent or null: the built-in list (rustup, uv, ruff, nvm, Deno, Bun, Homebrew, elan, Poetry);
	// [] turns it off (every such answer then holds its node, with guard_hold "hold"); a list replaces it.
	GuardOfficialInstallers []string `json:"guard_official_installers"`
	// GuardHold is what a guard stop does to the node (relay.go, block): "observe" (the default, also
	// when empty) stops the answer only and records that the node would have been held; "hold" also
	// holds the node, withholds its pilot's credit and holds the pilot's connector host or user.
	// Official installers never hold. Any other value is a config error.
	GuardHold string `json:"guard_hold,omitempty"`
	// Projects are operator-run workloads (science) with their own keys, quota
	// and the lowest priority (project.go).
	Projects []Project `json:"projects,omitempty"`
	// ChatRulesOff turns off the chat rule for volunteers' nodes (chatrules.go: the operator terms).
	// It is on by default; off suits only a private gateway of one's own nodes, and tests.
	ChatRulesOff bool `json:"chat_rules_off,omitempty"`
	// TrustedProxies are the reverse proxies whose X-Forwarded-For the gateway believes (addresses or
	// prefixes, "10.89.0.0/24"), besides loopback, which it always believes. A client's address names it
	// for the per-address node limit, email sign-in's limits and connectors' allow_from. Only a proxy
	// that sets the header itself belongs here: any other peer could claim any address.
	TrustedProxies []string `json:"trusted_proxies,omitempty"`
	// NodeReleaseURL is GitHub's API address of the node's latest release
	// (https://api.github.com/repos/aisathome/aisathome/releases/latest): the gateway reads it every
	// 10 minutes, without a token, and serves it at GET /v1/node/release for the website's download
	// block (noderelease.go). Empty = off: that endpoint answers 503 and the site shows its own copy.
	NodeReleaseURL string `json:"node_release_url,omitempty"`
	// Connectors bring machines as pilots (connector.go): BOINC's bridge is the first. They need
	// accounts (pilots serve as accounts' nodes) and a state_dir for their records.
	Connectors []Connector `json:"connectors,omitempty"`
	// ModelCheck is the gateway's model check of nodes (modelcheck.go): secret probe
	// prompts compared with a reference. Absent or not enabled: off.
	ModelCheck *ModelCheckConfig `json:"model_check,omitempty"`
	// HistorySample, if set, replaces how often the number of nodes online is sampled for the
	// daily history (a minute). For tests.
	HistorySample time.Duration `json:"-"`
	// StatsRefresh, if set, replaces how often the leaderboard (a minute) and the BOINC-format
	// exports (an hour) are rebuilt. For tests.
	StatsRefresh time.Duration `json:"-"`
	// PilotLedgerEvery, if set, replaces how often final pilot credit is added to the ledger (a
	// minute; pilot_ledger.go). For tests.
	PilotLedgerEvery time.Duration `json:"-"`
	// KeysFileCheck, if set, replaces how often the keys file and the accounts file are read again
	// and the operator's credit corrections applied (2 seconds; reload.go). For tests.
	KeysFileCheck time.Duration `json:"-"`
	// TasksNow, if set, is the task queue's clock (leases, affinity). For tests.
	TasksNow func() time.Time `json:"-"`
	// LinkNow, if set, is the clock of nodes' links to accounts (nodelink.go: expiry, polls, limits). For tests.
	LinkNow func() time.Time `json:"-"`
	// AnonNow, if set, is the clock of nodes without an account (anon.go: registration limits, retention). For tests.
	AnonNow func() time.Time `json:"-"`
	// Now, if set, is the clock of the day-bucketed counts: how attempts ended (failures.go) and /v1/stats'
	// today (stats.go). A test that reads "today" pins it, so a run across UTC midnight counts on one day. For tests.
	Now func() time.Time `json:"-"`
	// PilotsNow, if set, is the pilots' clock (deadlines, credit hold, caps). For tests.
	PilotsNow func() time.Time `json:"-"`
	// CampaignSweepEvery, if set, replaces how often idle campaigns are looked for (five minutes;
	// campaigns_auto.go). For tests.
	CampaignSweepEvery time.Duration `json:"-"`
	// OperatorTermsVersion, if set, stands in for the operator terms version the code holds
	// (OperatorTermsVersion, chatrules.go), for this gateway and its accounts store. For tests.
	OperatorTermsVersion string `json:"-"`
	// CampaignsPerProject and ResultsPerProject, if above zero, replace how many campaigns (1000)
	// and results (50000) a project may keep (campaigns.go). For tests.
	CampaignsPerProject int `json:"-"`
	ResultsPerProject   int `json:"-"`
}

// ParseConfig reads a config file's JSON. A key that Config has no field for is an error naming
// every such key by its path ("accounts.emial", "keys.*.rmp", "projects[1].daily_tokns"), so a misspelt
// setting never becomes its default without a word. The error is safe to log: a map's keys (API keys
// and node tokens) are written "*", and an unknown key whose name is no setting's, which could be a
// secret at the wrong place, is written by its length only (jsonkeys.Unknown). Removed fields that
// are still accepted (removed.go) are fields, not unknown. A value of the wrong type is reported
// together with the unknown keys, not instead of them.
func ParseConfig(raw []byte) (Config, error) {
	unknown, err := jsonkeys.Unknown(raw, reflect.TypeFor[Config]())
	if err != nil {
		return Config{}, err
	}
	var errs []error
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		errs = append(errs, err)
	}
	if len(unknown) > 0 {
		errs = append(errs, fmt.Errorf("config keys the gateway does not know: %s (check the spelling, or remove them; the pages of docs/gateway/ name every key)",
			strings.Join(unknown, ", ")))
	}
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// NodeToken authorises node connections. In JSON it is either a plain operator id (any
// node id may use the token) or {"operator": "...", "node_id": "..."} to bind it to one node.
type NodeToken struct {
	Operator string `json:"operator"`
	NodeID   string `json:"node_id,omitempty"`
	// LegacyTrust is the removed "trust" (removed.go): accepted and ignored. A config token's node is
	// untrusted, as every node is.
	LegacyTrust string `json:"trust,omitempty"`
	// OperatorTerms is the operator terms version its operator accepted outside the gateway (by mail,
	// say): the chat rules (chatrules.go).
	OperatorTerms string `json:"operator_terms,omitempty"`
}

// UnmarshalJSON accepts both the plain-string and the object form.
func (t *NodeToken) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*t = NodeToken{Operator: s}
		return nil
	}
	type plain NodeToken
	return json.Unmarshal(b, (*plain)(t))
}

// reloadedKeys are the config keys a reload (SIGHUP, Gateway.Reload) applies; every other key is
// read at start only.
var reloadedKeys = map[string]bool{"api_keys": true, "keys": true, "keys_file": true, "node_tokens": true,
	"projects": true, "connectors": true}

// RestartNeeded lists, by JSON key, the settings whose JSON differs between running, the config the
// gateway started with, and next, a config read again: a reload does not apply them, so the
// gateway runs on without them until it is restarted.
func RestartNeeded(running, next Config) []string {
	var keys []string
	a, b := reflect.ValueOf(running), reflect.ValueOf(next)
	for i := 0; i < a.NumField(); i++ {
		f := a.Type().Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "" || name == "-" || reloadedKeys[name] {
			continue
		}
		// As JSON, as the file has them: a field the gateway fills in at start (json:"-", such as a
		// test clock) is not a change in the file.
		x, errX := json.Marshal(a.Field(i).Interface())
		y, errY := json.Marshal(b.Field(i).Interface())
		if errX != nil || errY != nil || !bytes.Equal(x, y) {
			keys = append(keys, name)
		}
	}
	return keys
}
