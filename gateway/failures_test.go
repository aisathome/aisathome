// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/protocol"
)

func TestEngineErrorKind(t *testing.T) {
	for chunk, want := range map[string]string{
		`{"choices":[{"index":0,"delta":{"content":"an \"error\" in the text"}}]}`:                                       "",
		`{"choices":[{"index":0,"delta":{"content":"x"}}]}`:                                                              "",
		`{"error":{"code":400,"message":"Context size has been exceeded.","type":"exceed_context_size_error"}}`:          "context_length_exceeded",
		`{"error":{"code":500,"message":"Failed to parse input at pos 17: <tool_call>{\"name\"","type":"server_error"}}`: "tool_call_parse",
		`{"error":{"code":500,"message":"something else","type":"server_error"}}`:                                        "engine_error",
		`{"error":null}`:   "",
		`not json "error"`: "",
	} {
		if got := engineErrorKind([]byte(chunk)); got != want {
			t.Errorf("%s: %q, want %q", chunk, got, want)
		}
	}
}

// The counts are per UTC day, node and model; they survive a save and a load, old days go, and a day
// holds at most failuresMaxRows rows (the rest under "(other)").
func TestFailureCountsKeepAndBound(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 28, 23, 59, 0, 0, time.UTC)
	f := newFailureCounts()
	f.path = filepath.Join(dir, FailuresFile)
	f.add("n-a", "qwen3.8-27b-q3", 81920, now, kindOK, kindBadToolCalls)
	f.add("n-a", "qwen3.8-27b-q3", 81920, now, kindFailedPrefix+"context_length_exceeded")
	f.add("n-a", "qwen3.8-27b-q3", 81920, now.Add(2*time.Minute), kindOK) // the next UTC day
	f.add("n-old", "qwen3.8-27b", 196608, now.AddDate(0, 0, -failuresKeepDays-1), kindOK)
	for i := 0; i < failuresMaxRows+5; i++ {
		f.add(fmt.Sprintf("n-%04d", i), "qwen3.8-27b", 196608, now, kindOK)
	}
	if err := f.save(); err != nil {
		t.Fatal(err)
	}
	g := newFailureCounts()
	g.path = f.path
	g.load(slog.New(slog.NewTextHandler(io.Discard, nil)), now)
	days := g.snapshotLocked().Days
	if len(days) != 2 || days[0].Day != "2026-11-28" || days[1].Day != "2026-11-29" {
		t.Fatalf("days %+v", days)
	}
	var a, other *FailureRow
	for _, r := range days[0].Rows {
		switch r.Node {
		case "n-a":
			a = r
		case failuresOther:
			other = r
		case "n-old":
			t.Fatal("a day past failuresKeepDays was kept")
		}
	}
	if len(days[0].Rows) != failuresMaxRows+1 || a == nil || a.Ctx != 81920 || a.Kinds[kindOK] != 1 ||
		a.Kinds[kindBadToolCalls] != 1 || a.Kinds["failed:context_length_exceeded"] != 1 {
		t.Fatalf("%d rows, n-a %+v", len(days[0].Rows), a)
	}
	if other == nil || other.Kinds[kindOK] != 6 { // n-a took a row before the 1000 others filled the day
		t.Fatalf("other %+v", other)
	}
	f.add("n-\x1b[2J", strings.Repeat("m", 200)+"\n", 1, now, kindOK)
	f.mu.Lock()
	for _, r := range f.days["2026-11-28"] {
		if strings.ContainsAny(r.Node+r.Model, "\x1b\n") || len(r.Model) > 128 {
			t.Fatalf("unprintable or long name kept: %q %q", r.Node, r.Model)
		}
	}
	f.mu.Unlock()
	var nilCounts *failureCounts // a gateway part that is off
	nilCounts.add("n", "m", 1, now, kindOK)
	if nilCounts.save() != nil {
		t.Fatal("nil save")
	}
}

// The state file's format does not change: what the counts save, and what they save again after
// loading that file, is internal/failures/testdata/failures.json byte for byte. A new format is a new
// version, not an edit of that file.
func TestFailuresFileFormat(t *testing.T) {
	golden := filepath.Join("internal", "failures", "testdata", "failures.json")
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	// Days far ahead: a save drops the days more than failuresKeepDays before today.
	day := time.Date(2099, 1, 2, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	f := newFailureCounts()
	f.path = filepath.Join(dir, "a.json")
	f.add("n-b", "qwen3.8-27b", 196608, day, "ok", "ok", "bad_tool_calls")
	f.add("n-a", "qwen3.8-27b-q3", 81920, day, "length_context", "failed:context_length_exceeded")
	f.add("n-a", "qwen3.8-27b-q3", 81920, day.AddDate(0, 0, -1), "redone")
	f.add("-", "(unknown)", 0, day, "refused:too_long")
	f.add("n-\x1b[2J", "m\n", 0, day, "cancelled")
	if err := f.save(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(f.path); string(got) != string(want) {
		t.Fatalf("saved\n%s\nwant\n%s", got, want)
	}

	g := newFailureCounts()
	g.path = golden
	g.load(slog.New(slog.NewTextHandler(io.Discard, nil)), day)
	g.path = filepath.Join(dir, "b.json")
	g.dirty = true
	if err := g.save(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(g.path); string(got) != string(want) {
		t.Fatalf("saved after a load\n%s\nwant\n%s", got, want)
	}
}

// A 16 GB node's attempts end in each way the counts tell apart; a request too long for any node is
// refused before one. The counts reach the state dir, name no prompt, error text or user, and the CLI
// reads them (cmd/aisathome-gateway).
func TestFailureCountsFromRequests(t *testing.T) {
	dir := t.TempDir()
	g := newTestGateway(t, Config{StateDir: dir, DefaultMaxTokens: 100, MaxMaxTokens: 1000,
		Keys:       map[string]KeyInfo{"user-key": {User: "alice"}},
		NodeTokens: map[string]NodeToken{"node-token": {Operator: "op1", OperatorTerms: OperatorTermsVersion}}})
	closed := false
	defer func() {
		if !closed {
			g.Close()
		}
	}()
	srv := httptest.NewServer(g.Handler())
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := http.Header{}
	h.Set("Authorization", "Bearer node-token")
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/node/connect", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	write := func(m protocol.Msg) { b, _ := json.Marshal(m); c.Write(ctx, websocket.MessageText, b) }
	write(protocol.Msg{Type: protocol.TypeHello, NodeID: "n-small", Protocol: protocol.LegacyVersion,
		Models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q3", Roles: []string{"deep"}, Slots: 1, Ctx: 81920}}})
	chunk := func(id, data string) { write(protocol.Msg{Type: protocol.TypeChunk, ReqID: id, Data: []byte(data)}) }
	text := `{"choices":[{"index":0,"delta":{"content":"PROMPT-ANSWER-TEXT"}}]}`
	finish := func(r string) string {
		return `{"choices":[{"index":0,"delta":{},"finish_reason":"` + r + `"}]}`
	}
	done := func(id string, completion int) {
		write(protocol.Msg{Type: protocol.TypeDone, ReqID: id, Usage: &protocol.Usage{PromptTokens: 5, CompletionTokens: completion}})
	}
	// What the node does with each request, by the word the user sent.
	go func() {
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var m protocol.Msg
			json.Unmarshal(b, &m)
			if m.Type != protocol.TypeRequest {
				continue
			}
			var body struct {
				Messages []struct {
					Content string `json:"content"`
				} `json:"messages"`
			}
			json.Unmarshal(m.Body, &body)
			id := m.ReqID
			switch body.Messages[0].Content {
			case "ok":
				chunk(id, text)
				chunk(id, finish("stop"))
				done(id, 1)
			case "maxtokens": // the request's max_tokens (100)
				chunk(id, text)
				chunk(id, finish("length"))
				done(id, 100)
			case "fullctx": // the node's context ran out first
				chunk(id, text)
				chunk(id, finish("length"))
				done(id, 7)
			case "overflow": // before any output
				write(protocol.Msg{Type: protocol.TypeError, ReqID: id, Error: "context_length_exceeded: the request exceeds this node's context"})
			case "parse": // llama-server's error event in the stream, then the stream ends
				chunk(id, text)
				chunk(id, `{"error":{"code":500,"message":"Failed to parse input at pos 3: SECRET-MODEL-OUTPUT","type":"server_error"}}`)
				write(protocol.Msg{Type: protocol.TypeError, ReqID: id, Error: "engine stream ended before the answer was complete"})
			case "badcall":
				chunk(id, `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"f","arguments":"not json"}}]}}]}`)
				chunk(id, finish("tool_calls"))
				done(id, 3)
			case "crash":
				write(protocol.Msg{Type: protocol.TypeError, ReqID: id, Error: "engine returned 500"})
			}
		}
	}()
	waitFor(t, func() bool {
		var n int
		g.editRoutingForTest(func(rs *routingView) { n = len(rs.node) })
		return n == 1
	})
	ask := func(content string, maxTokens int) int {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"model": "deep", "max_tokens": maxTokens,
			"messages": []any{map[string]any{"role": "user", "content": content}}})
		req, _ := http.NewRequest("POST", srv.URL+"/v1/chat/completions", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer user-key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, w := range []string{"ok", "ok", "maxtokens", "fullctx", "overflow", "parse", "badcall", "crash"} {
		ask(w, 100)
	}
	if code := ask(strings.Repeat("too long ", 60000), 100); code != http.StatusBadRequest { // ~120k tokens > 81,920
		t.Fatalf("too long: HTTP %d", code)
	}

	g.fails.mu.Lock()
	st := g.fails.snapshotLocked()
	g.fails.mu.Unlock()
	if len(st.Days) != 1 {
		t.Fatalf("days %+v", st.Days)
	}
	rows := map[string]*FailureRow{}
	for _, r := range st.Days[0].Rows {
		rows[r.Node] = r
	}
	small := rows["n-small"]
	want := map[string]int{kindOK: 3, kindLengthMax: 1, kindLengthContext: 1, kindBadToolCalls: 1,
		"failed:context_length_exceeded": 1, "failed:tool_call_parse": 1, "failed:engine returned 500": 1}
	if small == nil || small.Model != "qwen3.8-27b-q3" || small.Ctx != 81920 || fmt.Sprint(small.Kinds) != fmt.Sprint(want) {
		t.Fatalf("n-small %+v, want kinds %v", small, want)
	}
	if r := rows[failuresNoNode]; r == nil || r.Model != "deep" || r.Kinds["refused:too_long"] != 1 {
		t.Fatalf("refusals %+v", r)
	}
	// A refusal for a name no node offered keeps none of what the client typed.
	g.countRefusal(&route{}, "my secret plan", "queue_full")
	g.fails.mu.Lock()
	unknown := g.fails.snapshotLocked().Days[0].Rows
	g.fails.mu.Unlock()
	for _, r := range unknown {
		if strings.Contains(r.Model, "secret") || (r.Node == failuresNoNode && r.Model != "deep" && r.Model != "(unknown)") {
			t.Fatalf("refusal row %+v", r)
		}
	}

	closed = true
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, FailuresFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"PROMPT", "SECRET", "too long", "alice", "user-key", "op1", "Failed to parse", "exceeds this node"} {
		if strings.Contains(string(raw), s) {
			t.Fatalf("the counts name %q: %s", s, raw)
		}
	}
	if days, err := ReadFailures(filepath.Join(dir, FailuresFile)); err != nil || len(days) != 1 || len(days[0].Rows) != 3 { // n-small, deep and (unknown) refusals
		t.Fatalf("read back %v %+v", err, days)
	}
}

// attemptKinds tells the client's leaving, preemption, a guard stop and the gateway's own busy state
// apart from the node's failures.
func TestAttemptKinds(t *testing.T) {
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	live := context.Background()
	for _, c := range []struct {
		ctx  context.Context
		err  error
		want string
	}{
		{live, errPreempted, kindPreempted},
		{live, &guardError{}, kindBlocked},
		{live, errGatewayBusy, kindGatewayBusy},
		{live, errClientSlow, kindCancelled},
		{gone, errors.New("node disconnected"), kindCancelled},
		{live, errors.New("node disconnected"), "failed:node disconnected"},
		{live, errors.New("node stalled"), "failed:node stalled"},
		{live, errors.New("free text from a node: PROMPT"), "failed:node error"},
		{live, errors.New("engine stream ended early"), "failed:engine stream ended early"}, // onError's error is the category
	} {
		rl := &relay{ctx: c.ctx}
		if got := rl.attemptKinds(c.err); len(got) != 1 || got[0] != c.want {
			t.Errorf("%v: %v, want %s", c.err, got, c.want)
		}
	}
}
