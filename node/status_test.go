// SPDX-License-Identifier: Apache-2.0
package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/protocol"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// testEngine is a minimal llama-server: /health, and a short stream on completions; hits counts
// completion requests.
func testEngine(t *testing.T, hits *atomic.Int32) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\n")
		io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2}}\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(s.Close)
	return s
}

// fakeGateway accepts one node connection, welcomes it and hands the connection to the test.
// It knows nothing about "paused": it behaves like a gateway from before that field.
func fakeGateway(t *testing.T) (url string, conns chan *websocket.Conn) {
	conns = make(chan *websocket.Conn, 4)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		var hello protocol.Msg
		if read(r.Context(), c, &hello) != nil || hello.Type != protocol.TypeHello {
			return
		}
		b, _ := json.Marshal(protocol.Msg{Type: protocol.TypeWelcome, GatewayID: "fake-gw", Protocol: protocol.LegacyVersion})
		c.Write(r.Context(), websocket.MessageText, b)
		conns <- c
		<-r.Context().Done()
	}))
	t.Cleanup(s.Close)
	return "ws" + strings.TrimPrefix(s.URL, "http"), conns
}

func testConfig(gw, upstream, state string) Config {
	return Config{NodeID: "n1", GatewayURL: gw, Token: "tok", Upstream: upstream, StateFile: state,
		Models:    []protocol.ModelInfo{{Name: "m", Slots: 2, Ctx: 4096}},
		Heartbeat: time.Hour, HealthInterval: 20 * time.Millisecond}
}

// nextOf reads frames until one of the given type arrives.
func nextOf(t *testing.T, c *websocket.Conn, typ string) protocol.Msg {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		var m protocol.Msg
		if err := read(ctx, c, &m); err != nil {
			t.Fatalf("waiting for %s: %v", typ, err)
		}
		if m.Type == typ {
			return m
		}
	}
}

func sendTo(t *testing.T, c *websocket.Conn, m protocol.Msg) {
	t.Helper()
	b, _ := json.Marshal(m)
	if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

// A paused node refuses new requests itself, before touching the engine, so that a gateway
// that does not know "paused" retries them elsewhere; and it tells the gateway at once.
func TestPausedNodeRefusesRequests(t *testing.T) {
	var hits atomic.Int32
	gw, conns := fakeGateway(t)
	a := New(testConfig(gw, testEngine(t, &hits).URL, ""), quietLog())
	runAgent(t, a) // waits for Run in the cleanup, before the temporary dirs go (Windows refuses to remove them while Run writes)
	c := <-conns

	sendTo(t, c, protocol.Msg{Type: protocol.TypeRequest, ReqID: "r1", Body: json.RawMessage(`{"model":"m","messages":[]}`)})
	if d := nextOf(t, c, protocol.TypeDone); d.ReqID != "r1" || hits.Load() != 1 {
		t.Fatalf("unpaused: done %+v, engine hits %d", d, hits.Load())
	}

	a.Pause()
	if hb := nextOf(t, c, protocol.TypeHeartbeat); !hb.Paused {
		t.Fatalf("pause must send a heartbeat with paused=true at once, got %+v", hb)
	}
	sendTo(t, c, protocol.Msg{Type: protocol.TypeRequest, ReqID: "r2", Body: json.RawMessage(`{"model":"m","messages":[]}`)})
	if e := nextOf(t, c, protocol.TypeError); e.ReqID != "r2" || e.Error != ErrPausedMsg {
		t.Fatalf("paused node must answer %q, got %+v", ErrPausedMsg, e)
	}
	if hits.Load() != 1 {
		t.Fatalf("a paused node sent a request to the engine (hits %d)", hits.Load())
	}

	a.Resume()
	if hb := nextOf(t, c, protocol.TypeHeartbeat); hb.Paused {
		t.Fatalf("resume must send a heartbeat with paused=false, got %+v", hb)
	}
	sendTo(t, c, protocol.Msg{Type: protocol.TypeRequest, ReqID: "r3", Body: json.RawMessage(`{"model":"m","messages":[]}`)})
	if d := nextOf(t, c, protocol.TypeDone); d.ReqID != "r3" || hits.Load() != 2 {
		t.Fatalf("resumed: done %+v, engine hits %d", d, hits.Load())
	}
	// The agent counts a request once its done message is sent, so the count may land a
	// moment after the gateway (here the test) has it: wait briefly (flaky in CI, 2026-10-11).
	deadline := time.Now().Add(2 * time.Second)
	st := a.Status()
	for st.Today.Requests != 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		st = a.Status()
	}
	if st.Today.Requests != 2 || st.Today.PromptTokens != 14 || st.Today.CompletionTokens != 4 || st.Total.Requests != 2 {
		t.Fatalf("counters: %+v", st)
	}
}

// The pause switch, counters and events survive a restart of the agent, and a node that
// starts paused says so right after the welcome, before the gateway routes anything to it.
func TestStatePersistsAcrossRestart(t *testing.T) {
	var hits atomic.Int32
	state := filepath.Join(t.TempDir(), "node-state.json")
	gw, conns := fakeGateway(t)
	eng := testEngine(t, &hits)
	a := New(testConfig(gw, eng.URL, state), quietLog())
	a.served(protocol.Usage{PromptTokens: 5, CompletionTokens: 3, DurationMs: 1500})
	a.failed("engine returned 500")
	a.Pause()

	b := New(testConfig(gw, eng.URL, state), quietLog())
	st := b.Status()
	if !st.Paused || st.State != StatePaused || st.Total.Requests != 1 || st.Total.Failed != 1 || st.Total.BusyMs != 1500 ||
		st.Today.CompletionTokens != 3 {
		t.Fatalf("not restored: %+v", st)
	}
	if len(st.Events) < 2 || st.Events[0].Kind != "paused" || st.Events[1].Kind != "request_failed" {
		t.Fatalf("events not restored newest first: %+v", st.Events)
	}
	// Windows has no mode bits: the folder's permissions (set by the installer) protect it.
	if fi, err := os.Stat(state); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode: %v %v", fi.Mode(), err)
	}

	runAgent(t, b) // waits for Run in the cleanup, before the temporary dirs go (Windows refuses to remove them while Run writes)
	c := <-conns
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	var first protocol.Msg
	if err := read(ctx2, c, &first); err != nil || first.Type != protocol.TypeHeartbeat || !first.Paused {
		t.Fatalf("first frame after welcome must be a paused heartbeat, got %+v (%v)", first, err)
	}
}

// Today's counters start over on a new local date; the total does not.
func TestCountersRollOverAtMidnight(t *testing.T) {
	a := New(testConfig("ws://x", "http://x", ""), quietLog())
	day := time.Date(2026, 10, 11, 23, 59, 0, 0, time.Local)
	a.now = func() time.Time { return day }
	a.served(protocol.Usage{CompletionTokens: 10})
	day = day.Add(2 * time.Minute)
	a.served(protocol.Usage{CompletionTokens: 1})
	st := a.Status()
	if st.Day != "2026-10-12" || st.Today.Requests != 1 || st.Today.CompletionTokens != 1 || st.Total.Requests != 2 {
		t.Fatalf("rollover: %+v", st)
	}
}

// Repeated events fold into one entry, and the list is capped.
func TestEventsFoldAndCap(t *testing.T) {
	a := New(testConfig("ws://x", "http://x", ""), quietLog())
	for i := 0; i < 5; i++ {
		a.event("disconnected", "dial: connection refused")
	}
	if ev := a.Status().Events; len(ev) != 1 || ev[0].Count != 5 {
		t.Fatalf("not folded: %+v", ev)
	}
	for i := 0; i < 2*maxEvents; i++ {
		a.event("request_failed", "engine returned 5"+string(rune('0'+i%10))+string(rune('a'+i/10)))
	}
	if n := len(a.Status().Events); n != maxEvents {
		t.Fatalf("events not capped: %d", n)
	}
}

// The engine restart goes through the trigger file only, at most once a minute; without a
// trigger the agent says it cannot.
func TestRestartEngine(t *testing.T) {
	a := New(testConfig("ws://x", "http://x", ""), quietLog())
	if err := a.RestartEngine(); err != ErrRestartUnavailable {
		t.Fatalf("without trigger: %v", err)
	}
	trigger := filepath.Join(t.TempDir(), "restart-engine")
	cfg := testConfig("ws://x", "http://x", "")
	cfg.RestartTrigger = trigger
	a = New(cfg, quietLog())
	if err := a.RestartEngine(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(trigger); err != nil {
		t.Fatalf("trigger not written: %v", err)
	}
	if err := a.RestartEngine(); err != ErrRestartTooSoon {
		t.Fatalf("second restart within a minute: %v", err)
	}
	if !a.Status().CanRestart {
		t.Fatal("CanRestart false with a trigger")
	}
}

// A node action (stop, uninstall) goes through the control trigger as its one word; an unknown action, no
// trigger, or an agent that runs its engine (Windows) refuses.
func TestControlNode(t *testing.T) {
	a := New(testConfig("ws://x", "http://x", ""), quietLog())
	if err := a.ControlNode(NodeStop); err != ErrNoNodeControl || a.Status().CanControl {
		t.Fatalf("without trigger: %v", err)
	}
	trigger := filepath.Join(t.TempDir(), "node-control")
	cfg := testConfig("ws://x", "http://x", "")
	cfg.ControlTrigger = trigger
	a = New(cfg, quietLog())
	if !a.Status().CanControl {
		t.Fatal("CanControl false with a trigger")
	}
	for _, act := range []string{NodeStop, NodeUninstall, NodeUninstallPurge} {
		if err := a.ControlNode(act); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(trigger); string(b) != act+"\n" {
			t.Fatalf("%s: trigger holds %q", act, b)
		}
	}
	os.Remove(trigger)
	for _, bad := range []string{"", "restart", "stop\nuninstall", "uninstall --purge"} {
		if err := a.ControlNode(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if _, err := os.Stat(trigger); err == nil {
		t.Fatal("an unknown action wrote the trigger")
	}
	cfg.EngineControl = &fakeControl{}
	if err := New(cfg, quietLog()).ControlNode(NodeStop); err != ErrNoNodeControl {
		t.Fatalf("an agent that runs its engine: %v", err)
	}
}

// fakeControl records what the agent asks of the engine process it runs.
type fakeControl struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeControl) do(c string) { f.mu.Lock(); f.calls = append(f.calls, c); f.mu.Unlock() }
func (f *fakeControl) Stop()       { f.do("stop") }
func (f *fakeControl) Start()      { f.do("start") }
func (f *fakeControl) Restart()    { f.do("restart") }
func (f *fakeControl) Status() engine.Status {
	return engine.Status{State: engine.StateRunning, PID: 42, Restarts: 1}
}

// An agent that runs its engine (Windows) restarts, stops and starts it itself; one without
// (Linux) refuses stop and start and keeps restarting through systemd's trigger.
func TestEngineControl(t *testing.T) {
	a := New(testConfig("ws://x", "http://x", ""), quietLog())
	if a.StopEngine() != ErrNoEngineControl || a.StartEngine() != ErrNoEngineControl || a.Status().EngineProcess != nil {
		t.Fatal("an agent without an engine control controls an engine")
	}
	ctl := &fakeControl{}
	cfg := testConfig("ws://x", "http://x", "")
	cfg.EngineControl = ctl
	cfg.RestartTrigger = filepath.Join(t.TempDir(), "restart-engine") // not used: the agent restarts it itself
	a = New(cfg, quietLog())
	if err := a.RestartEngine(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.RestartTrigger); err == nil {
		t.Fatal("the agent touched systemd's trigger although it runs the engine")
	}
	if err := a.RestartEngine(); err != ErrRestartTooSoon {
		t.Fatalf("second restart within a minute: %v", err)
	}
	if a.StopEngine() != nil || a.StartEngine() != nil {
		t.Fatal("stop or start refused")
	}
	a.EngineExited(errors.New("exit status 3"), 4*time.Second)
	if want := []string{"restart", "stop", "start"}; !slices.Equal(ctl.calls, want) {
		t.Fatalf("calls %v, want %v", ctl.calls, want)
	}
	st := a.Status()
	if !st.CanRestart || st.EngineProcess == nil || st.EngineProcess.PID != 42 || st.EngineProcess.State != engine.StateRunning {
		t.Fatalf("status %+v", st)
	}
	var kinds []string
	for _, e := range st.Events {
		kinds = append(kinds, e.Kind)
	}
	if want := []string{"engine_exited", "engine_started", "engine_stopped", "restart_requested"}; !slices.Equal(kinds[:4], want) {
		t.Fatalf("events %v, want %v first", kinds, want)
	}
	if st.Events[0].Text != "exit status 3; starting it again in 4s" {
		t.Fatalf("exit event %q", st.Events[0].Text)
	}
}

// The agent reports the release it was built as (scripts/build-release.sh sets Version), not a
// constant: a v0.2.0 node said aisathome-node/0.1.0 (fresh-install test, 2026-10-18).
func TestAgentVersionFollowsBuildVersion(t *testing.T) {
	old := Version
	t.Cleanup(func() { Version = old })
	for _, c := range []struct{ build, want string }{
		{"v0.2.0", "aisathome-node/0.2.0"},
		{"v1.2.3-rc.1", "aisathome-node/1.2.3-rc.1"},
		{"dev-0123456789ab", "aisathome-node/dev-0123456789ab"},
	} {
		Version = c.build
		if got := AgentVersion(); got != c.want {
			t.Errorf("Version %q: AgentVersion() = %q, want %q", c.build, got, c.want)
		}
		a := New(testConfig("ws://127.0.0.1:1", "http://127.0.0.1:1", filepath.Join(t.TempDir(), "state.json")), quietLog())
		if got := a.Status().Agent; got != c.want {
			t.Errorf("Version %q: status shows agent %q, want %q", c.build, got, c.want)
		}
	}
}

// An update hold refuses requests like a pause, tells the gateway at once, is not saved and leaves the
// volunteer's switch as it was.
func TestUpdateHold(t *testing.T) {
	var hits atomic.Int32
	gw, conns := fakeGateway(t)
	state := filepath.Join(t.TempDir(), "state.json")
	a := New(testConfig(gw, testEngine(t, &hits).URL, state), quietLog())
	runAgent(t, a) // waits for Run in the cleanup, before the temporary dirs go (Windows refuses to remove them while Run writes)
	c := <-conns
	a.SetUpdateHold(true)
	if hb := nextOf(t, c, protocol.TypeHeartbeat); !hb.Paused {
		t.Fatalf("hold: heartbeat %+v", hb)
	}
	sendTo(t, c, protocol.Msg{Type: protocol.TypeRequest, ReqID: "r1", Body: json.RawMessage(`{"model":"m","messages":[]}`)})
	if e := nextOf(t, c, protocol.TypeError); e.ReqID != "r1" || e.Code != protocol.CodePaused {
		t.Fatalf("held node answered %+v", e)
	}
	if st := a.Status(); !st.Updating || st.Paused || st.State != StatePaused || a.Paused() {
		t.Fatalf("status %+v", st)
	}
	// A restart while holding starts unpaused: the hold is not saved.
	if b := New(testConfig(gw, "http://127.0.0.1:1", state), quietLog()); b.Paused() || b.Status().Updating {
		t.Fatal("the hold was saved")
	}
	a.SetUpdateHold(false)
	if hb := nextOf(t, c, protocol.TypeHeartbeat); hb.Paused {
		t.Fatalf("hold ended: heartbeat %+v", hb)
	}
	sendTo(t, c, protocol.Msg{Type: protocol.TypeRequest, ReqID: "r2", Body: json.RawMessage(`{"model":"m","messages":[]}`)})
	if d := nextOf(t, c, protocol.TypeDone); d.ReqID != "r2" || hits.Load() != 1 {
		t.Fatalf("after the hold: %+v, hits %d", d, hits.Load())
	}
}
