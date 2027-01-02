// What the bridge reads from and does to the BOINC project: its database (read only), its tools
// (create_work, cancel_jobs, dir_hier_path) and its web RPCs (create_account.php,
// am_get_info.php). The interfaces let the tests stand in for BOINC.
//
// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"context"
	"fmt"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// BOINC's result and work-unit states, from db/boinc_db_types.h in BOINC's source
// (https://github.com/BOINC/boinc/blob/master/db/boinc_db_types.h).
const (
	ServerStateUnsent     = 2 // RESULT_SERVER_STATE_UNSENT
	ServerStateInProgress = 4 // RESULT_SERVER_STATE_IN_PROGRESS
	ServerStateOver       = 5 // RESULT_SERVER_STATE_OVER

	OutcomeSuccess = 1 // RESULT_OUTCOME_SUCCESS
	// RESULT_OUTCOME_CLIENT_ERROR: the host reported the task as failed (it crashed, or was aborted on
	// the host or by the project). The scheduler writes such a result as invalid in the same step.
	OutcomeClientError = 3
	OutcomeNoReply     = 4 // RESULT_OUTCOME_NO_REPLY: the host did not report by the deadline
	OutcomeDidntNeed   = 5 // RESULT_OUTCOME_DIDNT_NEED: cancelled before it was sent
	// RESULT_OUTCOME_CLIENT_DETACHED: the scheduler saw the host's client detach (a new host CPID)
	// while it had the result.
	OutcomeClientDetached = 7

	ValidateStateInit  = 0 // VALIDATE_STATE_INIT: not validated yet
	ValidateStateValid = 1 // VALIDATE_STATE_VALID
	// VALIDATE_STATE_INVALID: the pilot validator marks a result invalid when the gateway withheld
	// its credit (the credit file says "withheld"); BOINC's scheduler marks one invalid when its host
	// reports it as failed (with OutcomeClientError).
	ValidateStateInvalid = 2
	// VALIDATE_STATE_INCONCLUSIVE: a validator pass found no canonical result. The pilot validator
	// never leaves a result here (the bridge runs it only once the credit file is written; see
	// boinc/validator), but a result some other pass left here still gets its file.
	ValidateStateInconclusive = 4

	WUErrorCancelled = 16 // WU_ERROR_CANCELLED
)

// Job is what BOINC holds for one pilot's work unit. A pilot's work unit has exactly one result
// (max_total_results 1 in its input template), so a job is the work unit and that result.
type Job struct {
	// App is the work unit's BOINC app (its tier's).
	App       string
	ErrorMask int
	// HasResult: the transitioner has made the result (it does so shortly after create_work).
	HasResult     bool
	ServerState   int
	Outcome       int
	ValidateState int
	// User, Host and Team are BOINC's ids, set when the result is sent (0 before; Team 0: none).
	User, Host, Team int64
	// Sent is when BOINC sent the result to its host (result.sent_time; zero before).
	Sent time.Time
	// RanBefore: the host ran an earlier task of this app (an earlier result of the app on the host
	// with elapsed time), so the app's model file is most likely on it already. Without it the
	// host's client still has to download the model, which a slow line takes hours for.
	RanBefore bool
	// Claimed: the pilot validator claimed the result (result.opaque 1) before granting its credit.
	// Claimed and still waiting means a run was interrupted between the framework's writes.
	Claimed bool
}

// awaitingValidation: the result succeeded and the validator has not decided on it yet.
func (j Job) awaitingValidation() bool {
	return j.HasResult && j.ServerState == ServerStateOver && j.Outcome == OutcomeSuccess &&
		(j.ValidateState == ValidateStateInit || j.ValidateState == ValidateStateInconclusive)
}

// sent: a host has the work unit (or had it).
func (j Job) sent() bool { return j.HasResult && j.Host != 0 }

// inProgress: a host has the work unit and has not reported it.
func (j Job) inProgress() bool { return j.HasResult && j.ServerState == ServerStateInProgress }

// unsent: no host has taken the work unit yet, and it can still be cancelled as unsent.
func (j Job) unsent() bool {
	return j.ErrorMask == 0 && (!j.HasResult || j.ServerState == ServerStateUnsent)
}

// reported says whether the work unit is done for the gateway, and with which outcome
// (protocol.PilotOutcomes).
func (j Job) reported() (string, bool) {
	if j.HasResult && j.ServerState == ServerStateOver {
		switch j.Outcome {
		case OutcomeSuccess:
			return protocol.OutcomeSuccess, true
		case OutcomeNoReply:
			return protocol.OutcomeExpired, true
		case OutcomeDidntNeed:
			return protocol.OutcomeCancelled, true
		default: // couldn't send, client error, validate error, client detached
			return protocol.OutcomeError, true
		}
	}
	if j.HasResult && j.ServerState == ServerStateInProgress {
		// A host has it, cancelled or not: BOINC tells the client to abort at its next scheduler
		// request, and the result's end is reported then. Until then the pilot may serve.
		return "", false
	}
	if j.ErrorMask&WUErrorCancelled != 0 {
		return protocol.OutcomeCancelled, true
	}
	if j.ErrorMask != 0 {
		return protocol.OutcomeError, true
	}
	return "", false
}

// Store reads the project's database. It never writes: work units are created and cancelled
// through BOINC's tools, and credit reaches BOINC through the validator (or, for a result its host
// never reported or reported as failed, the pilot app's grant program).
type Store interface {
	// Jobs returns the bridge's work units among names (pilot ids), by name. A name with no work
	// unit of the bridge's batch in one of its apps is missing from the map.
	Jobs(ctx context.Context, names []string) (map[string]Job, error)
	// AwaitingCredit returns up to limit of the bridge's work units whose result succeeded and
	// waits for the validator (not validated yet, or inconclusive), in result id order, after the
	// result id afterID: a caller pages through them all.
	AwaitingCredit(ctx context.Context, afterID int64, limit int) ([]Awaiting, error)
	// Unreported returns up to limit of the bridge's results that did not come back as a success and
	// that the grant program may take: their host never reported them (over with no reply by the
	// deadline, or the client detached; not validated yet), or reported them as failed (a client
	// error, which BOINC writes as invalid). Those whose deadline is since or later, in result id
	// order, after the result id afterID: a caller pages through them all.
	Unreported(ctx context.Context, since time.Time, afterID int64, limit int) ([]Unreported, error)
}

// Awaiting is a result that waits for its credit: its id (for paging), its work unit's id and
// name.
type Awaiting struct {
	ResultID      int64
	WorkunitID    int64
	Name          string
	App           string // the work unit's BOINC app, whose validator grants it
	ValidateState int
	Claimed       bool
}

// Unreported is a result its host never reported, or reported as failed: its id, its work unit's id
// and name, its app, the BOINC host and user it was sent to, and whether a grant claimed it
// (result.opaque).
type Unreported struct {
	ResultID   int64
	WorkunitID int64
	Name       string
	App        string
	Host, User int64
	Claimed    bool
	// Failed: the host reported it as failed (a client error), as opposed to never reporting it.
	Failed bool
	// Deadline is the result's report deadline (zero: not known); the bridge looks at it for
	// unreportedWindow after it.
	Deadline time.Time
}

// what names the result's end for the log.
func (u Unreported) what() string {
	if u.Failed {
		return "result failed on its host"
	}
	return "result never reported"
}

// Tools makes and cancels work units with the project's own programs.
type Tools interface {
	// Stage puts an input file into the project's download directory.
	Stage(ctx context.Context, name string, content []byte) error
	// Unstage removes a staged input file that no work unit uses.
	Unstage(ctx context.Context, name string) error
	// CreateWork makes a pilot's work unit, named after the pilot, in the tier's app with its model
	// and the staged credential file. targetHost, if not 0, is the only BOINC host that may get it (a
	// chat pilot's; BOINC's assigned work).
	CreateWork(ctx context.Context, name, credentialFile string, tier Tier, targetHost int64) error
	// Cancel cancels a work unit (its unsent result is not sent).
	Cancel(ctx context.Context, name string) error
	// Validate runs the validator for app on one of its work units, whose credit file is written.
	// It returns the end of the validator's output, for the log when the run did not grant.
	Validate(ctx context.Context, workunitID int64, app string) (string, error)
	// GrantUnreported runs the pilot app's grant program (boinc/validator, pilot_grant_unreported)
	// on one result its host never reported or reported as failed, granting it credit through BOINC's
	// own credit code, only while the result is still host's (the BOINC host the bridge checked the
	// pilot against: BOINC moves a result to another host of the user that reports it late). It
	// returns the end of the program's output, for the log when the run did not grant.
	GrantUnreported(ctx context.Context, resultID, host int64, app string, credit float64) (string, error)
}

// Account is what am_get_info.php says about a BOINC user.
type Account struct {
	ID       int64
	WeakAuth string // the attach-only key, "<id>_<32 hex>"
}

// RPC is the project's stock web RPCs.
type RPC interface {
	// CreateAccount makes a user (create_account.php) and returns its account key. With an address
	// that already has a user and the same password hash, BOINC returns that user's key. consent: the
	// person accepted the project's terms of use; BOINC records it with a new user (the consent table).
	CreateAccount(ctx context.Context, email, passwdHash, userName string, consent bool) (string, error)
	// AccountInfo looks a user up by its account key (am_get_info.php).
	AccountInfo(ctx context.Context, accountKey string) (Account, error)
	// LookupAccount returns the account key of the user with that address and password hash
	// (lookup_account.php): an *RPCError if there is none or the hash is not its password's.
	LookupAccount(ctx context.Context, email, passwdHash string) (string, error)
}

// RPCError is an error BOINC answered (<error_num>), as opposed to a failed call, which is
// worth retrying.
type RPCError struct {
	Num int
	Msg string
}

func (e *RPCError) Error() string { return fmt.Sprintf("BOINC error %d: %s", e.Num, e.Msg) }

// BOINC's error numbers the bridge tells apart, from lib/error_numbers.h in BOINC's source.
// create_account.php answers -1 with a message for a closed project or a wrong invitation code.
const (
	errDBNotFound     = -136 // ERR_DB_NOT_FOUND
	errBadPasswd      = -206 // ERR_BAD_PASSWD
	errDBCantConnect  = -138 // ERR_DB_CANT_CONNECT
	errProjectDown    = -183 // ERR_PROJECT_DOWN
	errBadUserName    = -188 // ERR_BAD_USER_NAME
	errDBNotUnique    = -137 // ERR_DB_NOT_UNIQUE
	errBadEmailAddr   = -205 // ERR_BAD_EMAIL_ADDR
	errNonuniqueEmail = -207 // ERR_NONUNIQUE_EMAIL
	errRequireConsent = -242 // ERR_ACCT_REQUIRE_CONSENT
)
