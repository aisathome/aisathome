// End-to-end tests: user → gateway → node (outbound WebSocket) → mock llama-server.
//
// SPDX-License-Identifier: Apache-2.0
package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/gateway"
	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/protocol"
)

// mockEngine imitates llama-server's streaming /v1/chat/completions, including the final
// usage chunk and llama.cpp timings. fail makes it return HTTP 500.
func mockEngine(t *testing.T, fail bool) *httptest.Server { return countingEngine(t, fail, nil) }

// countingEngine is mockEngine counting the requests that reach it in hits (unless nil): each test
// its own counter, as tests run in parallel.
func countingEngine(t *testing.T, fail bool, hits *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if health(w, r) {
			return
		}
		if hits != nil {
			hits.Add(1)
		}
		if fail {
			http.Error(w, "engine broken", http.StatusInternalServerError)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] != true {
			t.Errorf("node must request stream=true, got %v", body["stream"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		model := body["model"]
		for _, piece := range []string{"Hello", ", ", "world"} {
			fmt.Fprintf(w, "data: {\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":null}]}\n\n", model, piece)
			w.(http.Flusher).Flush()
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3},\"timings\":{\"cache_n\":8,\"prompt_n\":4}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
}

// slowEngine streams n text chunks, one every delay, then usage. Used to hold slots busy
// and to cancel mid-stream.
func slowEngine(t *testing.T, n int, delay time.Duration) *httptest.Server {
	return slowEnginePeak(t, n, delay, nil)
}

// peak tracks how many requests an engine serves at once (cur) and the most it served at once (max).
type peak struct{ cur, max atomic.Int32 }

// slowEnginePeak is slowEngine recording its concurrent requests in p (unless nil).
func slowEnginePeak(t *testing.T, n int, delay time.Duration, p *peak) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if health(w, r) {
			return
		}
		if p != nil {
			c := p.cur.Add(1)
			for m := p.max.Load(); c > m && !p.max.CompareAndSwap(m, c); m = p.max.Load() {
			}
			defer p.cur.Add(-1)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < n; i++ {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(delay): //nolint:forbidigo // paces the fake engine's stream
			}
			fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"t%d \"},\"finish_reason\":null}]}\n\n", i)
			w.(http.Flusher).Flush()
		}
		fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":%d}}\n\n", n)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
}

type rig struct {
	g        *gateway.Gateway
	gw       *httptest.Server
	front    *httptest.Server // the private listener for front-end (forward_users) keys
	usageLog string
	cancel   context.CancelFunc
	logs     io.Writer // where its gateway and node agents log: the test's captureLogs buffer, or nowhere
}

// keysCheck is how often a rig's gateway reads its keys file and its accounts file again and applies
// them to its nodes: every 2 seconds outside tests, which a test that changes a file would wait out.
const keysCheck = 50 * time.Millisecond

// newRig starts a gateway and one node agent per engine, and waits until all are registered.
func newRig(t *testing.T, engines ...*httptest.Server) *rig {
	return newRigCfg(t, nil, engines...)
}

// newRigCfg is newRig with a hook to adjust the gateway config.
func newRigCfg(t *testing.T, mod func(*gateway.Config), engines ...*httptest.Server) *rig {
	t.Helper()
	dir := t.TempDir()
	usage := filepath.Join(dir, "usage.jsonl")
	cfg := gateway.Config{
		GatewayID: "test-gw",
		APIKeys:   map[string]string{"user-key": "alice"},
		Keys: map[string]gateway.KeyInfo{"limited-key": {User: "bob", RPM: 2},
			"restore-key": {User: "carol", RestoreSecrets: true},
			"agent-key":   {User: "dave", VolunteerAgents: true}}, // tools may reach volunteer nodes
		NodeTokens: map[string]gateway.NodeToken{"node-token": {Operator: "op1"}},
		UsageLog:   usage,
		// The chat rules (operator terms) are on by default and would keep op1's node from people's
		// requests; chatrules_test.go turns them on and tests them.
		ChatRulesOff:  true,
		KeysFileCheck: keysCheck,
		// The guard tests check what a hold does end to end; TestGuardObserveHoldsNothing tests the
		// default, observe.
		GuardHold: gateway.GuardHoldHold,
	}
	if mod != nil {
		mod(&cfg)
	}
	logs := testLogs(t)
	g, err := gateway.New(cfg, logTo(logs))
	if err != nil {
		t.Fatal(err)
	}
	gw := httptest.NewServer(g.Handler())
	front := httptest.NewServer(g.FrontendHandler())
	ctx, cancel := context.WithCancel(context.Background())
	r := &rig{g: g, gw: gw, front: front, usageLog: usage, cancel: cancel, logs: logs}
	t.Cleanup(func() { cancel(); gw.Close(); front.Close(); g.Close() })
	for i, e := range engines {
		r.startNode(ctx, fmt.Sprintf("node-%d", i), "node-token", e, 2)
	}
	r.waitNodes(t, len(engines))
	return r
}

// captureLogs gives test t a buffer that receives every log line (debug level) of the gateways and node
// agents it starts afterwards: tests that check for leaks call it before they build their rig. Each test
// has its own buffer, so no test reads (or misses) another's lines.
func captureLogs(t *testing.T) *syncBuf {
	logs := &syncBuf{}
	captured.Store(t, logs)
	t.Cleanup(func() { captured.Delete(t) })
	return logs
}

// captured holds captureLogs' buffers by test (*testing.T → *syncBuf).
var captured sync.Map

// testLogs is where test t's gateways and node agents log: its captureLogs buffer, or nowhere.
func testLogs(t *testing.T) io.Writer {
	if b, ok := captured.Load(t); ok {
		return b.(*syncBuf)
	}
	return io.Discard
}

// quiet is the logger for a gateway or node agent of test t (testLogs).
func quiet(t *testing.T) *slog.Logger { return logTo(testLogs(t)) }

// logger is the logger for the rig's gateway and node agents (rig.logs).
func (r *rig) logger() *slog.Logger { return logTo(r.logs) }

func logTo(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// health answers the engine's /health endpoint; mocks call it first. /slots answers as
// llama-server --no-slots does (busyEngine has a real one).
func health(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/health":
		w.WriteHeader(http.StatusOK)
	case "/slots":
		http.Error(w, "This server does not support slots endpoint.", http.StatusNotImplemented)
	default:
		return false
	}
	return true
}

// startNode runs a node agent until ctx is cancelled.
func (r *rig) startNode(ctx context.Context, id, token string, engine *httptest.Server, slots int) {
	r.startNodeCfg(ctx, node.Config{NodeID: id, Token: token, Upstream: engine.URL,
		Models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: slots, Ctx: 32768}}})
}

// startNodeCfg runs a node agent with a custom config (gateway URL filled in).
func (r *rig) startNodeCfg(ctx context.Context, cfg node.Config) {
	cfg.GatewayURL = "ws" + strings.TrimPrefix(r.gw.URL, "http") + "/v1/node/connect"
	if cfg.HealthInterval == 0 {
		cfg.HealthInterval = 50 * time.Millisecond
	}
	go node.New(cfg, r.logger()).Run(ctx)
}

func (r *rig) waitNodes(t *testing.T, n int) {
	t.Helper()
	if !testkit.Within(5*time.Second, 10*time.Millisecond, func() bool { return r.g.NodeCount() == n }) {
		t.Fatalf("expected %d connected nodes, have %d", n, r.g.NodeCount())
	}
}

func (r *rig) do(t *testing.T, method, path, key, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, r.gw.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (r *rig) usage(t *testing.T) []map[string]any {
	t.Helper()
	b, _ := os.ReadFile(r.usageLog)
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil {
			continue // a line still being written: its record counts once it is whole
		}
		out = append(out, m)
	}
	return out
}

func TestStreamingByRole(t *testing.T) {
	t.Parallel()
	r := newRig(t, mockEngine(t, false))
	resp := r.do(t, "POST", "/v1/chat/completions", "user-key",
		`{"model":"deep","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status %d, content-type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var text strings.Builder
	var sawDone bool
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := strings.TrimPrefix(sc.Text(), "data: ")
		if line == "[DONE]" {
			sawDone = true
			break
		}
		var c struct {
			Choices []struct{ Delta struct{ Content string } } `json:"choices"`
		}
		if json.Unmarshal([]byte(line), &c) == nil {
			for _, ch := range c.Choices {
				text.WriteString(ch.Delta.Content)
			}
		}
	}
	if text.String() != "Hello, world" || !sawDone {
		t.Fatalf("got %q, done=%v", text.String(), sawDone)
	}
	u := waitUsage(t, r, 1)
	if u[0]["user"] != "alice" || u[0]["model"] != "qwen3.8-27b-q4" || u[0]["requested"] != "deep" {
		t.Fatalf("bad usage record: %v", u[0])
	}
	usage := u[0]["usage"].(map[string]any)
	if usage["prompt_tokens"] != 12.0 || usage["completion_tokens"] != 3.0 || usage["cached_tokens"] != 8.0 {
		t.Fatalf("bad metering: %v", usage)
	}
}

func TestNonStreaming(t *testing.T) {
	t.Parallel()
	r := newRig(t, mockEngine(t, false))
	resp := r.do(t, "POST", "/v1/chat/completions", "user-key",
		`{"model":"qwen3.8-27b-q4","messages":[{"role":"user","content":"hi"}]}`)
	defer resp.Body.Close()
	var out struct {
		Choices []struct {
			Message      struct{ Content string } `json:"message"`
			FinishReason string                   `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != 200 {
		t.Fatalf("status %d err %v", resp.StatusCode, err)
	}
	if out.Choices[0].Message.Content != "Hello, world" || out.Choices[0].FinishReason != "stop" ||
		out.Usage.PromptTokens != 12 || out.Usage.CompletionTokens != 3 {
		t.Fatalf("bad response: %+v", out)
	}
}

func TestFailoverToSecondNode(t *testing.T) {
	t.Parallel()
	var failHits atomic.Int32
	broken, healthy := countingEngine(t, true, &failHits), mockEngine(t, false)
	r := newRig(t, broken, healthy)
	// Two requests: whichever node round-robin picks first, both must succeed.
	for i := 0; i < 2; i++ {
		resp := r.do(t, "POST", "/v1/chat/completions", "user-key",
			`{"model":"deep","messages":[{"role":"user","content":"hi"}]}`)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(b), "Hello, world") {
			t.Fatalf("request %d: status %d body %s", i, resp.StatusCode, b)
		}
	}
	if failHits.Load() == 0 {
		t.Fatal("the broken node was never tried, so failover was not exercised")
	}
	for _, u := range waitUsage(t, r, 2) {
		if u["node"] != "node-1" {
			t.Fatalf("usage must be recorded for the healthy node only: %v", u)
		}
	}
}

func TestErrors(t *testing.T) {
	t.Parallel()
	r := newRig(t, mockEngine(t, false))
	if resp := r.do(t, "POST", "/v1/chat/completions", "wrong-key", `{"model":"deep"}`); resp.StatusCode != 401 {
		t.Fatalf("bad key: got %d", resp.StatusCode)
	}
	// Unknown models fail at once (404) instead of waiting for capacity.
	start := time.Now()
	if resp := r.do(t, "POST", "/v1/chat/completions", "user-key", `{"model":"no-such-model","messages":[{"role":"user","content":"hi"}]}`); resp.StatusCode != 404 {
		t.Fatalf("unknown model: got %d", resp.StatusCode)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("unknown model must not wait, took %v", time.Since(start))
	}
}

// waitUsage waits for n usage records: the usage log is written as the answer's handler returns,
// after the answer went out.
func waitUsage(t *testing.T, r *rig, n int) []map[string]any {
	t.Helper()
	var u []map[string]any
	if !testkit.Within(2*time.Second, 10*time.Millisecond, func() bool { u = r.usage(t); return len(u) >= n }) {
		t.Fatalf("expected %d usage records, got %d", n, len(u))
	}
	return u
}

func TestRateLimit(t *testing.T) {
	t.Parallel()
	r := newRig(t, mockEngine(t, false))
	codes := []int{}
	for i := 0; i < 3; i++ {
		resp := r.do(t, "POST", "/v1/chat/completions", "limited-key",
			`{"model":"deep","messages":[{"role":"user","content":"hi"}]}`)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		codes = append(codes, resp.StatusCode)
	}
	if codes[0] != 200 || codes[1] != 200 || codes[2] != 429 {
		t.Fatalf("expected 200,200,429 with rpm=2, got %v", codes)
	}
}

// rawNodeWith connects a hand-written node that answers requests with onRequest.
func rawNodeWith(t *testing.T, r *rig, id, token string, onRequest func(write func(protocol.Msg), raw func([]byte), m protocol.Msg)) *websocket.Conn {
	t.Helper()
	return rawNodeAll(t, r, id, token, func(write func(protocol.Msg), raw func([]byte), m protocol.Msg) {
		if m.Type == protocol.TypeRequest {
			onRequest(write, raw, m)
		}
	})
}

// rawNodeAll is rawNodeWith for every message the gateway sends (requests and cancels).
func rawNodeAll(t *testing.T, r *rig, id, token string, onMsg func(write func(protocol.Msg), raw func([]byte), m protocol.Msg)) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(r.gw.URL, "http")+"/v1/node/connect", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadLimit(16 << 20)
	raw := func(b []byte) { c.Write(ctx, websocket.MessageText, b) }
	write := func(m protocol.Msg) { b, _ := json.Marshal(m); raw(b) }
	write(protocol.Msg{Type: protocol.TypeHello, NodeID: id, Protocol: protocol.LegacyVersion,
		Models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 2}}})
	go func() {
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var m protocol.Msg
			json.Unmarshal(b, &m)
			onMsg(write, raw, m)
		}
	}()
	return c
}

func chunkMsg(id, text string) protocol.Msg {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": text}}}})
	return protocol.Msg{Type: protocol.TypeChunk, ReqID: id, Data: b}
}

// goroutines counts the goroutines whose stack has frame and, if state is not "", whose state is it
// (as runtime.Stack prints it: "select", "IO wait", ...). The gateway runs in this process, so a test
// can wait for requests to reach a point in it (waiting for a slot, reading a body) without a sleep.
func goroutines(frame, state string) int {
	buf := make([]byte, 8<<20)
	n := 0
	for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(g, frame) && (state == "" || strings.Contains(strings.SplitN(g, "\n", 2)[0], "["+state)) {
			n++
		}
	}
	return n
}
