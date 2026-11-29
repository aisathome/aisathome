// Request shapes: probes that look like the traffic a node serves.
//
// A format-1 reference (Format) was recorded with one fixed request: one user message, greedy,
// thinking off, no tools. The gateway's probes were sent that way, and a node that serves only
// science (whose requests always carry an agent's tools) can tell such a request apart from its
// work. A format-2 reference (Format2) carries a Shape: the request a probe is sent as, every field
// a node sees but the prompt, taken from a real request of the traffic the node serves (ShapeOf). A
// probe is then that request with the prompt appended as the last user message (Body).
//
// The reference is recorded greedy (temperature 0) in that shape, streamed as the probe is; the
// probe itself carries the shape's own sampling. llama-server reports each position's top
// probabilities from the model's logits before sampling, so the numbers compare whatever the
// sampling; only the path differs: a sampled answer leaves the greedy one at some position, and
// positions after it are not compared (compare.go, sampled flips).
//
// Probabilities are asked for with llama-server's own n_probs: it refuses "logprobs" on a streamed
// request with tools ("logprobs is not supported with tools + stream", b12342 and b12774), and
// n_probs gives the same top-k entries in the same place of each chunk.
//
// SPDX-License-Identifier: Apache-2.0
package modelcheck

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
)

// Format2 names the format of a reference recorded in a request shape (Request.Shape). Format 1
// readers refuse it, so an older program never compares a shaped reference with an unshaped run.
const Format2 = "aisathome-modelcheck/2"

// Shape is a request shape: a JSON object of the request fields a probe is sent with (shapeFields),
// compact; its "messages" are the messages before the prompt. "" is no shape (format 1). In JSON it
// is the object itself.
type Shape string

func (s Shape) MarshalJSON() ([]byte, error) {
	if s == "" {
		return []byte("null"), nil
	}
	return []byte(s), nil
}

func (s *Shape) UnmarshalJSON(b []byte) error {
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		*s = ""
		return nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil {
		return err
	}
	*s = Shape(buf.String())
	return nil
}

// shapeFields are the request fields a shape may set: what a node sees of a request (the gateway's
// privacy filter keeps no others) but the fields the check sets itself (model, stream,
// stream_options, logprobs, top_logprobs, n_probs).
var shapeFields = map[string]bool{
	"messages": true, "max_tokens": true, "max_completion_tokens": true, "stop": true, "n": true,
	"tools": true, "tool_choice": true, "parallel_tool_calls": true, "response_format": true,
	"grammar": true, "json_schema": true, "chat_template_kwargs": true, "reasoning_effort": true,
	"thinking_budget_tokens": true, "reasoning_budget_tokens": true, "reasoning_budget_message": true,
}

// samplingFields choose among the model's tokens but do not change its logits: a recording leaves
// them out and is greedy; a probe sends them as the shape has them.
var samplingFields = map[string]bool{
	"temperature": true, "top_p": true, "top_k": true, "min_p": true, "typical_p": true, "seed": true,
	"presence_penalty": true, "frequency_penalty": true, "repeat_penalty": true, "repeat_last_n": true,
	"logit_bias": true,
}

// ShapeField reports whether a shape may carry the request field k.
func ShapeField(k string) bool { return shapeFields[k] || samplingFields[k] }

// ownFields are set by the check (or the gateway) on every probe: never part of a shape, nor of a
// frame (FrameSum).
var ownFields = map[string]bool{
	"model": true, "stream": true, "stream_options": true, "logprobs": true, "top_logprobs": true, "n_probs": true,
}

var messageRoles = map[string]bool{"system": true, "developer": true, "user": true, "assistant": true, "tool": true}

// Fields is the shape as a request body (a fresh copy).
func (s Shape) Fields() (map[string]any, error) {
	if s == "" {
		return nil, errors.New("no request shape")
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return nil, fmt.Errorf("request shape: %w", err)
	}
	if m == nil {
		return nil, errors.New("request shape: not an object")
	}
	return m, nil
}

// Validate checks that a shape has only fields a shape may carry and messages a request can have.
func (s Shape) Validate() error {
	m, err := s.Fields()
	if err != nil {
		return err
	}
	for k := range m {
		if !ShapeField(k) {
			return fmt.Errorf("request shape: field %q (the check sets model, stream and the logprobs; others do not reach a node)", k)
		}
	}
	if raw, ok := m["messages"]; ok {
		msgs, ok := raw.([]any)
		if !ok {
			return errors.New("request shape: messages is not a list")
		}
		for i, x := range msgs {
			msg, _ := x.(map[string]any)
			role, _ := msg["role"].(string)
			if !messageRoles[role] {
				return fmt.Errorf("request shape: message %d has no known role", i)
			}
		}
	}
	return nil
}

// Thinking is whether a request of this shape thinks: unless its chat_template_kwargs turn thinking
// off (the chat template's default is on).
func (s Shape) Thinking() bool {
	m, err := s.Fields()
	if err != nil {
		return false
	}
	kw, _ := m["chat_template_kwargs"].(map[string]any)
	return kw["enable_thinking"] != false
}

// Sampled is whether a probe of this shape samples (a temperature above 0, or none: the engine's
// default samples) rather than decoding greedily. "" (format 1) is greedy.
func (s Shape) Sampled() bool {
	m, err := s.Fields()
	if err != nil {
		return false
	}
	t, ok := m["temperature"].(float64)
	return !ok || t > 0
}

// HasTools is whether requests of this shape carry tools.
func (s Shape) HasTools() bool {
	m, err := s.Fields()
	if err != nil {
		return false
	}
	tools, _ := m["tools"].([]any)
	return len(tools) > 0
}

// ShapeOf is the shape of a request body as a node got it (a JSON object): the fields a shape may
// carry, and of its messages only the leading system (or developer) ones. The conversation and its
// task are dropped; the check's own fields too.
func ShapeOf(body []byte) (Shape, error) {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil || m == nil {
		return "", fmt.Errorf("a request body (a JSON object): %v", err)
	}
	out := map[string]any{}
	for k, v := range m {
		if ShapeField(k) && k != "messages" {
			out[k] = v
		}
	}
	msgs, _ := m["messages"].([]any)
	var lead []any
	for _, x := range msgs {
		msg, _ := x.(map[string]any)
		if role, _ := msg["role"].(string); role != "system" && role != "developer" {
			break
		}
		lead = append(lead, msg)
	}
	if len(lead) > 0 {
		out["messages"] = lead
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	s := Shape(b)
	return s, s.Validate()
}

// LoadShape reads a shape file (what `modelcheck shape` writes) and checks it.
func LoadShape(path string) (Shape, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var s Shape
	if err := json.Unmarshal(b, &s); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	if err := s.Validate(); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// BodyMode says what a request body is for.
type BodyMode int

const (
	// ForProbe is the gateway's probe: the shape as it is (its max_tokens and sampling). The gateway
	// adds model, stream and stream_options as it does to every request, and its default max_tokens
	// when the shape has none.
	ForProbe BodyMode = iota
	// ForRun is a node's run of the check (`aisathome-node modelcheck`): the probe, streamed, with
	// max_tokens the reference's.
	ForRun
	// ForRecord is a recording: ForRun, but greedy (the shape's sampling left out, temperature 0).
	ForRecord
)

// Body is the request that asks for one check prompt in rq's shape (a format-2 request), as mode
// says, with the top TopLogprobs probabilities at each position. A format-1 request has the fixed
// body: one user message, temperature 0, thinking as rq says, "logprobs".
func (rq Request) Body(text string, mode BodyMode) (map[string]any, error) {
	user := map[string]any{"role": "user", "content": text}
	if rq.Shape == "" {
		b := map[string]any{
			"messages":             []any{user},
			"temperature":          0,
			"logprobs":             true,
			"top_logprobs":         rq.TopLogprobs,
			"chat_template_kwargs": map[string]any{"enable_thinking": rq.Thinking},
		}
		if mode != ForProbe {
			b["max_tokens"], b["stream"] = rq.MaxTokens, false
		}
		return b, nil
	}
	b, err := rq.Shape.Fields()
	if err != nil {
		return nil, err
	}
	msgs, _ := b["messages"].([]any)
	b["messages"] = append(msgs, user)
	b["n_probs"] = rq.TopLogprobs
	if mode == ForProbe {
		return b, nil
	}
	// The reference's positions, or fewer when the shape's own limit is lower (the probe stops there).
	limit := rq.MaxTokens
	for _, k := range []string{"max_tokens", "max_completion_tokens"} {
		if v, ok := b[k].(float64); ok && v > 0 && int(v) < limit {
			limit = int(v)
		}
	}
	delete(b, "max_completion_tokens")
	b["max_tokens"], b["stream"] = limit, true
	if mode == ForRecord {
		for k := range samplingFields {
			delete(b, k)
		}
		b["temperature"] = 0
	}
	return b, nil
}

// FrameSum is a request's frame, as a hash: every field a node sees but its messages and the
// check's own fields (model, stream, logprobs). A probe in a shape has the frame of the request the
// shape was taken from; the gateway compares it with the requests nodes get (docs/modelcheck.md).
func FrameSum(body map[string]any) string {
	keys := make([]string, 0, len(body))
	for k := range body {
		if k != "messages" && !ownFields[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		v, err := json.Marshal(body[k])
		if err != nil {
			v = []byte("?")
		}
		fmt.Fprintf(h, "%q:%s;", k, v)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// FrameSum is the frame of a probe in this shape ("" without one).
func (s Shape) FrameSum() string {
	m, err := s.Fields()
	if err != nil {
		return ""
	}
	return FrameSum(m)
}
