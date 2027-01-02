// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"archive/tar"
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ulikunitz/xz"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/protocol"
)

// gateway is a stand-in for the gateway's node endpoint: it welcomes one node at a time,
// records every frame and header it gets and the close reason, and sends requests on demand.
// Tests wait on what it records (until), never on sleeps: the pilot's Run can return before this
// side has read the close frame (seen in CI on 2026-11-18).
type gateway struct {
	srv *httptest.Server

	mu       sync.Mutex
	frames   [][]byte
	headers  []string
	reason   string
	closed   chan struct{} // closed when the node's connection ends, after reason is set
	conn     *websocket.Conn
	ready    chan struct{} // closed once a node is welcomed
	once     sync.Once
	done     map[string]string // request id → how it ended: "done" or "error"
	answered map[string]bool   // request ids the node sent any frame for
	paused   bool
	wake     chan struct{} // closed and replaced whenever a frame arrives
	reqSeen  atomic.Int32
}

func newGateway(t *testing.T) *gateway {
	g := &gateway{closed: make(chan struct{}), ready: make(chan struct{}), done: map[string]string{},
		answered: map[string]bool{}, wake: make(chan struct{})}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		for k, v := range r.Header {
			g.headers = append(g.headers, k+": "+strings.Join(v, ","))
		}
		g.mu.Unlock()
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := r.Context()
		_, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		g.record(b)
		welcome, _ := json.Marshal(protocol.Msg{Type: protocol.TypeWelcome, GatewayID: "gw-test", ProtocolVersion: protocol.Version})
		if c.Write(ctx, websocket.MessageText, welcome) != nil {
			return
		}
		g.mu.Lock()
		g.conn = c
		g.mu.Unlock()
		g.once.Do(func() { close(g.ready) })
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				var ce websocket.CloseError
				g.mu.Lock()
				if errors.As(err, &ce) {
					g.reason = ce.Reason
				}
				g.mu.Unlock()
				select {
				case <-g.closed:
				default:
					close(g.closed)
				}
				return
			}
			g.record(b)
		}
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *gateway) url() string {
	return "ws" + strings.TrimPrefix(g.srv.URL, "http") + "/v1/node/connect"
}

func (g *gateway) record(b []byte) {
	var m protocol.Msg
	json.Unmarshal(b, &m)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.frames = append(g.frames, append([]byte(nil), b...))
	if m.ReqID != "" {
		g.answered[m.ReqID] = true
	}
	switch m.Type {
	case protocol.TypeDone, protocol.TypeError:
		g.done[m.ReqID] = m.Type
	case protocol.TypeHeartbeat:
		if m.Paused {
			g.paused = true
		}
	}
	close(g.wake)
	g.wake = make(chan struct{})
}

// waitFor is how long a test waits for something the pilot should do within milliseconds: long
// enough for a loaded CI runner under -race, and still a failure rather than a hang.
const waitFor = 10 * time.Second

// until waits until cond, called with g.mu held, holds; at most waitFor.
func (g *gateway) until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := testkit.After(waitFor)
	for {
		g.mu.Lock()
		ok, wake := cond(), g.wake
		g.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatalf("waited %s for %s", testkit.D(waitFor), what)
		}
	}
}

// waitAnswered waits until the node answers request id (its first chunk, or an error).
func (g *gateway) waitAnswered(t *testing.T, id string) {
	t.Helper()
	g.until(t, "an answer to request "+id, func() bool { return g.answered[id] })
}

// request sends one chat request to the node.
func (g *gateway) request(t *testing.T, id string) {
	t.Helper()
	g.mu.Lock()
	c := g.conn
	g.mu.Unlock()
	b, _ := json.Marshal(protocol.Msg{Type: protocol.TypeRequest, ReqID: id,
		Body: json.RawMessage(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		t.Errorf("request %s: %v", id, err)
	}
	g.reqSeen.Add(1)
}

// closeReason is the reason in the node's close frame. It waits for the connection to end: the
// node's close handshake completes when this side replies, which is before it returns the
// reason from Read.
func (g *gateway) closeReason(t *testing.T) string {
	t.Helper()
	select {
	case <-g.closed:
	case <-testkit.After(waitFor):
		t.Fatalf("the node's connection did not end within %s", waitFor)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.reason
}

// ended is how request id ended: "done", "error" or "" (not yet).
func (g *gateway) ended(id string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.done[id]
}

func (g *gateway) sawPause() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.paused
}

// wire is everything the gateway received: frames and headers.
func (g *gateway) wire() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var b bytes.Buffer
	for _, h := range g.headers {
		b.WriteString(h + "\n")
	}
	for _, f := range g.frames {
		b.Write(f)
		b.WriteByte('\n')
	}
	return b.String()
}

// fakeEngine stands in for llama-server: it serves /health and a streamed completion on the
// port the pilot chose, taking chunkDelay between its chunks.
type fakeEngine struct {
	port       int
	socket     string // the pilot's Unix socket for it (Windows): listen there instead
	chunks     int
	chunkDelay time.Duration
	failRuns   int    // call onExit this many times right away (an engine that keeps crashing)
	failOutput string // what each of those runs writes to out first
	// startOutput is what the run that serves writes to out before it answers (where it put the model).
	startOutput string
	out         io.Writer // the engine's output, as the pilot gave it
	onExit      func(error, time.Duration)
	stopped     atomic.Bool
	stuck       chan struct{} // when set, Run returns only once it is closed: an engine slow to stop
	loading     atomic.Bool   // /health answers 503, as llama-server does while it loads the model
	// keyFile is the engine's --api-key-file: as llama-server, every request but /health must
	// carry its key, or gets 401 (counted in refused). keyMode and key are the file's mode and
	// content when Run last read it, for the test to read once the pilot has returned.
	keyFile string
	keyMode os.FileMode
	key     string
	refused atomic.Int64
	// stops counts Stop; stoppedAtExit: Stop was asked for inside an onExit of a failed run, so that a
	// supervisor would not start the engine again.
	stops         atomic.Int32
	stoppedAtExit atomic.Bool
}

// Stop is counted; one asked for inside onExit is the supervisor's, read before its restart timer.
func (f *fakeEngine) Stop()    { f.stops.Add(1) }
func (f *fakeEngine) Start()   {}
func (f *fakeEngine) Restart() {}
func (f *fakeEngine) Status() engine.Status {
	return engine.Status{State: engine.StateRunning}
}

func (f *fakeEngine) Run(ctx context.Context) error {
	for i := 0; i < f.failRuns; i++ {
		io.WriteString(f.out, f.failOutput)
		before := f.stops.Load()
		f.onExit(errors.New("exit status 1"), time.Millisecond)
		if f.stops.Load() > before {
			f.stoppedAtExit.Store(true)
		}
	}
	if f.startOutput != "" {
		io.WriteString(f.out, f.startOutput)
	}
	// This run's key, as a process would hold it: a handler of an earlier run can still be
	// running when the pilot starts the engine again, so the handlers do not read f.key.
	key := ""
	if f.keyFile != "" {
		fi, err := os.Stat(f.keyFile)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(f.keyFile)
		if err != nil {
			return err
		}
		key = strings.TrimSpace(string(b))
		f.keyMode, f.key = fi.Mode().Perm(), key
	}
	var l net.Listener
	var err error
	if f.socket != "" {
		l, err = net.Listen("unix", f.socket)
	} else {
		l, err = net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(f.port)))
	}
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key != "" && r.URL.Path != "/health" && r.Header.Get("Authorization") != "Bearer "+key {
			f.refused.Add(1)
			http.Error(w, `{"error":{"code":401,"message":"Invalid API Key","type":"authentication_error"}}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/health":
			if f.loading.Load() {
				http.Error(w, `{"error":"loading model"}`, http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, `{"status":"ok"}`)
			return
		case "/slots":
			http.Error(w, "no slots", http.StatusNotImplemented)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < f.chunks; i++ {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(f.chunkDelay): //nolint:forbidigo // paces the fake engine's stream
			}
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"x\"},\"finish_reason\":null}]}\n\n")
			w.(http.Flusher).Flush()
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	})}
	go srv.Serve(l)
	<-ctx.Done()
	srv.Close()
	if f.stuck != nil {
		<-f.stuck
	}
	f.stopped.Store(true)
	return nil
}

// rig is one pilot run against a gateway and a fake engine, in a BOINC-like slot folder.
type rig struct {
	t    *testing.T
	gw   *gateway
	eng  *fakeEngine
	slot string
	o    Options
	d    Deps
	log  *bytes.Buffer
	logm sync.Mutex
	skew atomic.Int64 // added to the pilot's clock (Deps.Now): jump moves it on
	// The card the pilot sees (Deps.Devices; a 24 GB card), its speed test (40 tokens/s unless
	// speedHook) and how often that ran.
	dev       Device
	speedHook func(ctx context.Context, base string) (setup.Speed, error)
	speedRuns atomic.Int32
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// rigSlot is a new slot folder for a rig. On Windows the engine's Unix socket goes in it, and a
// socket path has at most 107 bytes: a short folder, not t.TempDir's (which names the test).
func rigSlot(t *testing.T) string {
	if runtime.GOOS != "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, gw: newGateway(t), eng: &fakeEngine{chunks: 2, chunkDelay: 5 * time.Millisecond}, slot: rigSlot(t), log: &bytes.Buffer{},
		dev: Device{Name: "CUDA0", Desc: "NVIDIA GeForce RTX 3090", TotalMiB: 24135, FreeMiB: 23800}}
	write := func(name, s string) string {
		p := filepath.Join(r.slot, name)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	r.o = Options{
		Gateway:        r.gw.url(),
		CredentialFile: write("credential", testCred+"\n"),
		Model:          write("model.gguf", "GGUF"),
		LlamaServer:    write("llama-server", "#!/bin/sh\n"),
		IdleExit:       time.Minute, MaxServe: time.Hour,
		Checkpoint:   filepath.Join(r.slot, "pilot_checkpoint"),
		FractionDone: filepath.Join(r.slot, "pilot_fraction"),
		Summary:      filepath.Join(r.slot, "summary.json"),
	}
	r.d = Deps{
		WorkDir: r.slot,
		Log:     slog.New(slog.NewTextHandler(lockedWriter{&r.logm, r.log}, nil)),
		Tick:    10 * time.Millisecond,
		Now:     func() time.Time { return time.Now().Add(time.Duration(r.skew.Load())) },
		NewEngine: func(cmd engine.Command, s setup.EngineSettings, out io.Writer, onExit func(error, time.Duration)) Engine {
			r.eng.port, r.eng.socket, r.eng.onExit, r.eng.keyFile, r.eng.out = s.Port, s.Socket, onExit, s.APIKeyFile, out
			return r.eng
		},
		AgentConfig: func(c *node.Config) {
			c.HealthInterval = 20 * time.Millisecond
			c.Heartbeat = 50 * time.Millisecond
		},
		Devices: func(context.Context, engine.Command) (Device, error) {
			return r.dev, nil
		},
		// Never the machine's own nvidia-smi; the rig's engine has no BUILD-INFO, so nothing asks.
		Driver: func(context.Context) (setup.Driver, error) {
			return setup.Driver{}, errors.New("no nvidia-smi in the tests")
		},
		SpeedTest: func(ctx context.Context, base string) (setup.Speed, error) {
			r.speedRuns.Add(1)
			if r.speedHook != nil {
				return r.speedHook(ctx, base)
			}
			return setup.Speed{TPS: 40, PromptTokens: setup.SpeedPromptTokens, PromptSeconds: 17}, nil
		},
		ShortSpeedTest: func(context.Context, string) (setup.Speed, error) {
			return setup.Speed{TPS: 44, PromptTokens: shortPromptTokens, PromptSeconds: 0.5}, nil
		},
		WatchGPU: func(func() int) (gpuStop, error) { return nil, errors.New("no counters in the tests") },
		// Never the test's real parent (endsWrapper, on Windows).
		endWrapper: func(int) error { return nil },
		// Every tier's file is the rig's small model.gguf.
		ModelPin: func(t setup.Tier) setup.Model {
			t.Model.Size, t.Model.SHA256 = int64(len("GGUF")), sha256Hex("GGUF")
			return t.Model
		},
	}
	return r
}

// jump moves the pilot's clock on by d, so that a time rule fires at a moment the test chose
// rather than after a sleep.
func (r *rig) jump(d time.Duration) { r.skew.Add(int64(d)) }

// run starts the pilot; the result arrives on the channel.
func (r *rig) run(ctx context.Context) <-chan Result {
	ch := make(chan Result, 1)
	go func() { ch <- Run(ctx, r.o, r.d) }()
	return ch
}

func (r *rig) logs() string {
	r.logm.Lock()
	defer r.logm.Unlock()
	return r.log.String()
}

func (r *rig) summary() Summary {
	r.t.Helper()
	var s Summary
	b, err := os.ReadFile(r.o.Summary)
	if err != nil {
		r.t.Fatalf("summary: %v", err)
	}
	if err := json.Unmarshal(b, &s); err != nil {
		r.t.Fatalf("summary %q: %v", b, err)
	}
	return s
}

// wait waits for the pilot's result, for at most d (scaled: testkit.D).
func wait(t *testing.T, ch <-chan Result, d time.Duration) Result {
	t.Helper()
	select {
	case res := <-ch:
		return res
	case <-testkit.After(d):
		t.Fatalf("the pilot did not end within %s", testkit.D(d))
	}
	return Result{}
}

func connected(t *testing.T, g *gateway) {
	t.Helper()
	select {
	case <-g.ready:
	case <-testkit.After(waitFor):
		t.Fatal("the pilot did not connect")
	}
}

// A pilot nobody sends work to ends after the idle time, leaves with "pilot: idle", exits 0
// and says so in its summary.
func TestIdleExit(t *testing.T) {
	r := newRig(t)
	// The idle time counts from the start: it must outlast connecting, or the pilot ends before it
	// connected (400 ms did not, once, on a slow Windows runner).
	r.o.IdleExit = testkit.D(time.Second)
	res := wait(t, r.run(context.Background()), 10*time.Second)
	if res.Reason != ReasonIdle || res.Code != 0 {
		t.Fatalf("result %+v, want idle, 0", res)
	}
	if got := r.gw.closeReason(t); got != "pilot: idle" {
		t.Errorf("close reason %q, want %q", got, "pilot: idle")
	}
	if s := r.summary(); s.Reason != ReasonIdle || !s.Connected || s.Requests != 0 {
		t.Errorf("summary %+v", s)
	}
	if b, _ := os.ReadFile(r.o.FractionDone); strings.TrimSpace(string(b)) != "1.0000" {
		t.Errorf("fraction done %q, want 1.0000 at the end", b)
	}
	if !r.eng.stopped.Load() {
		t.Error("the engine is still running")
	}
}

// Requests keep a pilot alive: it ends only once they stop for the idle time.
func TestRequestsDeferIdleExit(t *testing.T) {
	r := newRig(t)
	// Well above the 100 ms between the requests below, so that one slow gap under load is not idle.
	r.o.IdleExit = testkit.D(time.Second)
	start := time.Now()
	ch := r.run(context.Background())
	connected(t, r.gw)
	var busy time.Duration
	for i := 0; i < 8; i++ {
		r.gw.request(t, "r"+strconv.Itoa(i))
		busy = time.Since(start)
		time.Sleep(100 * time.Millisecond)
	}
	res := wait(t, ch, 10*time.Second)
	if res.Reason != ReasonIdle {
		t.Fatalf("result %+v, want idle", res)
	}
	if took := time.Since(start); took < busy+r.o.IdleExit {
		t.Errorf("ended %s after start, but the last request came at %s: the idle time must count from it", took, busy)
	}
	if s := r.summary(); s.Requests != 8 || s.CompletionTokens != 16 {
		t.Errorf("summary %+v, want 8 requests and 16 completion tokens", s)
	}
}

// At the time limit the pilot pauses (the gateway routes nothing new), lets the request in
// flight finish, then leaves with "pilot: time".
func TestTimeLimitDrains(t *testing.T) {
	r := newRig(t)
	r.eng.chunks, r.eng.chunkDelay = 20, 50*time.Millisecond // about 1 s
	ch := r.run(context.Background())
	connected(t, r.gw)
	r.gw.request(t, "long")
	r.gw.waitAnswered(t, "long")
	r.jump(r.o.MaxServe) // the time limit passes while the request is in flight
	res := wait(t, ch, 15*time.Second)
	if res.Reason != ReasonTime || res.Code != 0 {
		t.Fatalf("result %+v, want time, 0", res)
	}
	if got := r.gw.closeReason(t); got != "pilot: time" { // first: see TestSigtermLetsAnswersFinish
		t.Errorf("close reason %q", got)
	}
	if !r.gw.sawPause() {
		t.Error("the gateway never saw a paused heartbeat")
	}
	if got := r.gw.ended("long"); got != protocol.TypeDone {
		t.Errorf("the request in flight ended with %q before the pilot left, want %q", got, protocol.TypeDone)
	}
}

// SIGTERM (ctx's end) with a request that never finishes: the pilot still leaves with
// "pilot: sigterm" and returns well within the wrapper's 10 s.
func TestSigtermStopsInTime(t *testing.T) {
	r := newRig(t)
	r.eng.chunks, r.eng.chunkDelay = 100000, 50*time.Millisecond
	ctx, sigterm := context.WithCancel(context.Background())
	ch := r.run(ctx)
	connected(t, r.gw)
	r.gw.request(t, "endless")
	r.gw.waitAnswered(t, "endless") // in flight: the stop drains it, briefly
	start := time.Now()
	sigterm()
	res := wait(t, ch, 10*time.Second)
	if took := time.Since(start); took > 8*time.Second {
		t.Errorf("stop took %s, more than the 8 s budget", took)
	}
	if res.Reason != ReasonSigterm || res.Code != 0 {
		t.Fatalf("result %+v, want sigterm, 0", res)
	}
	if got := r.gw.closeReason(t); got != "pilot: sigterm" {
		t.Errorf("close reason %q", got)
	}
	if !r.eng.stopped.Load() {
		t.Error("the engine is still running")
	}
}

// SIGTERM with an answer in flight that takes a few seconds more (BOINC preempted the pilot for
// another project, or the volunteer came back): the pilot pauses at once, so the gateway routes
// nothing new to it and a request already on its way is refused (the gateway retries it
// elsewhere), lets the answer finish, then leaves, all within the 8 s budget.
func TestSigtermLetsAnswersFinish(t *testing.T) {
	r := newRig(t)
	r.eng.chunks, r.eng.chunkDelay = 30, 100*time.Millisecond // about 3 s; the drain is 5.5 s
	ctx, sigterm := context.WithCancel(context.Background())
	ch := r.run(ctx)
	connected(t, r.gw)
	r.gw.request(t, "long")
	r.gw.waitAnswered(t, "long")
	start := time.Now()
	sigterm()
	r.gw.until(t, "a paused heartbeat after SIGTERM", func() bool { return r.gw.paused })
	r.gw.request(t, "late") // on its way before the gateway saw the pause
	r.gw.until(t, "the late request to be refused", func() bool { return r.gw.done["late"] == protocol.TypeError })
	res := wait(t, ch, 10*time.Second)
	if took := time.Since(start); took > DefaultStopBudget {
		t.Errorf("stop took %s, more than the %s budget", took, DefaultStopBudget)
	}
	if res.Reason != ReasonSigterm || res.Code != 0 {
		t.Fatalf("result %+v, want sigterm, 0", res)
	}
	// The close reason first: it waits until the gateway has read all the pilot sent. The pilot
	// can return before that, when a heartbeat falls between its close frame and the reply.
	if got := r.gw.closeReason(t); got != "pilot: sigterm" {
		t.Errorf("close reason %q", got)
	}
	if got := r.gw.ended("long"); got != protocol.TypeDone {
		t.Errorf("the answer in flight ended with %q, want %q: SIGTERM cut it off", got, protocol.TypeDone)
	}
	if s := r.summary(); s.Requests != 1 {
		t.Errorf("summary %+v, want the one answer counted", s)
	}
}

// The drain after SIGTERM fits the wrapper: all of the budget but the reserve for leaving and
// stopping the engine, so 5.5 s of the default 8 s, and a budget raised for a wrapper that waits
// longer gives the answers that much more.
func TestSigtermDrain(t *testing.T) {
	for _, c := range []struct{ budget, want time.Duration }{
		{DefaultStopBudget, 5500 * time.Millisecond},
		{30 * time.Second, 27500 * time.Millisecond},
		{4 * time.Second, 2 * time.Second}, // at least half the budget
	} {
		if got := sigtermDrain(c.budget); got != c.want {
			t.Errorf("sigtermDrain(%s) = %s, want %s", c.budget, got, c.want)
		}
	}
	if MaxStopBudget+2*time.Second > 60*time.Second {
		t.Errorf("MaxStopBudget %s leaves no room under the client's 60 s quit timeout", MaxStopBudget)
	}
}

// A SIGTERM during the drain at the time limit still stops the pilot within the stop budget,
// not after the drain, even with an engine slow to stop: the budget is wall-clock time, however
// far the pilot's clock has moved on.
func TestSigtermDuringDrain(t *testing.T) {
	r := newRig(t)
	r.eng.chunks, r.eng.chunkDelay = 100000, 50*time.Millisecond
	r.eng.stuck = make(chan struct{})
	t.Cleanup(func() { close(r.eng.stuck) })
	r.o.DrainWait, r.o.StopBudget = time.Minute, 4*time.Second
	ctx, sigterm := context.WithCancel(context.Background())
	ch := r.run(ctx)
	connected(t, r.gw)
	r.gw.request(t, "endless")
	r.gw.waitAnswered(t, "endless")
	r.jump(r.o.MaxServe)
	r.gw.until(t, "a paused heartbeat at the time limit", func() bool { return r.gw.paused })
	start := time.Now()
	sigterm()
	res := wait(t, ch, 10*time.Second)
	// The pilot gives the stuck engine the whole budget, then writes its summary and returns.
	if took := time.Since(start); took > r.o.StopBudget+time.Second {
		t.Errorf("stop took %s, more than the %s budget", took, r.o.StopBudget)
	}
	if got := r.gw.closeReason(t); res.Reason != ReasonSigterm || got != "pilot: sigterm" {
		t.Errorf("result %+v, close reason %q; want sigterm", res, got)
	}
}

// A SIGTERM during the long drain at the time limit gives the answer in flight the same drain as
// any SIGTERM: one that finishes within it is not cut off.
func TestSigtermDuringDrainLetsAnswersFinish(t *testing.T) {
	r := newRig(t)
	r.eng.chunks, r.eng.chunkDelay = 20, 100*time.Millisecond // about 2 s, well within the 5.5 s drain
	r.o.DrainWait = time.Minute
	ctx, sigterm := context.WithCancel(context.Background())
	ch := r.run(ctx)
	connected(t, r.gw)
	r.gw.request(t, "long")
	r.gw.waitAnswered(t, "long")
	r.jump(r.o.MaxServe)
	r.gw.until(t, "a paused heartbeat at the time limit", func() bool { return r.gw.paused })
	sigterm()
	res := wait(t, ch, 15*time.Second)
	if res.Reason != ReasonSigterm {
		t.Fatalf("result %+v, want sigterm", res)
	}
	if got := r.gw.closeReason(t); got != "pilot: sigterm" { // first: see TestSigtermLetsAnswersFinish
		t.Errorf("close reason %q", got)
	}
	if got := r.gw.ended("long"); got != protocol.TypeDone {
		t.Errorf("the answer in flight ended with %q, want %q", got, protocol.TypeDone)
	}
}

// When the wrapper dies without a SIGTERM (it was killed), the pilot notices that its parent
// changed and stops as for SIGTERM.
func TestParentGone(t *testing.T) {
	r := newRig(t)
	var gone atomic.Bool
	r.d.Parent = func() int {
		if gone.Load() {
			return 1
		}
		return 4242
	}
	r.eng.chunks, r.eng.chunkDelay = 100000, 50*time.Millisecond
	ch := r.run(context.Background())
	connected(t, r.gw)
	r.gw.request(t, "endless")
	r.gw.waitAnswered(t, "endless")
	start := time.Now()
	gone.Store(true)
	if res := wait(t, ch, 10*time.Second); res.Reason != ReasonSigterm {
		t.Fatalf("result %+v, want sigterm", res)
	}
	// The client killed the wrapper and may give the GPU to another task now: no drain.
	if took := time.Since(start); took > sigtermDrain(DefaultStopBudget) {
		t.Errorf("stop took %s with the wrapper gone; it must not wait for requests in flight", took)
	}
}

// An engine that keeps ending on its own ends the pilot with an error (BOINC reports it).
func TestEngineFailure(t *testing.T) {
	r := newRig(t)
	r.eng.failRuns = engineFailures
	res := wait(t, r.run(context.Background()), 10*time.Second)
	if res.Reason != ReasonEngine || res.Code != 1 {
		t.Fatalf("result %+v, want engine, 1", res)
	}
	if _, err := os.Stat(r.o.Checkpoint + ".served"); err == nil {
		t.Error("a task that served nothing recorded that it served")
	}
	// The summary says why the engine last failed (an engine sandbox that could not be applied,
	// say), not only that it did.
	if s := r.summary(); !strings.Contains(s.Error, "(last: exit status 1)") {
		t.Errorf("summary error %q", s.Error)
	}
}

// An engine that ends before the pilot served: its last lines go to the pilot's log, which BOINC
// uploads (engine.log is deleted with the slot folder), with each path cut to its last element.
func TestEngineFailureLogsItsOutput(t *testing.T) {
	r := newRig(t)
	r.eng.failRuns = engineFailures
	r.eng.failOutput = "load_backend: loaded CUDA backend from C:\\Users\\someone\\BOINC\\ggml-cuda.dll\r\n" +
		"llama_model_load: error loading model: tensor 'blk.0.attn_q.weight' data is not within the file bounds\r\n" +
		"main: exiting due to model loading error\r\n"
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonEngine {
		t.Fatalf("result %+v, want engine", res)
	}
	logs := r.logs()
	if n := strings.Count(logs, `msg="engine output" line="llama_model_load: error loading model: tensor 'blk.0.attn_q.weight' data is not within the file bounds"`); n != engineFailures {
		t.Errorf("the engine's error is in the log %d times, want once per run (%d):\n%s", n, engineFailures, logs)
	}
	if strings.Contains(logs, "someone") || !strings.Contains(logs, `...\\ggml-cuda.dll`) {
		t.Errorf("a path in the engine's output is not cut to its last element:\n%s", logs)
	}
}

// Once the pilot served, the engine's output stays out of its log: it may tell of requests.
func TestEngineOutputAfterServingStaysOutOfTheLog(t *testing.T) {
	r := newRig(t)
	ch := r.run(context.Background())
	connected(t, r.gw)
	for i := 0; i < engineFailures; i++ {
		io.WriteString(r.eng.out, "srv  operator(): got exception: a request's text\n")
		r.eng.onExit(errors.New("exit status 1"), time.Millisecond)
	}
	wait(t, ch, 10*time.Second)
	if logs := r.logs(); strings.Contains(logs, "a request's text") {
		t.Errorf("the engine's output after the pilot connected is in its log:\n%s", logs)
	}
}

// An engine that keeps failing after the pilot served an answer: exit 0, so that BOINC validates
// the result and the served work earns its credit; the close reason still says engine, and the
// task's folder records that it served.
func TestEngineFailureAfterServing(t *testing.T) {
	r := newRig(t)
	ch := r.run(context.Background())
	connected(t, r.gw)
	r.gw.request(t, "one")
	r.gw.until(t, "the answer to end", func() bool { return r.gw.done["one"] == protocol.TypeDone })
	time.Sleep(200 * time.Millisecond) // the agent counts the answer after its last chunk
	for i := 0; i < engineFailures; i++ {
		r.eng.onExit(errors.New(`fork/exec C:\Users\Alice Smith\BOINC\llama-server.exe: not found`), time.Millisecond)
	}
	res := wait(t, ch, 10*time.Second)
	if res.Reason != ReasonEngine || res.Code != 0 {
		t.Fatalf("result %+v, want engine, 0", res)
	}
	if got := r.gw.closeReason(t); got != "pilot: engine" {
		t.Errorf("close reason %q", got)
	}
	if s := r.summary(); s.Reason != ReasonEngine || s.Requests != 1 || !strings.Contains(s.Error, "llama-server.exe: not found)") || strings.Contains(s.Error, "Alice") {
		t.Errorf("summary %+v", s)
	}
	if logs := r.logs(); strings.Contains(logs, "Alice") {
		t.Errorf("the log names the account:\n%s", logs)
	}
	if _, err := os.Stat(r.o.Checkpoint + ".served"); err != nil {
		t.Errorf("no record that the task served: %v", err)
	}
}

// The served marker is written as soon as the first answer's done message is sent, not at a
// later tick: on Windows the wrapper may end a task with TerminateProcess at any moment, and a
// later run must still know that this one served.
func TestServedMarkerWhileRunning(t *testing.T) {
	r := newRig(t)
	var byHook atomic.Bool // the marker was there when AfterDone returned
	prev := r.d.AgentConfig
	r.d.AgentConfig = func(c *node.Config) {
		prev(c)
		after := c.AfterDone
		c.AfterDone = func() {
			after()
			if _, err := os.Stat(r.o.Checkpoint + ".served"); err == nil {
				byHook.Store(true)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := r.run(ctx)
	connected(t, r.gw)
	r.gw.request(t, "one")
	r.gw.until(t, "the answer to end", func() bool { return r.gw.done["one"] == protocol.TypeDone })
	r.gw.until(t, "the served marker, from AfterDone", byHook.Load)
	cancel()
	wait(t, ch, 15*time.Second)
}

// A restarted task whose earlier run served: an engine failure now (at start, or after starting)
// still exits 0. One that never served exits 1 (TestEngineFailure) and leaves no record.
func TestEngineFailureAfterAnEarlierRunServed(t *testing.T) {
	r := newRig(t)
	if err := os.WriteFile(r.o.Checkpoint+".served", []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.eng.failRuns = engineFailures
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonEngine || res.Code != 0 {
		t.Fatalf("after starting: result %+v, want engine, 0", res)
	}
	r = newRig(t)
	os.WriteFile(r.o.Checkpoint+".served", []byte("x\n"), 0o644)
	r.o.Gateway = "http://not-a-websocket.example" // the pilot cannot start
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonEngine || res.Code != 0 {
		t.Fatalf("at start: result %+v, want engine, 0", res)
	}
}

// The checkpoint rule: past a slice boundary and idle long enough; never while busy.
func TestCheckpointDue(t *testing.T) {
	t0 := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)
	slice, yield := time.Hour, 5*time.Minute
	for _, c := range []struct {
		name     string
		now      time.Duration
		idle     time.Duration
		due      bool
		nextFrom time.Duration
	}{
		{"before the first boundary", 59 * time.Minute, time.Hour, false, time.Hour},
		{"at the boundary but busy", 61 * time.Minute, time.Minute, false, time.Hour},
		{"past the boundary and idle", 66 * time.Minute, 6 * time.Minute, true, 2 * time.Hour},
		{"two boundaries late", 150 * time.Minute, 10 * time.Minute, true, 3 * time.Hour},
	} {
		due, next := checkpointDue(t0.Add(c.now), t0.Add(time.Hour), c.idle, slice, yield)
		if due != c.due || !next.Equal(t0.Add(c.nextFrom)) {
			t.Errorf("%s: due %v next %s, want %v %s", c.name, due, next.Sub(t0), c.due, c.nextFrom)
		}
	}
}

// The checkpoint file exists from the start (the wrapper counts changes, not appearance) and
// is touched when an idle pilot passes a slice boundary.
func TestCheckpointTouchedWhenIdle(t *testing.T) {
	r := newRig(t)
	r.o.IdleExit, r.o.Slice, r.o.YieldIdle = 3*time.Second, 300*time.Millisecond, 100*time.Millisecond
	ch := r.run(context.Background())
	connected(t, r.gw)
	fi, err := os.Stat(r.o.Checkpoint)
	if err != nil {
		t.Fatalf("no checkpoint file at start: %v", err)
	}
	first := fi.ModTime()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if fi, err := os.Stat(r.o.Checkpoint); err == nil && fi.ModTime().After(first) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the idle pilot never touched its checkpoint file")
		}
		time.Sleep(20 * time.Millisecond)
	}
	wait(t, ch, 10*time.Second)
}

// BOINC's init_data.xml in the task's folder holds the volunteer's account key. The pilot never
// reads it, so the key reaches neither the gateway (frames, headers) nor the log BOINC uploads
// nor the output file. The credential itself goes only into the Authorization header.
func TestAccountKeyNeverLeaves(t *testing.T) {
	r := newRig(t)
	const key = "0123456789abcdef0123456789abcdef"
	os.WriteFile(filepath.Join(r.slot, "init_data.xml"), []byte("<app_init_data>\n<authenticator>"+key+
		"</authenticator>\n<user_name>volunteer</user_name>\n</app_init_data>\n"), 0o600)
	r.o.IdleExit = 500 * time.Millisecond
	ch := r.run(context.Background())
	connected(t, r.gw)
	r.gw.request(t, "r1")
	wait(t, ch, 10*time.Second)
	summary, _ := os.ReadFile(r.o.Summary)
	for what, s := range map[string]string{"gateway": r.gw.wire(), "log": r.logs(), "summary": string(summary)} {
		if strings.Contains(s, key) {
			t.Errorf("the account key appears in the %s", what)
		}
		if what != "gateway" && strings.Contains(s, "s3cretcredential") {
			t.Errorf("the credential appears in the %s", what)
		}
	}
	if !strings.Contains(r.gw.wire(), "Authorization: Bearer "+testCred) {
		t.Error("the pilot did not authenticate with its credential")
	}
}

// The engine runs with an API key of the pilot's own, new for each run, in a file only its owner
// can read in the pilot's folder, removed when the pilot ends. Every request the pilot and its agent
// make to the engine carries it (the fake engine refuses any other but /health, as llama-server
// does), and it appears neither in the log nor in the summary nor on the gateway's wire.
func TestEngineKey(t *testing.T) {
	r := newRig(t)
	r.o.IdleExit = 500 * time.Millisecond
	ch := r.run(context.Background())
	connected(t, r.gw)
	r.gw.request(t, "r1")
	r.gw.until(t, "request r1 done", func() bool { return r.gw.done["r1"] != "" })
	if res := wait(t, ch, 10*time.Second); res.Code != 0 {
		t.Fatalf("result %+v", res)
	}
	r.gw.mu.Lock()
	done := r.gw.done["r1"]
	r.gw.mu.Unlock()
	if done != protocol.TypeDone {
		t.Errorf("request r1 ended with %q, want done", done)
	}
	if n := r.eng.refused.Load(); n != 0 {
		t.Errorf("%d requests to the engine without its key", n)
	}
	first := r.eng.key
	if len(first) != 64 || r.eng.keyFile != filepath.Join(r.slot, engineKeyFile) {
		t.Errorf("key %q in %q", first, r.eng.keyFile)
	}
	if runtime.GOOS != "windows" && r.eng.keyMode != 0o600 {
		t.Errorf("key file mode %v, want 0600", r.eng.keyMode)
	}
	if _, err := os.Stat(r.eng.keyFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the key file outlived the pilot: %v", err)
	}
	summary, _ := os.ReadFile(r.o.Summary)
	for what, s := range map[string]string{"gateway": r.gw.wire(), "log": r.logs(), "summary": string(summary)} {
		if strings.Contains(s, first) {
			t.Errorf("the engine's key appears in the %s", what)
		}
	}
	// A file left in its place (a run that was killed) is replaced, and the next run's key differs.
	os.WriteFile(r.eng.keyFile, []byte(first+"\n"), 0o644)
	r2 := newRig(t)
	r2.slot, r2.d.WorkDir = r.slot, r.slot
	r2.o.IdleExit = 300 * time.Millisecond
	wait(t, r2.run(context.Background()), 10*time.Second)
	if r2.eng.key == first || r2.eng.key == "" || (runtime.GOOS != "windows" && r2.eng.keyMode != 0o600) {
		t.Errorf("second run: key %q (first %q), mode %v", r2.eng.key, first, r2.eng.keyMode)
	}
}

// The engine starts in its sandbox (engine.LlamaSandbox): its own program's folder and the system's
// libraries to run, the model and its key file to read, its own scratch folder (TMPDIR, emptied for
// each run and removed at the end) to write, and its port.
func TestEngineSandbox(t *testing.T) {
	r := newRig(t)
	r.o.IdleExit = 200 * time.Millisecond
	var cmd engine.Command
	var port int
	newEngine := r.d.NewEngine
	scratch := filepath.Join(r.slot, engineScratchDir)
	stale := true
	r.d.NewEngine = func(c engine.Command, s setup.EngineSettings, out io.Writer, onExit func(error, time.Duration)) Engine {
		cmd, port = c, s.Port
		_, err := os.Stat(filepath.Join(scratch, "left"))
		stale = err == nil
		return newEngine(c, s, out, onExit)
	}
	os.Mkdir(scratch, 0o755)
	os.WriteFile(filepath.Join(scratch, "left"), []byte("from a run that was killed"), 0o600)
	if res := wait(t, r.run(context.Background()), 10*time.Second); res.Reason != ReasonIdle {
		t.Fatalf("%+v", res)
	}
	sb := cmd.Sandbox
	if sb == nil {
		t.Fatal("the engine runs without a sandbox")
	}
	model, _ := filepath.Abs(r.o.Model)
	if !slices.Contains(sb.Exec, r.o.LlamaServer) || slices.Contains(sb.Exec, r.slot) || !slices.Contains(sb.Read, model) ||
		!slices.Contains(sb.Read, filepath.Join(r.slot, engineKeyFile)) || !slices.Equal(sb.Write, []string{scratch}) ||
		sb.Port != port || port == 0 {
		t.Errorf("sandbox %+v (port %d)", sb, port)
	}
	if stale {
		t.Error("the engine got the scratch folder with a file a killed run left in it")
	}
	if !slices.Contains(cmd.Env, "TMPDIR="+scratch) {
		t.Errorf("engine environment %q", cmd.Env)
	}
	if _, err := os.Stat(scratch); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the scratch folder outlived the pilot: %v", err)
	}
}

// testCred is a pilot credential in the form the gateway issues; pilotCred makes one around secret.
var testCred = pilotCred("s3cretcredential")

func pilotCred(secret string) string {
	return "pc-00000000beef." + secret + strings.Repeat("x", node.IssuedTokenSecretLen-len(secret))
}

func TestCredentialFile(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"empty": "", "two words": "a b", "two lines": testCred + "\n" + testCred + "\n",
		"node token": "nt-n-0000beef." + strings.Repeat("x", 43), "short secret": testCred[:len(testCred)-1],
		"long secret": testCred + "x", "upper-case id": strings.Replace(testCred, "beef", "BEEF", 1),
		"private key": "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA\n-----END OPENSSH PRIVATE KEY-----\n",
		"large":       strings.Repeat(" ", maxCredentialFile) + testCred} {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(content), 0o600)
		if _, err := readCredential(p, dir); err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "OPENSSH") || strings.Contains(err.Error(), dir) {
			t.Errorf("%s: the error quotes the file or its name: %v", name, err)
		}
	}
	if _, err := readCredential(filepath.Join(dir, "missing"), dir); err == nil {
		t.Error("missing file accepted")
	}
	if _, err := readCredential(dir, dir); err == nil {
		t.Error("a folder accepted")
	}
	p := filepath.Join(dir, "ok")
	os.WriteFile(p, []byte(testCred+"\n"), 0o600)
	if c, err := readCredential(p, ""); err != nil || c != testCred {
		t.Errorf("got %q, %v", c, err)
	}
}

// In a BOINC slot the credential is a soft-link file (or a symlink) to its physical file in the
// project folder. The pilot follows it itself, and the physical name, which is also the file's
// download URL, appears neither in its log nor in its summary, even when the file is missing.
func TestCredentialSoftLink(t *testing.T) {
	const phys = "pc-p-test-0123456789abcdef0123456789abcdef"
	linked := pilotCred("linkedsecret")
	for _, kind := range []string{"soft link", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "symlink" {
				linuxBundle(t) // BOINC makes symlinks on Unix only
			}
			r := newRig(t)
			project := filepath.Join(filepath.Dir(r.slot), "projects", "example.org_x")
			os.MkdirAll(project, 0o755)
			r.o.ProjectDir = project
			rel, _ := filepath.Rel(r.slot, filepath.Join(project, phys))
			link := filepath.Join(r.slot, "credential")
			os.Remove(link)
			if kind == "symlink" {
				os.Symlink(rel, link)
			} else {
				os.WriteFile(link, []byte("<soft_link>"+rel+"</soft_link>\n"), 0o644)
			}
			os.WriteFile(filepath.Join(project, phys), []byte(linked+"\n"), 0o600)
			r.o.IdleExit = 500 * time.Millisecond
			ch := r.run(context.Background())
			connected(t, r.gw)
			wait(t, ch, 10*time.Second)
			if !strings.Contains(r.gw.wire(), "Authorization: Bearer "+linked+"\n") {
				t.Errorf("the pilot did not authenticate with the linked credential:\n%s", r.gw.wire())
			}
			os.Remove(filepath.Join(project, phys)) // deleted, or not downloaded
			if res := wait(t, r.run(context.Background()), 5*time.Second); res.Code != 1 {
				t.Errorf("missing linked file: %+v", res)
			}
			summary, _ := os.ReadFile(r.o.Summary)
			for what, s := range map[string]string{"log": r.logs(), "summary": string(summary)} {
				if strings.Contains(s, phys) || strings.Contains(s, "linkedsecret") {
					t.Errorf("the credential's physical name or value appears in the %s:\n%s", what, s)
				}
			}
		})
	}
}

// A link to the credential is followed only to a file inside the project folder, once every symlink
// is resolved: a work unit that brings its own soft-link file (or a symlink planted in the project
// folder) cannot make the pilot read another file of the volunteer's and send it to the gateway. The
// pilot then never dials, and neither the file's content nor its path appears in the log.
func TestCredentialLinkOutsideProject(t *testing.T) {
	base := t.TempDir()
	slot, project, outside := filepath.Join(base, "slots", "0"), filepath.Join(base, "projects", "example.org_x"), filepath.Join(base, "home")
	for _, d := range []string{slot, filepath.Join(project, "sub"), outside} {
		os.MkdirAll(d, 0o755)
	}
	// Even a well-formed credential outside the project folder is refused: it is not the task's.
	secret := filepath.Join(outside, "secret")
	os.WriteFile(secret, []byte(pilotCred("outsidesecret")+"\n"), 0o600)
	os.WriteFile(filepath.Join(project, "good"), []byte(testCred+"\n"), 0o600)
	symlinks := runtime.GOOS != "windows"
	if symlinks {
		os.Symlink(secret, filepath.Join(project, "planted"))     // inside the folder, leads out
		os.Symlink(outside, filepath.Join(project, "sub", "out")) // a folder that leads out
	}
	softLinkTo := func(name, target string) string {
		p := filepath.Join(slot, name)
		os.WriteFile(p, []byte("<soft_link>"+target+"</soft_link>\n"), 0o644)
		return p
	}
	cases := map[string]string{
		"relative":           softLinkTo("relative", "../../home/secret"),
		"absolute":           softLinkTo("absolute", secret),
		"through the folder": softLinkTo("through", "../../projects/example.org_x/../../home/secret"),
		"the folder itself":  softLinkTo("folder", "../../projects/example.org_x"),
		"a sibling folder":   softLinkTo("sibling", "../../projects/example.org_x2/good"),
	}
	if symlinks {
		cases["planted symlink"] = softLinkTo("planted", "../../projects/example.org_x/planted")
		cases["symlinked folder"] = softLinkTo("symfolder", "../../projects/example.org_x/sub/out/secret")
		direct := filepath.Join(slot, "direct")
		os.Symlink(secret, direct)
		cases["symlink"] = direct
	}
	for name, p := range cases {
		c, err := readCredential(p, project)
		if err == nil {
			t.Errorf("%s: read %q", name, c)
			continue
		}
		if strings.Contains(err.Error(), base) || strings.Contains(err.Error(), "outsidesecret") {
			t.Errorf("%s: the error names the file or quotes it: %v", name, err)
		}
	}
	if c, err := readCredential(softLinkTo("good", "../../projects/example.org_x/good"), project); err != nil || c != testCred {
		t.Errorf("a soft link into the project folder: %q %v", c, err)
	}
	if _, err := readCredential(softLinkTo("good", "../../projects/example.org_x/good"), ""); err == nil {
		t.Error("a soft link followed without a project folder")
	}

	// Through Run: the pilot never dials.
	r := newRig(t)
	r.o.ProjectDir = project
	r.o.CredentialFile = cases["relative"]
	if res := wait(t, r.run(context.Background()), 5*time.Second); res.Code != 1 || res.Reason != ReasonEngine {
		t.Errorf("result %+v, want code 1", res)
	}
	if w := r.gw.wire(); w != "" {
		t.Errorf("the pilot dialled the gateway:\n%s", w)
	}
	if l := r.logs(); strings.Contains(l, "outsidesecret") || strings.Contains(l, base) || !strings.Contains(l, "outside the BOINC project folder") {
		t.Errorf("log:\n%s", l)
	}
}

// A pilot that cannot start (no credential) exits 1 with an error summary, before any engine.
func TestStartErrors(t *testing.T) {
	r := newRig(t)
	r.o.CredentialFile = filepath.Join(r.slot, "missing")
	res := wait(t, r.run(context.Background()), 5*time.Second)
	if res.Code != 1 {
		t.Fatalf("result %+v, want code 1", res)
	}
	if s := r.summary(); s.Error == "" {
		t.Errorf("summary %+v has no error", s)
	}
	r.o.CredentialFile = filepath.Join(r.slot, "credential")
	r.o.Gateway = "https://example.org/v1/node/connect"
	if res := wait(t, r.run(context.Background()), 5*time.Second); res.Code != 1 {
		t.Fatalf("http gateway URL: result %+v, want code 1", res)
	}
}

// entry is one file of a test archive: a regular file, or a symlink when link is set.
type entry struct {
	name, body, link string
	mode             int64
}

// writeArchive writes a .tar.xz of entries in Go, so that the tests need no tar or xz program.
func writeArchive(t *testing.T, path string, entries []entry) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	xw, err := xz.NewWriter(f)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(xw)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.link != "" {
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, e.link, 0
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := xw.Close(); err != nil {
		t.Fatal(err)
	}
}

const bundleDir = "aisathome-node-bundle-linux-amd64"

func bundleEntries() []entry {
	return []entry{
		{name: bundleDir + "/bin/llama-server", body: "#!/bin/sh\n", mode: 0o755},
		{name: bundleDir + "/lib/libggml-cuda.so", body: "ELF"},
		{name: bundleDir + "/lib/libggml-cuda.so.0", link: "libggml-cuda.so"},
	}
}

// linuxBundle skips a test of the engine bundle, which is Linux's (with library symlinks).
func linuxBundle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the engine bundle is Linux's")
	}
}

// The bundle is unpacked once and reused, with its modes and library symlinks, and without any
// program from PATH: BOINC's wrapper starts the pilot with only job.xml's variables. An archive
// without llama-server, or with a path or link out of the archive, is refused.
func TestUnpack(t *testing.T) {
	linuxBundle(t)
	src, dir := t.TempDir(), t.TempDir()
	archive := filepath.Join(src, "bundle_abc123.tar.xz")
	writeArchive(t, archive, bundleEntries())
	t.Setenv("PATH", "")
	exe, lib, err := Unpack(context.Background(), archive, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "bundle_abc123", bundleDir)
	if exe != filepath.Join(want, "bin", "llama-server") || lib != filepath.Join(want, "lib") {
		t.Fatalf("exe %s lib %s", exe, lib)
	}
	if fi, err := os.Stat(exe); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("llama-server: %v %v, want mode 0755", fi, err)
	}
	if target, err := os.Readlink(filepath.Join(lib, "libggml-cuda.so.0")); err != nil || target != "libggml-cuda.so" {
		t.Errorf("library symlink: %q %v", target, err)
	}
	os.Remove(archive) // the second pilot must not need it
	// A killed pilot's partial unpack goes too, though the engine is already unpacked.
	stale := filepath.Join(dir, ".unpack-killed")
	os.Mkdir(stale, 0o755)
	old := time.Now().Add(-2 * staleUnpack)
	os.Chtimes(stale, old, old)
	if exe2, _, err := Unpack(context.Background(), archive, dir); err != nil || exe2 != exe {
		t.Fatalf("reuse: %s %v", exe2, err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("left behind: %v", ents)
	}

	for name, entries := range map[string][]entry{
		"no llama-server":  {{name: "x", body: "x"}},
		"parent path":      append(bundleEntries(), entry{name: "../escaped", body: "x"}),
		"absolute path":    append(bundleEntries(), entry{name: "/tmp/escaped", body: "x"}),
		"absolute symlink": append(bundleEntries(), entry{name: bundleDir + "/lib/evil.so", link: "/etc/passwd"}),
		"symlink out":      append(bundleEntries(), entry{name: bundleDir + "/lib/evil.so", link: "../../../escaped"}),
		"through symlink": append(bundleEntries(), entry{name: "out", link: "."},
			entry{name: "up", link: "out/.."}, entry{name: "up/escaped", body: "x"}),
	} {
		bad := filepath.Join(src, strings.ReplaceAll(name, " ", "-")+".tar.xz")
		writeArchive(t, bad, entries)
		if _, _, err := Unpack(context.Background(), bad, dir); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escaped")); err == nil {
		t.Error("an entry was written outside the engine folder")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("refused archives left behind: %v", ents)
	}
}

// The release's bundle comes from GNU tar and multi-threaded xz -9 (scripts/build-release.sh):
// several xz blocks, owner 0/0, the library symlinks. Unpack reads such an archive too.
func TestUnpackReleaseArchive(t *testing.T) {
	if _, err := exec.LookPath("xz"); err != nil || runtime.GOOS != "linux" {
		t.Skip("needs GNU tar and xz")
	}
	src, dir := t.TempDir(), t.TempDir()
	b := filepath.Join(src, bundleDir)
	os.MkdirAll(filepath.Join(b, "bin"), 0o755)
	os.MkdirAll(filepath.Join(b, "lib"), 0o755)
	os.WriteFile(filepath.Join(b, "bin", "llama-server"), []byte("#!/bin/sh\n"), 0o755)
	os.WriteFile(filepath.Join(b, "lib", "big.so"), bytes.Repeat([]byte("0123456789abcdef"), 1<<16), 0o644)
	os.Symlink("big.so", filepath.Join(b, "lib", "big.so.0"))
	archive := filepath.Join(src, "bundle.tar.xz")
	sh := `tar --sort=name --owner=0 --group=0 --numeric-owner --mode='u+rwX,go+rX,go-w' -C "$1" -cf - "$2" | xz -T2 -9 --block-size=64KiB > "$3"`
	if out, err := exec.Command("sh", "-c", sh, "sh", src, bundleDir, archive).CombinedOutput(); err != nil {
		t.Fatalf("packing: %v %s", err, out)
	}
	exe, lib, err := Unpack(context.Background(), archive, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(lib, "big.so.0")); err != nil || len(got) != 16<<16 {
		t.Errorf("library through its symlink: %d bytes, %v", len(got), err)
	}
	if fi, err := os.Stat(exe); err != nil || fi.Mode()&0o111 == 0 {
		t.Errorf("llama-server not executable: %v %v", fi, err)
	}
}

// slowReader hands out a few bytes at a time, slowly: an unpack that takes minutes.
type slowReader struct{ f io.ReadCloser }

func (s slowReader) Read(p []byte) (int, error) {
	time.Sleep(20 * time.Millisecond)
	return s.f.Read(p[:min(len(p), 256)])
}
func (s slowReader) Close() error { return s.f.Close() }

// A SIGTERM during a slow first unpack ends the pilot within its stop budget: it writes its
// summary, and leaves no partial unpack behind.
func TestSigtermDuringUnpack(t *testing.T) {
	linuxBundle(t)
	r := newRig(t)
	random := make([]byte, 1<<20) // does not compress: about 80 s at the slow reader's pace
	crand.Read(random)
	archive := filepath.Join(r.slot, "bundle_slow.tar.xz")
	writeArchive(t, archive, append([]entry{{name: bundleDir + "/lib/big.so", body: string(random)}}, bundleEntries()...))
	r.o.LlamaServer, r.o.EngineArchive, r.o.EngineDir = "", archive, filepath.Join(r.slot, "engine")
	orig := openArchive
	openArchive = func(p string) (io.ReadCloser, error) {
		f, err := os.Open(p)
		return slowReader{f}, err
	}
	t.Cleanup(func() { openArchive = orig })
	ctx, sigterm := context.WithCancel(context.Background())
	ch := r.run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if m, _ := filepath.Glob(filepath.Join(r.o.EngineDir, ".unpack-*")); len(m) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the pilot never started unpacking")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	sigterm()
	res := wait(t, ch, 10*time.Second)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("stop took %s", took)
	}
	if res.Reason != ReasonSigterm || res.Code != 0 {
		t.Errorf("result %+v, want sigterm, 0", res)
	}
	if s := r.summary(); s.Reason != ReasonSigterm {
		t.Errorf("summary %+v", s)
	}
	if ents, _ := os.ReadDir(r.o.EngineDir); len(ents) != 0 {
		t.Errorf("left behind: %v", ents)
	}
}

// A pilot that unpacks its engine needs no PATH (the wrapper gives it only job.xml's variables).
func TestPilotUnpacksWithoutPath(t *testing.T) {
	linuxBundle(t)
	r := newRig(t)
	archive := filepath.Join(r.slot, "bundle_abc123.tar.xz")
	writeArchive(t, archive, bundleEntries())
	r.o.LlamaServer, r.o.EngineArchive, r.o.EngineDir = "", archive, filepath.Join(r.slot, "engine")
	r.o.IdleExit = 500 * time.Millisecond
	t.Setenv("PATH", "")
	ch := r.run(context.Background())
	connected(t, r.gw)
	if res := wait(t, ch, 10*time.Second); res.Reason != ReasonIdle {
		t.Errorf("result %+v; log:\n%s", res, r.logs())
	}
}

// A BOINC folder moved to another drive and left behind as a link (a symlink here; a junction on
// Windows, which this test does not reach) is still the project folder: the pilot opens it as it is
// named and reads the linked credential, also when a folder above it is the link. A link in it
// that leads out is still refused, and a project folder that cannot be opened says what to do,
// without a path.
func TestCredentialProjectFolderMoved(t *testing.T) {
	linuxBundle(t) // symlinks
	base := t.TempDir()
	moved := filepath.Join(base, "otherdrive", "BOINC")
	for _, d := range []string{filepath.Join(moved, "projects", "example.org_x"), filepath.Join(base, "home")} {
		os.MkdirAll(d, 0o755)
	}
	os.WriteFile(filepath.Join(moved, "projects", "example.org_x", "pc_abc"), []byte(testCred+"\n"), 0o600)
	os.WriteFile(filepath.Join(base, "home", "secret"), []byte(pilotCred("outsidesecret")+"\n"), 0o600)
	os.Symlink(filepath.Join(base, "home"), filepath.Join(moved, "projects", "example.org_x", "out"))

	for name, data := range map[string]func() string{
		// <data> is the link: the whole BOINC folder moved
		"data folder": func() string {
			d := filepath.Join(base, "a", "BOINC")
			os.MkdirAll(filepath.Join(d, "slots", "0"), 0o755)
			os.Remove(filepath.Join(d, "projects"))
			os.Symlink(filepath.Join(moved, "projects"), filepath.Join(d, "projects"))
			return d
		},
		// the project folder alone is the link
		"project folder": func() string {
			d := filepath.Join(base, "b", "BOINC")
			os.MkdirAll(filepath.Join(d, "slots", "0"), 0o755)
			os.MkdirAll(filepath.Join(d, "projects"), 0o755)
			os.Symlink(filepath.Join(moved, "projects", "example.org_x"), filepath.Join(d, "projects", "example.org_x"))
			return d
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := data()
			slot := filepath.Join(d, "slots", "0")
			// as --project-dir-of-model names it: the model's folder, from the slot folder
			project := filepath.Join(slot, "..", "..", "projects", "example.org_x")
			soft := func(target string) string {
				p := filepath.Join(slot, "credential")
				os.WriteFile(p, []byte("<soft_link>"+target+"</soft_link>\n"), 0o644)
				return p
			}
			if c, err := readCredential(soft("../../projects/example.org_x/pc_abc"), project); err != nil || c != testCred {
				t.Errorf("a soft link into the moved project folder: %q %v", c, err)
			}
			got := secretFiles(slot, soft("../../projects/example.org_x/pc_abc"), project)
			want, _ := filepath.EvalSymlinks(filepath.Join(project, "pc_abc")) // by its resolved path
			if !slices.Contains(got, want) {
				t.Errorf("the linked credential is not hidden from the engine: %q, want %q in it", got, want)
			}
			for _, target := range []string{"../../projects/example.org_x/out/secret", "../../projects/example.org_x/../../../../home/secret"} {
				if c, err := readCredential(soft(target), project); err == nil {
					t.Errorf("%s: read %q", target, c)
				} else if strings.Contains(err.Error(), base) {
					t.Errorf("%s: the error names a path: %v", target, err)
				}
			}
		})
	}

	// No project folder to open: the volunteer is told what to do, and no path is named.
	slot := filepath.Join(base, "c", "slots", "0")
	os.MkdirAll(slot, 0o755)
	p := filepath.Join(slot, "credential")
	os.WriteFile(p, []byte("<soft_link>../../projects/example.org_x/pc_abc</soft_link>\n"), 0o644)
	_, err := readCredential(p, filepath.Join(slot, "..", "..", "projects", "example.org_x"))
	if err == nil || !strings.Contains(err.Error(), "the BOINC project folder for AIs@home cannot be opened as a folder: if it, or a "+
		"folder above it, was moved or made a link, move it back or reset the project in BOINC Manager (Projects, Reset project)") {
		t.Errorf("a missing project folder: %v", err)
	} else if strings.Contains(err.Error(), base) {
		t.Errorf("the error names a path: %v", err)
	}
}
