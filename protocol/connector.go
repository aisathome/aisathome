// The connector API (PROTOCOL.md, "Connector API"), defined once: what a connector (an outside system that
// brings machines to the network in bounded serving sessions, pilots; the BOINC bridge is the first) and the
// gateway say to each other over HTTPS. The gateway's handlers encode these answers and decode these request
// bodies; the bridge sends and decodes the same types.
//
// Every call carries the connector's key (Authorization: Bearer <key>) and goes to ConnectorPrefix, the
// connector's id and one of the paths below. A request body is one JSON object (Content-Type:
// application/json, unknown fields refused) of at most ConnectorBodyMax bytes. An answer other than 2xx is an
// ErrorBody. The gateway never redirects these calls.
//
// Some types keep their fields in alphabetical order (NewPilot, RequestStatus, BanNoticeResult, and the
// request bodies PilotCreateRequest, PilotBindRequest and BanNoticeRequest): both sides wrote them as maps
// before this file, which encoding/json writes sorted, and the order keeps the bytes on the wire as they were.
//
// SPDX-License-Identifier: Apache-2.0
package protocol

import (
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ---------------------------------------------------------------- calls

// ConnectorPrefix, the connector's id (ValidConnectorID) and one of the paths make a call's path. In a path,
// {pid} is a pilot's id (ValidPilotID), {rid} a request's (ValidRequestID) and {user} a user of the
// connector's (ValidExtID); ConnectorPath fills them in.
const (
	ConnectorPrefix = "/v1/connectors/"

	ConnectorDemandPath     = "/demand"                // GET: Demand
	ConnectorPilotsPath     = "/pilots"                // POST PilotCreateRequest: NewPilot (201); GET ?state=&limit=: PilotList
	ConnectorPilotPath      = "/pilots/{pid}"          // GET: PilotAnswer
	ConnectorBindPath       = "/pilots/{pid}/bind"     // POST PilotBindRequest: PilotAnswer
	ConnectorReportedPath   = "/pilots/{pid}/reported" // POST PilotReportRequest: PilotAnswer (the pilot ends)
	ConnectorCreditPath     = "/pilots/{pid}/credit"   // GET: PilotCredit
	ConnectorRequestsPath   = "/requests"              // GET: RequestList
	ConnectorRequestPath    = "/requests/{rid}"        // POST RequestAnswer: RequestResult
	ConnectorBanNoticesPath = "/ban-notices"           // GET: BanNoticeList
	ConnectorBanNoticePath  = "/ban-notices/{user}"    // POST BanNoticeRequest: BanNoticeResult
	ConnectorHostsPath      = "/hosts"                 // POST HostReport: 204

	// ConnectorReportedHostPath: POST ReportedHost, 204 (a gateway before it: 404).
	ConnectorReportedHostPath = "/pilots/{pid}/reported-host"
)

// Limits and the pilot list's query.
const (
	// ConnectorBodyMax bounds a request body, in bytes.
	ConnectorBodyMax = 4 << 10
	// PilotListState and PilotListLimit are GET ConnectorPilotsPath's query parameters: one of the pilot states
	// (none: all), and how many, 1 to PilotListMax (none: PilotListDefault). The list is newest first and has
	// no further pages.
	PilotListState   = "state"
	PilotListLimit   = "limit"
	PilotListDefault = 100
	PilotListMax     = 500
	// RequestListMax: GET ConnectorRequestsPath lists at most this many pending requests, oldest first.
	RequestListMax = 50
)

// ConnectorPath fills in path's {name} parts with args, in order, each escaped as one path segment
// (url.PathEscape). A part without an arg is left as it is.
func ConnectorPath(path string, args ...string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(path, '{')
		j := strings.IndexByte(path, '}')
		if i < 0 || j < i || len(args) == 0 {
			b.WriteString(path)
			return b.String()
		}
		b.WriteString(path[:i])
		b.WriteString(url.PathEscape(args[0]))
		path, args = path[j+1:], args[1:]
	}
}

// ErrorBody is every answer other than 2xx: a message for people and the status's text
// (http.StatusText).
type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail is ErrorBody's error.
type ErrorDetail struct {
	Message string `json:"message"`
	Type    string `json:"type"`
}

// ---------------------------------------------------------------- ids

var (
	connectorIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	extIDRe       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
	tierNameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	attachKeyRe   = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9.:-]{0,63})_([A-Za-z0-9]{16,128})$`)
)

// ValidConnectorID reports whether id can name a connector: 1 to 32 lowercase letters, digits and dashes,
// not starting with a dash.
func ValidConnectorID(id string) bool { return connectorIDRe.MatchString(id) }

// ValidExtID reports whether id can be a connector's own id for a user, host or team (BOINC's are integers):
// 1 to 64 letters, digits, '.', '_', ':' and '-', starting with a letter or digit. Never an email address.
func ValidExtID(id string) bool { return extIDRe.MatchString(id) }

// ValidTierName reports whether name can name a pilot tier (a connector's pilot_tiers): 1 to 32 lowercase
// letters, digits, '_' and '-', starting with a letter or digit.
func ValidTierName(name string) bool { return tierNameRe.MatchString(name) }

// AttachKeyUser returns the user of an attach-only key, "<user>_<secret>" (BOINC's weak account key,
// "<user id>_<32 hex>"): a user of 1 to 64 letters, digits, '.', ':' and '-' (no '_', so the first one
// splits the key), and a secret of 16 to 128 letters and digits.
func AttachKeyUser(key string) (user string, ok bool) {
	m := attachKeyRe.FindStringSubmatch(key)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// A request's id: RequestIDPrefix and RequestIDHexLen lowercase hex digits.
const (
	RequestIDPrefix = "r-"
	RequestIDHexLen = 16
)

// ValidRequestID reports whether id is a request's id.
func ValidRequestID(id string) bool {
	h, ok := strings.CutPrefix(id, RequestIDPrefix)
	return ok && lowerHex(h, RequestIDHexLen)
}

// ---------------------------------------------------------------- pilots

// A pilot's states, in the order it goes through them.
const (
	PilotCreated      = "created"      // no machine yet
	PilotBound        = "bound"        // the connector named the machine's user, host and team
	PilotConnected    = "connected"    // serving now
	PilotDisconnected = "disconnected" // it may come back (a suspended task)
	PilotEnded        = "ended"        // for good: it said so, the connector reported it, or its deadline passed
)

// PilotStates returns the pilot states in order: PilotEnded last, after the states of a pilot that is open.
func PilotStates() []string {
	return []string{PilotCreated, PilotBound, PilotConnected, PilotDisconnected, PilotEnded}
}

// What a connector reports about a pilot's work item (PilotReportRequest.Outcome).
const (
	OutcomeSuccess   = "success"
	OutcomeError     = "error"
	OutcomeCancelled = "cancelled"
	OutcomeExpired   = "expired"
)

// PilotOutcomes returns the outcomes a connector may report.
func PilotOutcomes() []string {
	return []string{OutcomeSuccess, OutcomeError, OutcomeCancelled, OutcomeExpired}
}

// Pilot.AccountKind values: the gateway account a bound pilot serves is a person's (linked) or one its
// connector user's pilots made (unclaimed). Which account it is never shows.
const (
	PilotAccountLinked    = "linked"
	PilotAccountUnclaimed = "unclaimed"
)

// Pilot is a pilot's record. Its credential and its gateway account are never in it.
type Pilot struct {
	ID        string `json:"id"` // PilotIDPrefix and 12 hex digits (ValidPilotID); also the connector's work item's name
	Connector string `json:"connector"`
	Tier      string `json:"tier,omitempty"` // the pilot tier it was created for ("" without tiers)
	// TargetUser and TargetHost: a chat pilot's user and host, which alone may take it ("" for any other).
	TargetUser  string     `json:"target_user,omitempty"`
	TargetHost  string     `json:"target_host,omitempty"`
	State       string     `json:"state"` // PilotCreated, ...
	Deadline    time.Time  `json:"deadline"`
	User        string     `json:"user,omitempty"` // once bound: the connector's user, host and team
	Host        string     `json:"host,omitempty"`
	Team        string     `json:"team,omitempty"`
	AccountKind string     `json:"account,omitempty"` // once bound: PilotAccountLinked or PilotAccountUnclaimed
	Created     time.Time  `json:"created_at"`
	Bound       *time.Time `json:"bound_at"`
	First       *time.Time `json:"first_connected_at"`
	Connected   *time.Time `json:"connected_at"` // its latest connection's start
	Disconn     *time.Time `json:"disconnected_at"`
	Ended       *time.Time `json:"ended_at"`
	CloseReason string     `json:"close_reason"` // its latest connection's ("pilot: idle", ...)
	// EndReason: why it ended ("reported: <outcome>", "deadline", "pilot: time", ...); "host held: <rule>" when
	// the gateway ended it at its bind because it holds that host or user.
	EndReason   string      `json:"end_reason"`
	Connections int64       `json:"connections"`
	ServedSec   int64       `json:"served_seconds"`
	Requests    int64       `json:"requests"` // answers served
	Failed      int64       `json:"failed"`
	SelfServed  int64       `json:"self_served"`
	Tokens      PilotTokens `json:"tokens"`
	Metered     float64     `json:"metered_credit"` // by the credit formula, before the caps
	Credit      float64     `json:"credit"`         // after the caps; final only as PilotCredit says
	Withheld    string      `json:"withheld,omitempty"`
	Agent       string      `json:"agent,omitempty"` // the node software of its latest connection
	// ReportedHost: what its connector said about the machine (POST ConnectorReportedHostPath), cleaned;
	// nil when it said nothing, and always in a PilotList. Reported by the connector, not checked.
	ReportedHost *ReportedHost `json:"reported_host,omitempty"`
}

// PilotTokens are the tokens of a pilot's answers.
type PilotTokens struct {
	Prompt     int `json:"prompt"`     // all prompt tokens, cached included
	Cached     int `json:"cached"`     // of which the same node had just served
	Completion int `json:"completion"` // generated
}

// PilotCreateRequest is the body of POST ConnectorPilotsPath.
type PilotCreateRequest struct {
	// Chat: a chat pilot, for one host of a user whose account opted in to chat; the gateway picks the host
	// (Pilot.TargetHost).
	Chat bool `json:"chat,omitempty"`
	// Deadline: the pilot ends then; RFC 3339, in the future and within the connector's max_deadline_hours.
	Deadline time.Time `json:"deadline"`
	Tier     string    `json:"tier,omitempty"` // one of the connector's pilot tiers; none: the largest
}

// NewPilot is the answer to POST ConnectorPilotsPath (201): the pilot and its credential, given this once.
// Refused with 409 when the connector has max_pilots open pilots (or no host can take a chat pilot), 429
// when it made mint_per_hour in the last hour.
type NewPilot struct {
	Credential string `json:"credential"` // PilotCredentialPrefix, the pilot's 12 hex digits, SecretSep and a secret
	Pilot      Pilot  `json:"pilot"`
}

// PilotList is the answer to GET ConnectorPilotsPath.
type PilotList struct {
	Pilots []Pilot `json:"pilots"`
}

// PilotAnswer is the answer to GET ConnectorPilotPath and to the bind and the report: the pilot as it is now.
type PilotAnswer struct {
	Pilot Pilot `json:"pilot"`
}

// PilotBindRequest is the body of POST ConnectorBindPath: the connector's user, host and team (ValidExtID;
// team may be "") that run a created pilot. The same bind again returns the pilot; another one, or a bind of
// an ended pilot, is a conflict (409). A host or user the gateway holds gets the pilot ended at once.
type PilotBindRequest struct {
	Host string `json:"host"`
	Team string `json:"team"`
	User string `json:"user"`
}

// ReportedHost is the body of POST ConnectorReportedHostPath: what the connector's own records say about the
// machine that runs a bound pilot, its hardware class (BOINC: the host record and the app version the result
// was sent with). It is **reported by the connector, not checked**: the gateway keeps it on the pilot's record
// and shows it, and never lets it choose a pilot's verifiers, limits, routing or credit. Every field is
// optional; the connector sends what it has, once after the bind (an ended pilot that was bound too, a held
// host's), and the latest report stands. 204; a pilot never bound: 409; a gateway before it: 404, which
// changes nothing. Clean bounds and cleans it; both sides apply it, so the body fits ReportedHostBodyMax.
type ReportedHost struct {
	PlanClass  string `json:"plan_class,omitempty"`     // BOINC: the app version's plan class ("cuda_std")
	AppVersion string `json:"app_version,omitempty"`    // BOINC: the app version's number ("113")
	Platform   string `json:"platform,omitempty"`       // BOINC: the app version's platform ("windows_x86_64")
	OS         string `json:"os,omitempty"`             // the OS's name ("Microsoft Windows", "Linux")
	OSVersion  string `json:"os_version,omitempty"`     // its version, as the client gave it
	Client     string `json:"client_version,omitempty"` // the connector's client software (BOINC's, "8.2.4")
	// GPUs: one entry a kind of card (BOINC reports the best card of a type and how many there are).
	GPUs []ReportedGPU `json:"gpus,omitempty"`
}

// ReportedGPU is one kind of card of a ReportedHost.
type ReportedGPU struct {
	Type    string `json:"type,omitempty"`  // "nvidia", "amd", "intel", ...
	Model   string `json:"model,omitempty"` // "NVIDIA GeForce RTX 4060 Ti"
	Count   int    `json:"count,omitempty"`
	VRAMMiB int    `json:"vram_mib,omitempty"`
	Driver  string `json:"driver,omitempty"` // "57260" (NVIDIA's major*100+minor in BOINC)
}

// A ReportedHost's bounds (Clean): each text at most ReportedHostTextMax bytes, at most ReportedHostGPUsMax
// cards, counts and memory in range or left out. A body of one is at most ReportedHostBodyMax bytes (more
// than ConnectorBodyMax, since JSON may escape every character of a text in six).
const (
	ReportedHostTextMax  = 128
	ReportedHostGPUsMax  = 4
	ReportedHostCountMax = 64
	ReportedHostVRAMMax  = 1 << 21 // MiB: 2 TiB
	ReportedHostBodyMax  = 16 << 10
)

// Clean returns h bounded and cleaned: control and format characters (newlines, escapes, bidi and
// zero-width marks) and invalid UTF-8 dropped, spaces trimmed and runs of them made one, each text cut to
// ReportedHostTextMax bytes; the first ReportedHostGPUsMax cards with anything left, and a count or memory
// out of range left out. Nil GPUs when none is left.
func (h ReportedHost) Clean() ReportedHost {
	out := ReportedHost{PlanClass: cleanText(h.PlanClass), AppVersion: cleanText(h.AppVersion), Platform: cleanText(h.Platform),
		OS: cleanText(h.OS), OSVersion: cleanText(h.OSVersion), Client: cleanText(h.Client)}
	for _, g := range h.GPUs {
		if len(out.GPUs) == ReportedHostGPUsMax {
			break
		}
		c := ReportedGPU{Type: cleanText(g.Type), Model: cleanText(g.Model), Driver: cleanText(g.Driver)}
		if g.Count > 0 && g.Count <= ReportedHostCountMax {
			c.Count = g.Count
		}
		if g.VRAMMiB > 0 && g.VRAMMiB <= ReportedHostVRAMMax {
			c.VRAMMiB = g.VRAMMiB
		}
		if c != (ReportedGPU{}) {
			out.GPUs = append(out.GPUs, c)
		}
	}
	return out
}

// Empty says whether h says nothing.
func (h ReportedHost) Empty() bool {
	return h.PlanClass == "" && h.AppVersion == "" && h.Platform == "" && h.OS == "" && h.OSVersion == "" &&
		h.Client == "" && len(h.GPUs) == 0
}

// cleanText is one text of a ReportedHost, cleaned (Clean).
func cleanText(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToValidUTF8(s, "") {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.In(r, unicode.Co, unicode.Cs), r == utf8.RuneError:
			continue
		}
		n := utf8.RuneLen(r)
		if space {
			n++
		}
		if b.Len()+n > ReportedHostTextMax {
			break
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// PilotReportRequest is the body of POST ConnectorReportedPath: the pilot's work item is done, with one of
// PilotOutcomes. The pilot ends (again: no change).
type PilotReportRequest struct {
	Outcome string `json:"outcome"`
}

// PilotCredit is the answer to GET ConnectorCreditPath: the pilot's final credit, or not yet. A pilot's
// credit becomes final its connector's credit hold after its last disconnect, once it has ended.
type PilotCredit struct {
	Pilot   string     `json:"pilot"`
	State   string     `json:"state"`
	Final   bool       `json:"final"`
	FinalAt *time.Time `json:"final_at"` // when it is (or becomes) final; null while the pilot has not ended
	Credit  *float64   `json:"credit"`   // only once final: 0 when withheld
	// Withheld: why the gateway withheld it (a guard held the pilot, the model check failed it, its host is
	// held); "" when it did not.
	Withheld string `json:"withheld,omitempty"`
}

// ---------------------------------------------------------------- demand

// Demand.Pilots counts the open pilots by state (PilotStates but PilotEnded), and these two.
const (
	DemandUnconnected = "unconnected" // bound long ago and never connected: not counted in its state
	DemandOutstanding = "outstanding" // all the open pilots but the unconnected
)

// Demand is the answer to GET ConnectorDemandPath: how many pilots the connector should create now, and which
// unsent ones to cancel (docs/gateway/connectors.md, "Connectors and pilots"). The numbers but Pilots and Chat leave the
// chat pilots out.
type Demand struct {
	Connector    string         `json:"connector"`
	Wanted       int            `json:"pilots_wanted"`
	CancelUnsent int            `json:"cancel_unsent"`
	UnsentBuffer int            `json:"unsent_buffer"`
	Target       int            `json:"target"`
	CappedBy     string         `json:"capped_by,omitempty"` // "max_pilots", "spend" or "" (none)
	MaxPilots    int            `json:"max_pilots"`
	MintLeft     int            `json:"mint_left"` // pilots it may still create this hour
	Pilots       map[string]int `json:"pilots"`    // open pilots by state, DemandUnconnected and DemandOutstanding
	Science      DemandScience  `json:"science"`
	Chat         DemandChat     `json:"chat"`
	// Tiers: with pilot_tiers, each tier's part (the numbers above are their sums); nil without.
	Tiers map[string]DemandTier `json:"tiers,omitempty"`
	At    time.Time             `json:"at"`
}

// DemandTier is one pilot tier's part of the demand.
type DemandTier struct {
	Ctx          int `json:"ctx"`
	Target       int `json:"target"`
	Wanted       int `json:"pilots_wanted"`
	CancelUnsent int `json:"cancel_unsent"`
	Outstanding  int `json:"outstanding"`
	Unsent       int `json:"unsent"`
	Unconnected  int `json:"unconnected"` // not in Outstanding
}

// DemandScience is what the science pilots are wanted for.
type DemandScience struct {
	OpenTasks       int `json:"open_tasks"`
	Workers         int `json:"runner_workers"`
	Waiting         int `json:"runner_workers_waiting"` // of Workers: waiting at their slot gate for a model slot
	Sessions        int `json:"sessions"`               // the sum of min(open tasks, workers)
	SlotsOnline     int `json:"slots_online"`           // GPU slots science may use now, this connector's pilots left out
	SessionsPerSlot int `json:"sessions_per_slot"`      // configured: the connector's sessions_per_slot
	Pilots          int `json:"pilots"`
	// The sessions per slot the demand counts by: SessionsPerSlotMode "configured" (SessionsPerSlot) or
	// "measured" (SessionsPerSlotMeasured × the target utilisation); SessionsPerSlotUsed is the one used,
	// Pilots its pilots. PilotsConfigured and PilotsMeasured are the pilots each mode would want. Absent
	// from a gateway before measured mode.
	SessionsPerSlotMode     string  `json:"sessions_per_slot_mode,omitempty"`
	SessionsPerSlotMeasured float64 `json:"sessions_per_slot_measured,omitempty"`
	SessionsPerSlotUsed     float64 `json:"sessions_per_slot_used,omitempty"`
	PilotsConfigured        int     `json:"pilots_configured"`
	PilotsMeasured          int     `json:"pilots_measured"`
}

// DemandChat is the chat pilots' part: each kept for one host of a user whose account opted in to chat.
type DemandChat struct {
	Enabled     bool     `json:"enabled"` // the connector lets its pilots serve chat (pilots_chat_enabled)
	OptIns      int      `json:"opt_ins"` // accounts whose pilots may serve chat
	Hosts       int      `json:"hosts"`   // their users' hosts that may get a chat pilot
	Headroom    int      `json:"headroom"`
	Pilots      int      `json:"pilots"`      // the chat target, after the caps
	Tier        string   `json:"tier"`        // the tier to ask for them in ("" without tiers); each created one's tier says where to make it
	Outstanding int      `json:"outstanding"` // chat pilots that count toward Pilots
	Wanted      int      `json:"pilots_wanted"`
	Cancel      []string `json:"cancel"` // the unsent chat pilots to cancel
}

// ---------------------------------------------------------------- people's requests

// A request's kinds, its states, and the reason word a refusal may carry.
const (
	RequestCreateLink   = "create_link"   // make a user for the person and answer it and its attach key
	RequestClaim        = "claim"         // find the user of an account key, or of an address and password hash
	RequestShowPassword = "show_password" // answer the password the connector chose for a user it made
	RequestSetEmail     = "set_email"     // no longer made; one left from before may still be listed

	RequestPending  = "pending" // the connector has not answered (the only state it is listed in)
	RequestVerified = "verified"
	RequestDone     = "done"
	RequestFailed   = "failed"

	// ReasonEmailTaken (RequestAnswer.Reason, create_link): the address has a user of the connector already.
	ReasonEmailTaken = "email_taken"
)

// ConnectorRequest is a pending request as its connector sees it: what it needs to carry it out, never the
// account that asked.
type ConnectorRequest struct {
	ID      string    `json:"id"`   // ValidRequestID
	Kind    string    `json:"kind"` // RequestCreateLink, ...
	Created time.Time `json:"created_at"`
	User    string    `json:"user,omitempty"` // set_email, show_password: the connector's user
	// AccountKey (claim): the full account key the person gave. A claim without one has Email and PasswdHash
	// instead: the user's address and password.
	AccountKey string `json:"account_key,omitempty"`
	UserName   string `json:"user_name,omitempty"` // create_link: the display name
	// Email (create_link, set_email): the address to give the user; (claim, show_password) the user's.
	Email string `json:"email,omitempty"`
	// PasswdHash (create_link, claim): MD5 hex of the person's password followed by the lower-case address
	// (BOINC's passwd_hash); create_link without one: the connector picks the password.
	PasswdHash string `json:"passwd_hash,omitempty"`
	OwnEmail   bool   `json:"own_email,omitempty"` // the address is the person's own (else pseudonymous)
	// Consent (create_link): the person accepted the connector's terms of use on the form.
	Consent bool `json:"consent,omitempty"`
	// CreateRequest (show_password): the create_link request that made the user without a chosen password.
	CreateRequest string `json:"create_request,omitempty"`
}

// RequestList is the answer to GET ConnectorRequestsPath.
type RequestList struct {
	Requests []ConnectorRequest `json:"requests"`
}

// RequestAnswer is the body of POST ConnectorRequestPath, the connector's answer to a pending request:
//
//	ok, user, key   create_link: the user it made; claim: the user found; key its attach key ("<user>_<secret>",
//	                AttachKeyUser)
//	ok, password    show_password: the user's password, 8 to 128 printable ASCII characters and no space;
//	                never stored
//	ok              set_email: done
//	error, reason   ok false: why, for the person to read; reason a word the gateway acts on (ReasonEmailTaken)
//
// "ok" is required. The same answer again is accepted; a different one after the first is a conflict (409).
type RequestAnswer struct {
	OK       bool   `json:"ok"`
	User     string `json:"user,omitempty"`
	Key      string `json:"key,omitempty"`
	Password string `json:"password,omitempty"`
	Error    string `json:"error,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// RequestResult is the answer to POST ConnectorRequestPath: the request as it is now.
type RequestResult struct {
	Request RequestStatus `json:"request"`
}

// RequestStatus is a request's state after an answer (RequestPending, ...), and the error the person sees.
type RequestStatus struct {
	Error string `json:"error"`
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	State string `json:"state"`
}

// ---------------------------------------------------------------- ban notices

// BanNotice is a user of an account the gateway's operator banned with a rule, who is to be told once.
type BanNotice struct {
	User     string    `json:"user"`
	BannedAt time.Time `json:"banned_at"`
}

// BanNoticeList is the answer to GET ConnectorBanNoticesPath (no notices while the connector's ban_notices is
// off).
type BanNoticeList struct {
	Notices []BanNotice `json:"notices"`
}

// BanNoticeRequest is the body of POST ConnectorBanNoticePath: the ban's time as the list gave it, and the
// user's address ("" for none; required). No pending notice (settled before, or ban notices off): 404.
type BanNoticeRequest struct {
	BannedAt time.Time `json:"banned_at"`
	Email    string    `json:"email"`
}

// BanNoticeResult is the answer to POST ConnectorBanNoticePath: the mail went out, or why not ("none",
// "invalid", "pseudonymous" or "failed").
type BanNoticeResult struct {
	Reason string `json:"reason,omitempty"`
	Sent   bool   `json:"sent"`
}

// ---------------------------------------------------------------- the machines that ask for work

// HostReport is POST ConnectorHostsPath: what the connector's machines that asked it for work in the last
// WindowMinutes were doing, as counts only (never a host, user or address). Busy hosts run one of the
// connector's pilots; the others are EligibleIdle (one of its pilots could run there) or Ineligible, by
// reason (HostNoNvidiaGPU, ...). A gateway before it answers 404, which changes nothing.
type HostReport struct {
	WindowMinutes int            `json:"window_minutes"`
	Asked         int            `json:"asked"`
	Busy          int            `json:"busy"`
	EligibleIdle  int            `json:"eligible_idle"`
	Ineligible    map[string]int `json:"ineligible"`
}

// The reasons of HostReport.Ineligible the BOINC bridge gives. A key is 1-32 lower-case letters and "_";
// at most HostReasonsMax of them.
const (
	HostNoNvidiaGPU = "no_nvidia_gpu" // no NVIDIA card (nor an AMD GPU, when the project has plan classes for one)
	HostGPUMemory   = "gpu_memory"    // its largest card has less memory than every plan class asks
	HostDriver      = "driver"        // its driver is older than every plan class its card fits asks
	HostPlatform    = "platform"      // no released app version for its platform and the plan classes it fits
	HostBetaOnly    = "beta_only"     // only beta app versions for them
	HostReasonsMax  = 16
)
