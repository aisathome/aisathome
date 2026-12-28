// SPDX-License-Identifier: Apache-2.0
package node

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/protocol"
)

// helloGateway is fakeGateway that also hands the test each hello it got.
func helloGateway(t *testing.T) (url string, conns chan *websocket.Conn, hellos chan protocol.Msg) {
	conns, hellos = make(chan *websocket.Conn, 4), make(chan protocol.Msg, 4)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		var hello protocol.Msg
		if read(r.Context(), c, &hello) != nil || hello.Type != protocol.TypeHello {
			return
		}
		hellos <- hello
		b, _ := json.Marshal(protocol.Msg{Type: protocol.TypeWelcome, GatewayID: "fake-gw", Protocol: protocol.LegacyVersion,
			ProtocolVersion: protocol.Version, Features: []string{"some_future_feature"}})
		c.Write(r.Context(), websocket.MessageText, b)
		conns <- c
		<-r.Context().Done()
	}))
	t.Cleanup(s.Close)
	return "ws" + strings.TrimPrefix(s.URL, "http"), conns, hellos
}

// failingEngine fails each request as its first message's content says; reached gets the content
// of each request that waits for its client to go away.
func failingEngine(t *testing.T, reached chan<- string) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			return
		}
		b, _ := io.ReadAll(r.Body)
		switch {
		case strings.Contains(string(b), "overflow"):
			http.Error(w, `{"error":{"type":"exceed_context_size_error","message":"the prompt SECRET is too long"}}`, http.StatusBadRequest)
		case strings.Contains(string(b), "status"):
			http.Error(w, "SECRET engine body", http.StatusServiceUnavailable)
		case strings.Contains(string(b), "truncated"):
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n")
		case strings.Contains(string(b), "stall"), strings.Contains(string(b), "cancel"):
			if strings.Contains(string(b), "cancel") {
				reached <- "cancel"
			}
			<-r.Context().Done() // the node gives up (its timeout, or the gateway's cancel)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// Every error frame carries a code (and the engine's status when that is the cause), its text as
// before; the hello lists the node's features, and a welcome with unknown ones is fine.
func TestErrorFramesCarryCodes(t *testing.T) {
	gw, conns, hellos := helloGateway(t)
	reached := make(chan string, 1)
	cfg := testConfig(gw, failingEngine(t, reached).URL, "")
	cfg.FirstChunkTimeout, cfg.IdleTimeout, cfg.CancelWait = 300*time.Millisecond, 300*time.Millisecond, 100*time.Millisecond
	a := New(cfg, quietLog())
	runAgent(t, a) // waits for Run in the cleanup, before the temporary dirs go (Windows refuses to remove them while Run writes)
	c := <-conns
	if h := <-hellos; !slices.Equal(h.Features, protocol.Features()) {
		t.Fatalf("hello features %v, want %v", h.Features, protocol.Features())
	}
	for _, w := range []struct {
		content, code string
		status        int
		text          string
	}{
		{"overflow", protocol.CodeContextLengthExceeded, 0, "context_length_exceeded: the request exceeds this node's context"},
		{"status", protocol.CodeEngineStatus, 503, "engine returned 503"},
		{"truncated", protocol.CodeEngineStreamEnded, 0, "engine stream ended before the answer was complete"},
		{"stall", protocol.CodeEngineStalled, 0, "engine stalled: no response within the timeout"},
		{"cancel", protocol.CodeCancelled, 0, "cancelled"},
	} {
		body, _ := json.Marshal(map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": w.content}}})
		sendTo(t, c, protocol.Msg{Type: protocol.TypeRequest, ReqID: w.content, Body: body})
		if w.content == "cancel" {
			<-reached
			sendTo(t, c, protocol.Msg{Type: protocol.TypeCancel, ReqID: w.content})
		}
		e := nextOf(t, c, protocol.TypeError)
		if e.ReqID != w.content || e.Code != w.code || e.Status != w.status || e.Error != w.text {
			t.Errorf("%s: got code %q status %d text %q, want %q %d %q", w.content, e.Code, e.Status, e.Error, w.code, w.status, w.text)
		}
	}

	a.Pause()
	sendTo(t, c, protocol.Msg{Type: protocol.TypeRequest, ReqID: "paused", Body: json.RawMessage(`{"model":"m","messages":[]}`)})
	if e := nextOf(t, c, protocol.TypeError); e.Code != protocol.CodePaused || e.Error != ErrPausedMsg {
		t.Errorf("paused: got code %q text %q", e.Code, e.Error)
	}
}

// An engine that cannot be reached, and any error without a code of its own.
func TestErrorMsgCodes(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{withCode(protocol.CodeEngineUnreachable, errors.New("engine unreachable: refused")), protocol.CodeEngineUnreachable},
		{errors.New("reading engine stream: unexpected EOF"), protocol.CodeInternal},
		{errCancelled, protocol.CodeCancelled},
	} {
		m := errorMsg("r1", c.err)
		if m.Type != protocol.TypeError || m.ReqID != "r1" || m.Code != c.code || m.Error != c.err.Error() || m.Status != 0 {
			t.Errorf("%v: %+v, want code %s", c.err, m, c.code)
		}
	}
}
