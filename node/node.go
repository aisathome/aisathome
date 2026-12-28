// Package node is the AIs@home node agent: it connects outward to a gateway, receives
// requests, runs them on a local OpenAI-compatible engine (llama-server) and streams the
// results back with metered usage.
//
// SPDX-License-Identifier: Apache-2.0
package node

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/protocol"
)

// Version is the release this agent was built as, set at build time by
// scripts/build-release.sh: go build -ldflags "-X github.com/aisathome/aisathome/node.Version=v1.2.3".
// Other builds are "dev".
var Version = "dev"

// AgentVersion names this agent and its version ("aisathome-node/1.2.3") for the gateway's
// hello, the status events and the local UI.
func AgentVersion() string { return "aisathome-node/" + strings.TrimPrefix(Version, "v") }

// Config holds node settings.
type Config struct {
	// NodeID names the node. A token created on the account page ("nt-<id>.<secret>") or a
	// pilot's credential ("pc-<hex>.<secret>") carries the id the gateway assigned, and that id
	// is used; only tokens from the gateway's config need a node_id here.
	NodeID     string `json:"node_id"`
	GatewayURL string `json:"gateway_url"` // ws(s)://host/v1/node/connect
	Token      string `json:"token"`       // node token from the account page (or the operator)
	// TokenGateway is the gateway that issued Token, recorded wherever a token is written (token.env's
	// AISATHOME_TOKEN_GATEWAY, or here beside an inline token). The agent refuses to start when it is
	// missing or not GatewayURL: a token is never sent to another gateway than its issuer (package nodeconf).
	TokenGateway string `json:"token_gateway,omitempty"`
	Upstream     string `json:"upstream"` // local engine, e.g. http://127.0.0.1:8000
	// ExtraFeatures are sent in hello after protocol.Features(): what only this node does
	// (protocol.FeatureAutoUpdate).
	ExtraFeatures []string             `json:"-"`
	Models        []protocol.ModelInfo `json:"models"`
	// UpstreamKey is the engine's API key, sent as a bearer token on every request to it (the BOINC
	// pilot starts llama-server with a key of its own for each run). "" = none. Never written out.
	UpstreamKey string `json:"-"`
	// UpstreamTransport reaches the engine; nil = http.DefaultTransport (TCP). The BOINC pilot on
	// Windows sets one that dials the engine's Unix socket (setup.EngineSettings.Transport).
	UpstreamTransport http.RoundTripper `json:"-"`
	// AfterDone, when set, runs as soon as the gateway has been sent an answer's done message (the
	// BOINC pilot records there that its task served: on Windows the wrapper may kill it at any
	// moment, with no time to do so later). Not when that send failed. It must be quick.
	AfterDone func() `json:"-"`
	// Heartbeat interval; defaults to 10 s.
	Heartbeat time.Duration `json:"-"`
	// HealthInterval is how often the engine's /health is checked; after 3 failures in a
	// row the node leaves the gateway until the engine is healthy again. Default 5 s.
	HealthInterval time.Duration `json:"-"`
	// FirstChunkTimeout and IdleTimeout end a request whose engine stalls: before the first
	// streamed chunk (prefill of a long prompt can take a minute) and between chunks.
	// Defaults 300 s and 120 s.
	FirstChunkTimeout time.Duration `json:"-"`
	IdleTimeout       time.Duration `json:"-"`
	// CancelWait bounds how long a request the gateway cancelled waits for the engine to let go
	// of it before the node ends it (the gateway keeps its slot until then). Default 90 s,
	// below the gateway's own limit (120 s).
	CancelWait time.Duration `json:"-"`
	// RefusedRetry is how long the node waits before it tries again after the gateway refused
	// its protocol version (the volunteer has to update the agent, or the gateway its range).
	// Default 10 min.
	RefusedRetry time.Duration `json:"-"`
	// PingInterval and PingTimeout check that the gateway still answers: a WebSocket ping
	// every PingInterval must get its pong within PingTimeout, or the node drops the
	// connection and reconnects. Without it a connection whose far end went silent but kept
	// the TCP connection open left the node waiting for 16 hours (2026-11-10). Defaults 15 s
	// and 30 s; a negative PingInterval turns the pings off (tests only).
	PingInterval time.Duration `json:"-"`
	PingTimeout  time.Duration `json:"-"`
	// Watchdog is how long the gateway link may stay dead (no message and no pong from the
	// gateway) before the agent exits with an error, for its service manager to restart it.
	// It does not count while the node is paused, while it stays away from the gateway on
	// purpose (engine unhealthy, or waiting after a refusal) or while it stops. Default 5 min;
	// negative turns it off (AISATHOME_WATCHDOG=off).
	Watchdog time.Duration `json:"-"`

	// Local UI and state (see status.go). StateFile keeps the pause switch, counters and
	// events across restarts ("" = memory only). RestartTrigger is a file that a root-owned
	// systemd path unit watches to restart the engine ("" = the agent cannot restart it).
	// Preset is a label for the engine settings, shown in the UI.
	// ControlTrigger is a file that a root-owned systemd path unit watches to stop or uninstall the
	// node (Agent.ControlNode; "" = the agent cannot).
	StateFile      string `json:"state_file,omitempty"`
	RestartTrigger string `json:"restart_trigger,omitempty"`
	ControlTrigger string `json:"control_trigger,omitempty"`
	Preset         string `json:"preset,omitempty"`

	// Engine, when set, makes the agent run llama-server itself, as its child (the Windows
	// node). The Linux installer runs the engine as a systemd unit and leaves it unset.
	Engine *EngineConfig `json:"engine,omitempty"`
	// EngineControl is that engine process, set by the command that starts it; the local UI
	// stops, starts and restarts the engine through it. Nil: the agent does not run the engine.
	EngineControl EngineControl `json:"-"`
}

// Agent is a running node agent.
type Agent struct {
	cfg    Config
	log    *slog.Logger
	client *http.Client

	mu       sync.Mutex
	cancels  map[string]context.CancelCauseFunc
	upstream int // requests whose engine request is still open

	// Local status (status.go), guarded by mu.
	ps          persisted // saved to cfg.StateFile
	connected   bool
	gatewayID   string
	connectedAt time.Time
	refused     string              // the gateway's reason when it last refused this node's protocol version; "" once connected
	rejected    string              // the gateway's reason when it last refused the token or the hello; "" once connected
	leave       func()              // ends the current session at once; nil while disconnected
	closer      func(reason string) // closes the current session with a reason; nil while disconnected
	left        bool                // Leave was called: Run returns instead of reconnecting
	held        bool                // the engine is stopped on request (StopEngine) until StartEngine or RestartEngine
	engine      string
	// updateHold: the updater asked for no new requests (SetUpdateHold); not saved, unlike ps.Paused.
	updateHold  bool
	started     time.Time
	lastRestart time.Time
	push        func() // sends a heartbeat now; nil while disconnected
	now         func() time.Time
	// The watchdog's view (watchdog.go): when the gateway link last proved to work (or a
	// deliberate break ended), and whether the node stays away from the gateway on purpose.
	linkAt time.Time
	away   bool
	// self: what the gateway knows of this node without an account (anon.go); nil for an account's node,
	// or until the gateway answered.
	self     *protocol.NodeSelf
	selfKick chan struct{} // watchSelf asks at once (kickSelf)

	saveMu     sync.Mutex
	saveFailed bool
}

// New creates an agent.
func New(cfg Config, log *slog.Logger) *Agent {
	if cfg.Heartbeat == 0 {
		cfg.Heartbeat = 10 * time.Second
	}
	if cfg.HealthInterval == 0 {
		cfg.HealthInterval = 5 * time.Second
	}
	if cfg.FirstChunkTimeout == 0 {
		cfg.FirstChunkTimeout = 300 * time.Second
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = 120 * time.Second
	}
	if cfg.CancelWait == 0 {
		cfg.CancelWait = 90 * time.Second
	}
	if cfg.RefusedRetry == 0 {
		cfg.RefusedRetry = 10 * time.Minute
	}
	if cfg.PingInterval == 0 {
		cfg.PingInterval = 15 * time.Second
	}
	if cfg.PingTimeout == 0 {
		cfg.PingTimeout = 30 * time.Second
	}
	if cfg.Watchdog == 0 {
		cfg.Watchdog = DefaultWatchdog
	}
	id, ok := TokenNodeID(cfg.Token)
	if !ok {
		id, ok = PilotNodeID(cfg.Token)
	}
	if ok && cfg.NodeID != id {
		if cfg.NodeID != "" {
			log.Warn("the node token belongs to another node id than node_id in the config; using the token's", "node", id)
		}
		cfg.NodeID = id
	}
	a := &Agent{cfg: cfg, log: log, client: &http.Client{Transport: cfg.UpstreamTransport}, cancels: map[string]context.CancelCauseFunc{}, selfKick: make(chan struct{}, 1),
		engine: EngineUnknown, now: time.Now}
	a.started = a.now()
	a.load()
	if a.ps.Paused {
		log.Info("starting paused (resume in the local UI)")
	}
	return a
}

// PilotNodeID returns the node id carried by a pilot's credential: "pc-<12 hex>.<secret>", whose
// node id is the pilot's, "p-" and those 12 hex digits (protocol.SplitPilotCredential; the secret is
// not checked).
func PilotNodeID(cred string) (string, bool) {
	id, _, ok := protocol.SplitPilotCredential(cred)
	return id, ok
}

// IssuedPilotCredential reports whether cred has exactly the form the gateway issues a pilot
// (protocol.NewPilotCredential): "pc-", 12 lowercase hex digits, ".", and 43 base64url
// characters (32 random bytes, no padding). The BOINC pilot refuses anything else before it dials:
// its credential is a file the work unit brings, and no other content may reach an Authorization
// header.
func IssuedPilotCredential(cred string) bool {
	_, ok := protocol.IssuedPilotCredentialID(cred)
	return ok
}

// IssuedTokenNodeID returns the node id of a token that has exactly the form the gateway issues
// (protocol.NewNodeToken): "nt-n-" and 8 lowercase hex digits, ".", and 43 base64url
// characters (32 random bytes, no padding). Anything else is refused: a token handed over by a
// gateway is written into systemd's EnvironmentFile (token.env), where a newline, a space or a
// quote would change what the service gets.
func IssuedTokenNodeID(token string) (string, bool) {
	id, ok := protocol.IssuedNodeTokenID(token)
	if !ok || protocol.AnonNodeID(id) {
		return "", false
	}
	return id, true
}

// IssuedAnonTokenNodeID is IssuedTokenNodeID for a node without an account's token, as the gateway
// issues it on registration: "nt-a-" and 8 lowercase hex digits, ".", and 43 base64url characters.
func IssuedAnonTokenNodeID(token string) (string, bool) {
	id, ok := protocol.IssuedNodeTokenID(token)
	if !ok || !protocol.AnonNodeID(id) {
		return "", false
	}
	return id, true
}

// IssuedAnyTokenNodeID accepts either issued form (IssuedTokenNodeID, IssuedAnonTokenNodeID): what may
// be written into token.env.
func IssuedAnyTokenNodeID(token string) (string, bool) { return protocol.IssuedNodeTokenID(token) }

// IssuedTokenSecretLen is the length of the secret in a gateway-issued node token: 32 bytes in
// unpadded base64url.
const IssuedTokenSecretLen = protocol.SecretLen

// TokenNodeID returns the node id carried by a token from the account page:
// "nt-<id>.<secret>", where the id is "n-" and 8 hex digits; or, for a node without an account
// (registered by the installer, science only), "a-" and 8 hex digits (protocol.NodeTokenID; the
// secret is not checked).
func TokenNodeID(token string) (string, bool) { return protocol.NodeTokenID(token) }

// Anonymous reports whether token is a node without an account's (its id is "a-<8 hex>"): it serves
// science only, earns no credit, and `aisathome-node link` moves it to an account.
func Anonymous(token string) bool {
	id, ok := TokenNodeID(token)
	return ok && protocol.AnonNodeID(id)
}

// Run connects to the gateway and serves until ctx is cancelled, reconnecting with backoff.
// It also returns, with a *LinkDeadError, when the watchdog finds the gateway link dead for
// longer than Config.Watchdog (watchdog.go).
func (a *Agent) Run(ctx context.Context) error {
	a.event("started", AgentVersion())
	sctx, stop := context.WithCancel(ctx)
	defer stop()
	go a.watchSelf(sctx) // a node without an account: its state at the gateway, for the local page (anon.go)
	return a.watch(ctx, a.serve)
}

// serve is Run's reconnect loop.
func (a *Agent) serve(ctx context.Context) error {
	backoff := time.Second
	for {
		if a.hasLeft() {
			return nil
		}
		// Only offer capacity while the engine answers: a hung engine (e.g. after a CUDA
		// fault, 2026-10-09) must not keep receiving requests through the gateway.
		if err := a.waitHealthy(ctx); err != nil {
			return err
		}
		start := time.Now()
		err := a.session(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if a.hasLeft() {
			return nil
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second // the session was healthy; start over
		}
		// Jitter (±20%) so many nodes do not reconnect in lockstep after a gateway restart.
		wait := time.Duration(float64(backoff) * (0.8 + 0.4*rand.Float64()))
		var refused *RefusedError
		if errors.As(err, &refused) {
			wait = a.cfg.RefusedRetry
			a.setAway(true) // a restart would not help: the agent or the gateway must change
			a.log.Error("the gateway refused this node agent's protocol version",
				"reason", refused.Reason, "protocol", protocol.Version, "agent", AgentVersion(), "retry_in", wait)
			a.mu.Lock()
			a.refused = refused.Reason
			a.eventLocked("refused", refused.Reason)
			a.mu.Unlock()
			a.save()
		} else {
			a.log.Warn("disconnected from gateway, reconnecting", "err", err, "in", wait)
			a.event("disconnected", errText(err))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		a.setAway(false)
		// Capped at 15 s: after an outage a node is back within seconds of the gateway
		// (a 1-minute cap kept nodes away for up to a minute on 2026-10-08).
		if backoff < 15*time.Second {
			backoff = min(backoff*2, 15*time.Second)
		}
	}
}

// healthy reports whether the engine answers /health with 200 within 3 s. An engine the agent
// runs and that is stopped on request is never healthy (whatever else answers on its port) and
// shows as "stopped", not "unhealthy".
func (a *Agent) healthy(ctx context.Context) bool {
	if a.engineHeld() {
		if ctx.Err() == nil {
			a.setEngine(EngineStopped)
		}
		return false
	}
	// An engine the agent runs counts only while its process runs: when it is waiting to start
	// (e.g. its port is held by another program) whatever answers on the port is not ours, and
	// must not get the node's requests.
	if ctl := a.cfg.EngineControl; ctl != nil && ctl.Status().State != engine.StateRunning {
		if ctx.Err() == nil {
			a.setEngine(EngineUnhealthy)
		}
		return false
	}
	hctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := a.engineRequest(hctx, http.MethodGet, "/health", nil)
	if err != nil {
		return false
	}
	resp, err := a.client.Do(req)
	ok := err == nil && resp.StatusCode == http.StatusOK
	if err == nil {
		resp.Body.Close()
	}
	if ctx.Err() == nil {
		a.setEngine(map[bool]string{true: EngineHealthy, false: EngineUnhealthy}[ok])
	}
	return ok
}

// waitHealthy blocks until the engine is healthy.
func (a *Agent) waitHealthy(ctx context.Context) error {
	logged := false
	for !a.healthy(ctx) {
		if !logged {
			a.setAway(true) // a restart of the agent would not heal the engine
			if a.engineState() == EngineStopped {
				a.log.Info("engine stopped; staying away from the gateway until it runs again")
			} else {
				a.log.Warn("engine not healthy; staying away from the gateway until it is", "upstream", a.cfg.Upstream)
				a.event("engine_unhealthy", "waiting for the engine before connecting")
			}
			logged = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(a.cfg.HealthInterval):
		}
	}
	if logged {
		a.setAway(false)
		a.log.Info("engine healthy again")
		a.event("engine_healthy", "")
	}
	return nil
}

func (a *Agent) session(ctx context.Context) error {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+a.cfg.Token)
	// The handshake (dial, upgrade, hello, welcome) is bounded: a gateway, or something in
	// between, that accepts the connection and then says nothing must not hold the node.
	hctx, hcancel := context.WithTimeout(ctx, handshakeTimeout)
	defer hcancel()
	// The token goes only to the configured address: never in plain text across a network, and never on
	// through a redirect (TokenClient).
	if err := CheckGatewayURL(a.cfg.GatewayURL); err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	c, resp, err := websocket.Dial(hctx, a.cfg.GatewayURL, &websocket.DialOptions{HTTPHeader: h, HTTPClient: TokenClient(0)})
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			// The gateway answered but refused the token: say so on the local page (setup).
			reason := fmt.Sprintf("HTTP %d", resp.StatusCode)
			if resp.Body != nil {
				b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
				if t := cleanReason(string(b)); t != "" {
					reason += ": " + t
				}
			}
			a.setRejected(reason)
		}
		return fmt.Errorf("dial: %w", err)
	}
	defer c.CloseNow()
	c.SetReadLimit(16 << 20)

	var wmu sync.Mutex
	send := func(m protocol.Msg) error {
		b, err := json.Marshal(m)
		if err != nil { // never put an empty frame on the wire
			return err
		}
		wmu.Lock()
		defer wmu.Unlock()
		wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return c.Write(wctx, websocket.MessageText, b)
	}

	if err := send(protocol.Msg{Type: protocol.TypeHello, NodeID: a.cfg.NodeID, Protocol: protocol.LegacyVersion,
		ProtocolVersion: protocol.Version, Agent: AgentVersion(), Models: a.cfg.Models, Features: append(protocol.Features(), a.cfg.ExtraFeatures...)}); err != nil {
		return err
	}
	var welcome protocol.Msg
	if err := read(hctx, c, &welcome); err != nil || welcome.Type != protocol.TypeWelcome {
		var ce websocket.CloseError
		if errors.As(err, &ce) && ce.Code == protocol.CloseUnsupportedProtocol {
			return &RefusedError{Reason: ce.Reason}
		}
		if errors.As(err, &ce) && ce.Code == websocket.StatusPolicyViolation {
			a.setRejected(cleanReason(ce.Reason)) // e.g. "node id is reserved"
		}
		return fmt.Errorf("no welcome from gateway: %v", err)
	}
	hcancel()
	a.linkAlive()
	a.log.Info("connected to gateway", "gateway", welcome.GatewayID, "protocol", welcome.ProtocolVersion)

	// The requests' goroutines: the session ends after them, so Run returns once their last state save is done.
	// Deferred before stop: stop cancels their context first, then this waits.
	var handlers sync.WaitGroup
	defer handlers.Wait()
	sctx, stopCause := context.WithCancelCause(ctx)
	stop := func() { stopCause(nil) }
	defer stop()
	heartbeat := func() error {
		a.mu.Lock()
		m := protocol.Msg{Type: protocol.TypeHeartbeat, Active: len(a.cancels), Paused: a.pausedLocked()}
		a.mu.Unlock()
		return send(m)
	}
	a.mu.Lock()
	if a.held { // Stop engine came during the handshake, before there was a session to leave
		a.mu.Unlock()
		return errEngineStopped
	}
	if a.left { // Leave came during the handshake
		a.mu.Unlock()
		return nil
	}
	a.connected, a.gatewayID, a.connectedAt, a.refused, a.rejected = true, welcome.GatewayID, a.now(), "", ""
	a.push = func() { _ = heartbeat() }
	a.leave = func() { stopCause(errEngineStopped) } // the session's end closes the connection
	a.closer = func(reason string) { c.Close(websocket.StatusGoingAway, reason) }
	a.eventLocked("connected", welcome.GatewayID)
	paused := a.pausedLocked()
	a.mu.Unlock()
	a.kickSelf() // a node without an account: its panel follows the gateway's view of this connection at once
	a.save()
	defer func() {
		a.mu.Lock()
		a.connected, a.push, a.leave, a.closer = false, nil, nil, nil
		a.mu.Unlock()
	}()
	if paused { // tell the gateway before it routes anything here
		if err := heartbeat(); err != nil {
			return err
		}
	}
	go func() { // engine health: leave the gateway after 3 failed checks in a row
		fails := 0
		for {
			select {
			case <-sctx.Done():
				return
			case <-time.After(a.cfg.HealthInterval):
			}
			if a.healthy(sctx) {
				fails = 0
				continue
			}
			if fails++; fails >= 3 && sctx.Err() == nil {
				a.log.Error("engine unhealthy, leaving the gateway", "upstream", a.cfg.Upstream)
				a.event("engine_unhealthy", "3 failed health checks; leaving the gateway")
				c.Close(websocket.StatusGoingAway, "engine unhealthy")
				stop()
				return
			}
		}
	}()
	if a.cfg.PingInterval > 0 {
		go a.ping(sctx, c, stopCause)
	}
	go func() { // heartbeats
		t := time.NewTicker(a.cfg.Heartbeat)
		defer t.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-t.C:
				if heartbeat() != nil {
					stop()
					return
				}
			}
		}
	}()

	for {
		var m protocol.Msg
		if err := read(sctx, c, &m); err != nil {
			if cause := context.Cause(sctx); cause != nil && !errors.Is(cause, context.Canceled) {
				return cause // e.g. no pong: say why rather than "context canceled"
			}
			return err
		}
		a.linkAlive()
		switch m.Type {
		case protocol.TypeRequest:
			a.mu.Lock()
			if a.pausedLocked() { // the gateway did not know yet (or predates "paused"): it retries elsewhere
				a.mu.Unlock()
				go send(protocol.Msg{Type: protocol.TypeError, ReqID: m.ReqID, Error: ErrPausedMsg, Code: protocol.CodePaused})
				continue
			}
			rctx, cancel := context.WithCancelCause(sctx)
			a.cancels[m.ReqID] = cancel
			a.mu.Unlock()
			handlers.Add(1)
			go func(m protocol.Msg) {
				defer handlers.Done()
				defer func() {
					a.mu.Lock()
					delete(a.cancels, m.ReqID)
					a.mu.Unlock()
					cancel(nil)
				}()
				a.handle(sctx, rctx, m, send)
			}(m)
		case protocol.TypeCancel:
			a.mu.Lock()
			if cancel := a.cancels[m.ReqID]; cancel != nil {
				cancel(errCancelled)
			}
			a.mu.Unlock()
		}
	}
}

// Leave ends the agent's gateway connection for good: it closes the session with a close frame
// that carries reason (such as "pilot: sigterm"), waiting at most wait for the close handshake,
// and Run then returns nil instead of reconnecting. Requests still in flight end with the
// connection; pause first and let them finish to drain. Without a session, Run returns as soon
// as it would have reconnected.
func (a *Agent) Leave(reason string, wait time.Duration) {
	a.mu.Lock()
	a.left = true
	closer := a.closer
	a.mu.Unlock()
	if closer == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		closer(reason)
	}()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
}

func (a *Agent) hasLeft() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.left
}

// handshakeTimeout bounds connecting to the gateway, up to its welcome.
const handshakeTimeout = 30 * time.Second

// ping checks that the gateway still answers, until sctx ends. The node only ever learnt of a
// dead link from a failed write, and a write succeeds as long as something still accepts the
// TCP data: a connection whose far end stopped answering without closing left the node
// waiting for the next request for 16 hours (2026-11-10). A pong needs the gateway itself to
// read and answer, so a missing one ends the session with errNoPong as its cause.
func (a *Agent) ping(sctx context.Context, c *websocket.Conn, stop context.CancelCauseFunc) {
	t := time.NewTicker(a.cfg.PingInterval)
	defer t.Stop()
	for {
		select {
		case <-sctx.Done():
			return
		case <-t.C:
		}
		pctx, cancel := context.WithTimeout(sctx, a.cfg.PingTimeout)
		err := c.Ping(pctx)
		cancel()
		if sctx.Err() != nil {
			return
		}
		if err != nil {
			a.log.Warn("the gateway did not answer a ping; reconnecting", "timeout", a.cfg.PingTimeout, "err", err)
			stop(fmt.Errorf("%w within %s", errNoPong, a.cfg.PingTimeout))
			return
		}
		a.linkAlive()
	}
}

// errEngineStopped ends a session when the volunteer stops the engine the agent runs.
var errEngineStopped = errors.New("the engine was stopped from the local UI")

// errNoPong ends a session whose gateway did not answer a ping.
var errNoPong = errors.New("no pong from the gateway")

// RefusedError: the gateway does not accept this agent's protocol version. Reason is the
// gateway's text for the volunteer (untrusted; shown as text only).
type RefusedError struct{ Reason string }

func (e *RefusedError) Error() string { return "refused by the gateway: " + e.Reason }

// errCancelled is the cause of a request the gateway cancelled.
var errCancelled = errors.New("cancelled")

// codedError is an error the node reports with a protocol error code (Msg.Code) and, with
// protocol.CodeEngineStatus, the engine's HTTP status. Its text goes to the gateway unchanged,
// for gateways that read the text.
type codedError struct {
	code   string
	status int
	err    error
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }

func withCode(code string, err error) error { return &codedError{code: code, err: err} }

// errorMsg is the error frame that ends request id with err: its code is err's
// (protocol.CodeInternal if it has none).
func errorMsg(id string, err error) protocol.Msg {
	m := protocol.Msg{Type: protocol.TypeError, ReqID: id, Error: err.Error(), Code: protocol.CodeInternal}
	var ce *codedError
	switch {
	case errors.Is(err, errCancelled):
		m.Code = protocol.CodeCancelled
	case errors.As(err, &ce):
		m.Code, m.Status = ce.code, ce.status
	}
	return m
}

// handle runs one request against the local engine and streams chunks back (session ends with
// the connection). It always ends
// the request with done or error (unless the connection is gone): after a cancel, only once
// the engine has let go of it, so the gateway knows when the slot is free again.
func (a *Agent) handle(session, ctx context.Context, m protocol.Msg, send func(protocol.Msg) error) {
	parent := ctx
	a.mu.Lock()
	a.upstream++
	a.mu.Unlock()
	upstreamDone := sync.OnceFunc(func() { a.mu.Lock(); a.upstream--; a.mu.Unlock() })
	defer upstreamDone()
	fail := func(err error) {
		if context.Cause(parent) == errCancelled {
			upstreamDone()
			a.engineStopped(session)
			err = errCancelled
		}
		_ = send(errorMsg(m.ReqID, err))
		if parent.Err() == nil { // not a cancel by the gateway or the end of the session
			a.failed(err.Error())
		}
	}
	// Stall watchdog, running from the start: cancels the request if the engine sends
	// nothing for too long, before the headers or between chunks.
	ctx, cancelReq := context.WithCancel(ctx)
	defer cancelReq()
	stalled := make(chan struct{})
	alive := make(chan struct{}, 1)
	go func() {
		limit := a.cfg.FirstChunkTimeout
		for {
			select {
			case <-ctx.Done():
				return
			case <-alive:
				limit = a.cfg.IdleTimeout
			case <-time.After(limit):
				close(stalled)
				cancelReq()
				return
			}
		}
	}()
	isStalled := func() bool {
		select {
		case <-stalled:
			return true
		default:
			return false
		}
	}
	req, err := a.engineRequest(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewReader(m.Body))
	if err != nil {
		fail(err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	t0 := time.Now()
	resp, err := a.client.Do(req)
	if err != nil {
		if isStalled() {
			fail(withCode(protocol.CodeEngineStalled, errors.New("engine stalled: no response within the timeout")))
		} else {
			fail(withCode(protocol.CodeEngineUnreachable, fmt.Errorf("engine unreachable: %w", err)))
		}
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var b bytes.Buffer
		b.ReadFrom(resp.Body)
		// Only a category goes back: the engine's response body can quote the prompt, and the
		// gateway must never receive (or log) prompt text in errors.
		if strings.Contains(b.String(), "exceed_context_size_error") || strings.Contains(b.String(), "exceeds the available context") {
			fail(withCode(protocol.CodeContextLengthExceeded, errors.New("context_length_exceeded: the request exceeds this node's context")))
		} else {
			fail(&codedError{code: protocol.CodeEngineStatus, status: resp.StatusCode, err: fmt.Errorf("engine returned %d", resp.StatusCode)})
		}
		return
	}

	var u protocol.Usage
	finished := false
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		select {
		case alive <- struct{}{}:
		default:
		}
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data != "[DONE]" && !json.Valid([]byte(data)) {
			continue // e.g. the half line left when a cancel cuts the engine's stream
		}
		if data == "[DONE]" {
			finished = true
			break
		}
		if hasFinishReason(data) {
			finished = true // a completion marker: the stream did not just stop
		}
		meterChunk([]byte(data), &u)
		if err := send(protocol.Msg{Type: protocol.TypeChunk, ReqID: m.ReqID, Data: json.RawMessage(data)}); err != nil {
			return // gateway gone; the session will reconnect
		}
	}
	if isStalled() {
		fail(withCode(protocol.CodeEngineStalled, errors.New("engine stalled: no output within the timeout")))
		return
	}
	if err := sc.Err(); err != nil {
		fail(fmt.Errorf("reading engine stream: %w", err))
		return
	}
	u.DurationMs = time.Since(t0).Milliseconds()
	if !finished { // a clean EOF without [DONE] or finish_reason is a truncated answer, not a success
		fail(withCode(protocol.CodeEngineStreamEnded, errors.New("engine stream ended before the answer was complete")))
		return
	}
	if send(protocol.Msg{Type: protocol.TypeDone, ReqID: m.ReqID, Usage: &u}) == nil {
		if a.cfg.AfterDone != nil {
			a.cfg.AfterDone()
		}
		a.served(u)
	}
}

// engineStopped waits, at most CancelWait, until the engine works on no more requests than
// this node still has open with it: a cancelled request's HTTP request ends at once, but the
// engine may go on with it for a while. llama-server reports its busy slots at /slots
// (enabled by default); an engine without it counts as stopped once the request has ended.
func (a *Agent) engineStopped(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, a.cfg.CancelWait)
	defer cancel()
	for {
		busy, err := a.engineBusy(ctx)
		if errors.Is(err, errNoSlots) {
			return
		}
		a.mu.Lock()
		open := a.upstream
		a.mu.Unlock()
		if err == nil && busy <= open {
			return
		}
		select {
		case <-ctx.Done():
			a.log.Warn("engine still busy after a cancel; ending the request anyway", "busy_slots", busy, "wait", a.cfg.CancelWait)
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// errNoSlots: the engine has no /slots endpoint (another engine, or llama-server --no-slots).
var errNoSlots = errors.New("engine reports no slots")

// engineBusy returns how many of the engine's slots are processing a request. Another error
// than errNoSlots (a timeout: llama-server answers between batches) means ask again.
func (a *Agent) engineBusy(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := a.engineRequest(ctx, http.MethodGet, "/slots", nil)
	if err != nil {
		return 0, errNoSlots
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented {
		return 0, errNoSlots
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("engine /slots returned %d", resp.StatusCode)
	}
	var slots []struct {
		IsProcessing bool `json:"is_processing"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&slots) != nil {
		return 0, errNoSlots
	}
	busy := 0
	for _, s := range slots {
		if s.IsProcessing {
			busy++
		}
	}
	return busy, nil
}

// engineRequest is a request to the engine at path, with its API key when it has one.
func (a *Agent) engineRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(a.cfg.Upstream, "/")+path, body)
	if err == nil && a.cfg.UpstreamKey != "" {
		req.Header.Set("Authorization", "Bearer "+a.cfg.UpstreamKey)
	}
	return req, err
}

// errText is an error's message, or "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// meterChunk extracts token counts from an OpenAI usage object or llama.cpp timings.
func meterChunk(data []byte, u *protocol.Usage) {
	var c struct {
		Usage *struct {
			PromptTokens        int `json:"prompt_tokens"`
			CompletionTokens    int `json:"completion_tokens"`
			PromptTokensDetails *struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
		Timings *struct {
			CacheN  int `json:"cache_n"`
			PromptN int `json:"prompt_n"`
		} `json:"timings"`
	}
	if json.Unmarshal(data, &c) != nil {
		return
	}
	if c.Usage != nil {
		u.PromptTokens = c.Usage.PromptTokens
		u.CompletionTokens = c.Usage.CompletionTokens
		if c.Usage.PromptTokensDetails != nil {
			u.CachedTokens = c.Usage.PromptTokensDetails.CachedTokens
		}
	}
	if c.Timings != nil && c.Timings.CacheN > 0 {
		u.CachedTokens = c.Timings.CacheN
	}
}

func read(ctx context.Context, c *websocket.Conn, m *protocol.Msg) error {
	_, b, err := c.Read(ctx)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, m)
}

// hasFinishReason reports whether a streamed chunk carries a finish_reason for any choice
// (parsed, so JSON spacing does not matter).
func hasFinishReason(data string) bool {
	var c struct {
		Choices []struct {
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
	}
	if json.Unmarshal([]byte(data), &c) != nil {
		return false
	}
	for _, ch := range c.Choices {
		if ch.FinishReason != nil && *ch.FinishReason != "" {
			return true
		}
	}
	return false
}
