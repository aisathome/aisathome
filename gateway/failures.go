// How attempts ended, per node and model, per UTC day (`aisathome-gateway accounts node-failures`): did
// a smaller model or context make requests fail? A 16 GB node serves another model file (UD-Q3_K_XL,
// "qwen3.8-27b-q3") with less context (81,920) than a 24 GB node (UD-IQ4_XS, "qwen3.8-27b", 196,608), so
// the model name is the tier. Before these counts the usage log held only attempts that produced output
// (a context overflow before generation left no record at all), and it does not tell a cut at max_tokens
// from one at the end of the context.
//
// Each attempt on a node counts once, by how it ended:
//
//   - ok: the answer reached the client, finished by the model;
//   - length_max_tokens: finish_reason "length" at the request's max_tokens;
//   - length_context: finish_reason "length" before max_tokens: llama-server stops there when the
//     node's context is full (the gateway may route a request with less room than max_tokens when no
//     node fits it all, routing.go needMin);
//   - failed:<category>: the node or its engine failed the attempt, before or after output, with the
//     category errCategory gives its error (context_length_exceeded, engine returned 500, engine stream
//     ended early, node stalled, node disconnected, ...), or the category of an error event the engine
//     put in its stream: context_length_exceeded, tool_call_parse (llama-server could not parse the
//     model's tool call or reasoning syntax) or engine_error;
//   - cancelled (the client left or did not keep up), preempted (science gave its slot to a person),
//     blocked (a guard stopped the answer), gateway_busy (the gateway's own buffers were full).
//
// bad_tool_calls counts, beside that, answers with at least one tool call the gateway could not use
// (no name, or arguments that are not a JSON object: signals.go), and redone the failed attempts whose
// request the gateway then redid on another node (redo.go): failed minus redone is what ended requests. Requests the gateway refused before
// any node (no node with enough context: too_long, a session's model offline, ...) count as
// refused:<reason> under the node "-" and the model asked for (the session's model, when it continues
// one; "(unknown)" for a name no node offered, so nothing a client typed reaches the file).
//
// The counts themselves, what they keep and their file: internal/failures.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/failures"
	"github.com/aisathome/aisathome/gateway/internal/guard"
)

const (
	kindOK              = "ok"
	kindLengthMax       = "length_max_tokens"
	kindLengthContext   = "length_context"
	kindBadToolCalls    = "bad_tool_calls"
	kindCancelled       = "cancelled"
	kindPreempted       = "preempted"
	kindBlocked         = "blocked"
	kindGatewayBusy     = "gateway_busy"
	kindRedone          = "redone"
	kindFailedPrefix    = "failed:"
	kindRefusedPrefix   = "refused:"
	engineToolCallParse = "tool_call_parse"
	engineErrorEvent    = "engine_error"
)

// FailuresFile is the counts' file in the state dir.
const FailuresFile = failures.File

// FailureRow is one node's and model's counts on one day, and FailureDay one UTC day's rows, as the
// counts' file holds them (internal/failures).
type (
	FailureRow = failures.Row
	FailureDay = failures.Day
)

// ReadFailures reads the saved counts (the state dir's FailuresFile), oldest day first.
func ReadFailures(path string) ([]*FailureDay, error) { return failures.Read(path) }

// engineErrorKind is the category of an error event the engine put in its stream (llama-server sends
// `{"error": {...}}` and ends the stream), or "" when chunk is none. The message is read here and
// dropped: it may quote the model's output.
func engineErrorKind(chunk []byte) string {
	if !bytes.Contains(chunk, []byte(`"error"`)) {
		return ""
	}
	var c struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(chunk, &c) != nil || c.Error == nil {
		return ""
	}
	m := strings.ToLower(c.Error.Message)
	switch {
	case isContextOverflow(m):
		return "context_length_exceeded"
	case strings.Contains(m, "failed to parse"), strings.Contains(m, "parse tool call"):
		return engineToolCallParse
	}
	return engineErrorEvent
}

// attemptKinds is how rl's attempt ended, as counted above, for run's err.
func (rl *relay) attemptKinds(err error) []string {
	if rl.engineErr != "" { // the engine said why, whatever the stream did after
		return []string{kindFailedPrefix + rl.engineErr}
	}
	var flagged *guard.Error
	switch {
	case err == nil:
		kinds := []string{kindOK}
		if rec := rl.final; rec != nil && rec.Signals != nil {
			if rec.Signals.Finish == "length" {
				kinds[0] = kindLengthContext
				// The node's own count, unclamped: the usage record's is bounded by the chunks the gateway
				// saw, and a node that lies about it only mislabels its own cut answers. Without one
				// (a done message may carry no usage), the chunks with text, about one token each.
				out := rl.reportedOut
				if out < 0 {
					out = rl.relayed
				}
				if rl.maxTokens > 0 && out >= rl.maxTokens {
					kinds[0] = kindLengthMax
				}
			}
			if rec.Signals.BadCalls > 0 {
				kinds = append(kinds, kindBadToolCalls)
			}
		}
		return kinds
	case errors.Is(err, errPreempted):
		return []string{kindPreempted}
	case errors.As(err, &flagged):
		return []string{kindBlocked}
	case errors.Is(err, errGatewayBusy):
		return []string{kindGatewayBusy}
	case rl.ctx.Err() != nil, errors.Is(err, errClientSlow):
		return []string{kindCancelled}
	}
	return []string{kindFailedPrefix + errCategory(err.Error())}
}

// countsNow is the clock of the day-bucketed counts (these and /v1/stats' today): Config.Now, else the wall clock.
func (g *Gateway) countsNow() time.Time {
	if g.cfg.Now != nil {
		return g.cfg.Now()
	}
	return time.Now()
}

// countAttempt counts how rl's attempt on its node ended (run, once per attempt).
func (g *Gateway) countAttempt(rl *relay, err error) {
	g.fails.Add(rl.n.id, rl.model, rl.n.modelCtx(rl.model), g.countsNow(), rl.attemptKinds(err)...)
}

// modelCtx is the context n announced for model, or 0.
func (n *nodeConn) modelCtx(model string) int {
	ctx := 0
	for _, m := range n.models { // fixed at the node's hello
		if m.Name == model {
			ctx = m.Ctx
		}
	}
	return ctx
}

// countRefusal counts a request refused before any node, for reason (unavailable).
func (g *Gateway) countRefusal(rt *route, want, reason string) {
	model := want
	if rt.model != "" {
		model = rt.model
	} else {
		g.mu.Lock()
		_, known := g.known[want] // names nodes offered (models and roles), at most maxKnown
		g.mu.Unlock()
		if !known || reason == "unknown_model" {
			model = "(unknown)" // whatever a client typed never reaches the file
		}
	}
	g.fails.Add(failures.NoNode, model, 0, g.countsNow(), kindRefusedPrefix+reason)
}
