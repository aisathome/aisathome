// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"testing"

	"github.com/aisathome/aisathome/protocol"
)

// A paused node's refusal is a known category (logged as such, retried on another node).
func TestErrCategoryPaused(t *testing.T) {
	t.Parallel()
	if got := errCategory("node paused"); got != "node paused" {
		t.Fatalf("errCategory(node paused) = %q", got)
	}
	if got := errCategory("node paused: " + "secret prompt text"); got != "node error" {
		t.Fatalf("free text after a known message must not pass: %q", got)
	}
}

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
