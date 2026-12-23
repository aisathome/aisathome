// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/protocol"
)

// errCase is one way a request fails on a node: the text a node sends (unchanged since before
// error codes), and the code and status a node with protocol.FeatureErrorCodes adds.
type errCase struct {
	text   string
	code   string
	status int
	want   string // the category
}

// The texts are the reference node's own (node/node.go, node/status.go).
var errCases = []errCase{
	{"context_length_exceeded: the request exceeds this node's context", protocol.CodeContextLengthExceeded, 0, "context_length_exceeded"},
	{"engine unreachable: dial tcp 127.0.0.1:8080: connect: connection refused", protocol.CodeEngineUnreachable, 0, "engine unreachable"},
	{"engine stalled: no response within the timeout", protocol.CodeEngineStalled, 0, "engine stalled"},
	{"engine stalled: no output within the timeout", protocol.CodeEngineStalled, 0, "engine stalled"},
	{"engine stream ended before the answer was complete", protocol.CodeEngineStreamEnded, 0, "engine stream ended early"},
	{"engine returned 503", protocol.CodeEngineStatus, 503, "engine returned 503"},
	{"engine returned 500", protocol.CodeEngineStatus, 500, "engine returned 500"},
	{"node paused", protocol.CodePaused, 0, "node paused"},
	{"cancelled", protocol.CodeCancelled, 0, "node error"},
	{"reading engine stream: unexpected EOF", protocol.CodeInternal, 0, "node error"},
}

// An old node (text only) and a new node (text and code) reach the same category; with a code the
// text is not read at all, so a node's text never decides (or shows in) the category.
func TestNodeErrCategoryOldAndNewNodes(t *testing.T) {
	codes := map[string]bool{}
	for _, c := range errCases {
		codes[c.code] = true
		if got := nodeErrCategory(protocol.Msg{Error: c.text}); got != c.want {
			t.Errorf("old node %q: %q, want %q", c.text, got, c.want)
		}
		if got := nodeErrCategory(protocol.Msg{Error: c.text, Code: c.code, Status: c.status}); got != c.want {
			t.Errorf("new node %q (%s): %q, want %q", c.text, c.code, got, c.want)
		}
		if got := nodeErrCategory(protocol.Msg{Error: "SECRET prompt text", Code: c.code, Status: c.status}); got != c.want {
			t.Errorf("code %s with other text: %q, want %q", c.code, got, c.want)
		}
		if got := errCategory(c.want); got != c.want { // the category reads back as itself (failures.go)
			t.Errorf("category %q reads back as %q", c.want, got)
		}
	}
	for _, code := range protocol.ErrorCodes() {
		if !codes[code] {
			t.Errorf("no case for code %s", code)
		}
	}
}

// A code this gateway does not know is a node error, whatever the text says; so is an engine
// status code without a status that fits.
func TestNodeErrCategoryUnknownCode(t *testing.T) {
	for _, m := range []protocol.Msg{
		{Code: "gpu_on_fire", Error: "context_length_exceeded: engine unreachable"},
		{Code: "Paused", Error: "node paused"},
		{Code: protocol.CodeEngineStatus, Error: "engine returned 503"},
		{Code: protocol.CodeEngineStatus, Status: 42, Error: "engine returned 503"},
		{Code: protocol.CodeEngineStatus, Status: 1000},
	} {
		if got := nodeErrCategory(m); got != "node error" {
			t.Errorf("%+v: %q, want node error", m, got)
		}
	}
}

// lockedBuffer is a log the gateway's goroutines write while the test reads it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// End to end, for each case and an old and a new node: the request fails with the same failure
// kind, and the node's text reaches neither the client nor the log. The new node's text says
// nothing the gateway can read, so its code must reach the relay.
func TestNodeErrorCodesEndToEnd(t *testing.T) {
	const secret = "SECRET-PROMPT-TEXT"
	for _, c := range errCases {
		for _, coded := range []bool{false, true} {
			t.Run(c.code+map[bool]string{false: "/old", true: "/new"}[coded], func(t *testing.T) {
				t.Parallel()
				var logs lockedBuffer
				g, err := New(Config{ChatRulesOff: true, QueueTimeoutSec: 2,
					Keys:       map[string]KeyInfo{"user-key": {User: "alice"}},
					NodeTokens: map[string]NodeToken{"node-token": {Operator: "op1"}}}, slog.New(slog.NewTextHandler(&logs, nil)))
				if err != nil {
					t.Fatal(err)
				}
				srv := httptest.NewServer(g.Handler())
				t.Cleanup(func() { srv.Close(); g.Close() })
				m := protocol.Msg{Type: protocol.TypeError, Error: c.text + ": " + secret}
				if !coded && c.code == protocol.CodePaused { // read as "node paused" only as that exact text
					m.Error = c.text
				}
				if coded { // text the gateway cannot place: only the code can decide
					m.Code, m.Status, m.Error = c.code, c.status, secret
				}
				r := &redoRig{t: t, g: g, srv: srv, then: answer, got: map[string]int{},
					first: func(n *redoNode, id string) { m.ReqID = id; n.write(m) }}
				r.node("a", "node-token", false)
				_, body := r.post(redoBody)
				if strings.Contains(body, secret) {
					t.Fatalf("the client got the node's text: %s", body)
				}
				waitFor(t, func() bool { return r.kinds("a")[kindFailedPrefix+c.want] > 0 })
				if strings.Contains(logs.String(), secret) {
					t.Fatalf("the node's text was logged:\n%s", logs.String())
				}
			})
		}
	}
}

// A node's hello lists its features; the gateway keeps those it knows, and its welcome lists its
// own. A hello without features (an old node) gets the same welcome and is kept with none.
func TestHelloWelcomeFeatures(t *testing.T) {
	g := newTestGateway(t, Config{NodeTokens: map[string]NodeToken{"node-token": {Operator: "op1"}}})
	srv := httptest.NewServer(g.Handler())
	t.Cleanup(func() { srv.Close(); g.Close() })
	models := []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 1, Ctx: 32768}}
	for _, c := range []struct {
		id         string
		sent, kept []string
	}{
		{"old", nil, nil},
		{"new", []string{"some_future_feature", protocol.FeatureErrorCodes, protocol.FeatureErrorCodes}, []string{protocol.FeatureErrorCodes}},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		h := http.Header{}
		h.Set("Authorization", "Bearer node-token")
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/node/connect", &websocket.DialOptions{HTTPHeader: h})
		if err != nil {
			t.Fatal(err)
		}
		hello, _ := json.Marshal(protocol.Msg{Type: protocol.TypeHello, NodeID: c.id, Protocol: protocol.LegacyVersion,
			ProtocolVersion: protocol.Version, Models: models, Features: c.sent})
		if err := conn.Write(ctx, websocket.MessageText, hello); err != nil {
			t.Fatal(err)
		}
		_, b, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var welcome protocol.Msg
		if err := json.Unmarshal(b, &welcome); err != nil || welcome.Type != protocol.TypeWelcome {
			t.Fatalf("%s: no welcome: %s", c.id, b)
		}
		if !slices.Equal(welcome.Features, protocol.Features()) {
			t.Errorf("%s: welcome features %v, want %v", c.id, welcome.Features, protocol.Features())
		}
		var n *nodeConn
		waitFor(t, func() bool {
			g.editRoutingForTest(func(rs *routingView) { n = rs.node[c.id] })
			return n != nil
		})
		if !slices.Equal(n.features, c.kept) {
			t.Errorf("%s: kept features %v, want %v", c.id, n.features, c.kept)
		}
	}
}
