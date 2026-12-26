// The gateway's connector API, as the bridge uses it (docs/gateway/connectors.md, "Connectors and pilots"): its paths,
// bodies and answers are protocol/connector.go's, the definition the gateway's handlers use too.
//
// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// Gateway calls one connector's endpoints with its key.
type Gateway struct {
	base string // https://host/v1/connectors/<id>
	key  string
	http *http.Client
}

// NewGateway returns a client for connector id at the gateway's base URL.
func NewGateway(base, id, key string) *Gateway {
	return &Gateway{base: strings.TrimRight(base, "/") + protocol.ConnectorPrefix + url.PathEscape(id), key: key,
		http: &http.Client{Timeout: 30 * time.Second, CheckRedirect: noRedirects}}
}

// noRedirects keeps every call where it was sent: a redirect would carry the key, and an answer
// with a password in it, to another URL, perhaps over plain HTTP. The gateway never redirects
// its API, so a 3xx is an error.
func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// APIError is an answer other than 2xx.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("gateway: HTTP %d: %s", e.Status, e.Message) }

// statusOf returns the HTTP status of a gateway error, or 0.
func statusOf(err error) int {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

// The connector API's types (protocol/connector.go), under the names the bridge uses.
type (
	// Demand is GET .../demand: how many pilots to create, per tier when the connector has pilot_tiers
	// (Tiers), and the chat pilots' part (Chat), which the other numbers leave out.
	Demand = protocol.Demand
	// TierDemand is one tier's part of the demand.
	TierDemand = protocol.DemandTier
	// ChatDemand is the chat pilots' part of the demand (absent from a gateway before chat pilots: none):
	// pilots kept for people's requests, each for one host of a user whose account opted in to chat.
	ChatDemand = protocol.DemandChat
	// Pilot is a pilot's record. A chat pilot's TargetHost alone may get its work unit; EndReason is "host
	// held: ..." when the bind found its BOINC host held.
	Pilot = protocol.Pilot
	// Credit is GET .../pilots/{pid}/credit.
	Credit = protocol.PilotCredit
	// Request is one of people's pending requests (GET .../requests).
	Request = protocol.ConnectorRequest
	// Answer is a request's result (POST .../requests/{rid}). Its Password (show_password) is never logged;
	// the gateway shows it to the person once and keeps it nowhere.
	Answer = protocol.RequestAnswer
)

// openStates: every pilot state but ended.
var openStates = protocol.PilotStates()[:len(protocol.PilotStates())-1]

func (g *Gateway) Demand(ctx context.Context) (Demand, error) {
	var d Demand
	return d, g.call(ctx, "GET", protocol.ConnectorDemandPath, nil, &d)
}

// CreatePilot creates a pilot of tier ("" for a connector without pilot_tiers), with chat a chat
// pilot (the gateway picks its target host); the credential is in the answer only.
func (g *Gateway) CreatePilot(ctx context.Context, deadline time.Time, tier string, chat bool) (Pilot, string, error) {
	var out protocol.NewPilot
	body := protocol.PilotCreateRequest{Deadline: deadline.UTC().Truncate(time.Second), Tier: tier, Chat: chat}
	err := g.call(ctx, "POST", protocol.ConnectorPilotsPath, body, &out)
	if err == nil && (out.Pilot.ID == "" || out.Credential == "") {
		err = errors.New("gateway: a pilot without id or credential")
	}
	return out.Pilot, out.Credential, err
}

// Pilots lists the connector's pilots in a state, newest first (at most protocol.PilotListMax).
func (g *Gateway) Pilots(ctx context.Context, state string) ([]Pilot, error) {
	var out protocol.PilotList
	q := url.Values{protocol.PilotListLimit: {strconv.Itoa(protocol.PilotListMax)}, protocol.PilotListState: {state}}
	return out.Pilots, g.call(ctx, "GET", protocol.ConnectorPilotsPath+"?"+q.Encode(), nil, &out)
}

// Bind tells the gateway who runs pilot pid and returns its record: ended at once (end_reason "host
// held: ...") when the gateway holds that BOINC host or user.
func (g *Gateway) Bind(ctx context.Context, pid, user, host, team string) (Pilot, error) {
	var out protocol.PilotAnswer
	err := g.call(ctx, "POST", protocol.ConnectorPath(protocol.ConnectorBindPath, pid), protocol.PilotBindRequest{User: user, Host: host, Team: team}, &out)
	return out.Pilot, err
}

func (g *Gateway) Reported(ctx context.Context, pid, outcome string) error {
	return g.call(ctx, "POST", protocol.ConnectorPath(protocol.ConnectorReportedPath, pid), protocol.PilotReportRequest{Outcome: outcome}, nil)
}

// Pilot returns pilot pid's record (ended ones too): whom it was bound to and what it served.
func (g *Gateway) Pilot(ctx context.Context, pid string) (Pilot, error) {
	var out protocol.PilotAnswer
	err := g.call(ctx, "GET", protocol.ConnectorPath(protocol.ConnectorPilotPath, pid), nil, &out)
	if err == nil && out.Pilot.ID != pid {
		err = fmt.Errorf("gateway: asked for pilot %s, got %q", pid, out.Pilot.ID)
	}
	return out.Pilot, err
}

func (g *Gateway) Credit(ctx context.Context, pid string) (Credit, error) {
	var c Credit
	return c, g.call(ctx, "GET", protocol.ConnectorPath(protocol.ConnectorCreditPath, pid), nil, &c)
}

func (g *Gateway) Requests(ctx context.Context) ([]Request, error) {
	var out protocol.RequestList
	return out.Requests, g.call(ctx, "GET", protocol.ConnectorRequestsPath, nil, &out)
}

func (g *Gateway) Answer(ctx context.Context, rid string, a Answer) error {
	return g.call(ctx, "POST", protocol.ConnectorPath(protocol.ConnectorRequestPath, rid), a, nil)
}

func (g *Gateway) call(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return fmt.Errorf("gateway: %s %s: %w", method, pathOnly(path), err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("gateway: %s %s: %w", method, pathOnly(path), err)
	}
	if resp.StatusCode/100 != 2 {
		var e protocol.ErrorBody
		_ = json.Unmarshal(raw, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return &APIError{Status: resp.StatusCode, Message: msg}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("gateway: %s %s: %w", method, pathOnly(path), err)
		}
	}
	return nil
}

func pathOnly(p string) string {
	p, _, _ = strings.Cut(p, "?")
	return p
}
