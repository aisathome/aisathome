// SPDX-License-Identifier: Apache-2.0
package modelcheck

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// agentBody is an agent's request as a node gets it, in the structure an opencode session sends
// (system prompt, a conversation, tools, its sampling and max_tokens), with made-up content.
const agentBody = `{"model":"qwen3.8-27b","stream":true,"stream_options":{"include_usage":true},
 "max_tokens":32000,"temperature":0.55,"top_p":1,"reasoning_effort":"high",
 "tool_choice":"auto",
 "tools":[{"type":"function","function":{"name":"read","description":"Read a file.","parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}},
          {"type":"function","function":{"name":"bash","description":"Run a command.","parameters":{"type":"object","properties":{"command":{"type":"string"}}}}}],
 "messages":[{"role":"system","content":"You are an agent. Example system prompt."},
             {"role":"user","content":"The task: example task text."},
             {"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{\"path\":\"a\"}"}}]},
             {"role":"tool","tool_call_id":"c1","content":"file content"}]}`

func agentShape(t *testing.T) Shape {
	t.Helper()
	s, err := ShapeOf([]byte(agentBody))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// ShapeOf keeps every field a node sees but the check's own, and of the messages only the system
// prompt: the conversation and its task are dropped.
func TestShapeOf(t *testing.T) {
	s := agentShape(t)
	m, err := s.Fields()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"model", "stream", "stream_options"} {
		if _, ok := m[k]; ok {
			t.Errorf("the shape keeps %q", k)
		}
	}
	for _, k := range []string{"max_tokens", "temperature", "top_p", "reasoning_effort", "tool_choice", "tools"} {
		if _, ok := m[k]; !ok {
			t.Errorf("the shape lacks %q", k)
		}
	}
	if msgs := m["messages"].([]any); len(msgs) != 1 || strings.Contains(string(s), "example task") || strings.Contains(string(s), "file content") {
		t.Errorf("messages %v", m["messages"])
	}
	if !s.HasTools() || !s.Sampled() || !s.Thinking() {
		t.Errorf("tools %v sampled %v thinking %v", s.HasTools(), s.Sampled(), s.Thinking())
	}
	// A field no node sees is not taken (the gateway's privacy filter would have dropped it).
	if s2, err := ShapeOf([]byte(`{"user":"someone","messages":[{"role":"user","content":"x"}],"temperature":0}`)); err != nil || s2 != `{"temperature":0}` || s2.Sampled() {
		t.Errorf("shape %q %v", s2, err)
	}
	if _, err := ShapeOf([]byte(`[]`)); err == nil {
		t.Error("a list is not a request body")
	}
	for _, bad := range []Shape{`{"logprobs":true}`, `{"model":"x"}`, `{"messages":[{"role":"robot"}]}`, `{"messages":{}}`, `[1]`} {
		if bad.Validate() == nil {
			t.Errorf("shape %s accepted", bad)
		}
	}
	off := Shape(`{"chat_template_kwargs":{"enable_thinking":false},"temperature":0}`)
	if off.Thinking() || off.Sampled() || off.HasTools() {
		t.Errorf("thinking off, greedy, no tools: %v %v %v", off.Thinking(), off.Sampled(), off.HasTools())
	}
}

// The bodies of a request in a shape: the probe is the shape with the prompt as its last message and
// n_probs; a run streams it with the reference's max_tokens; a recording is that, greedy. A format-1
// request keeps its fixed body.
func TestShapeBody(t *testing.T) {
	rq := Request{MaxTokens: 32, TopLogprobs: 20, Thinking: true, Shape: agentShape(t)}
	probe, err := rq.Body("the prompt", ForProbe)
	if err != nil {
		t.Fatal(err)
	}
	msgs := probe["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" || !reflect.DeepEqual(msgs[1], map[string]any{"role": "user", "content": "the prompt"}) {
		t.Errorf("probe messages %v", msgs)
	}
	if probe["n_probs"] != 20 || probe["logprobs"] != nil || probe["top_logprobs"] != nil || probe["max_tokens"] != 32000.0 ||
		probe["temperature"] != 0.55 || probe["stream"] != nil {
		t.Errorf("probe %v", probe)
	}
	run, _ := rq.Body("the prompt", ForRun)
	if run["stream"] != true || run["max_tokens"] != 32 || run["temperature"] != 0.55 || run["top_p"] != 1.0 || run["n_probs"] != 20 {
		t.Errorf("run %v", run)
	}
	rec, _ := rq.Body("the prompt", ForRecord)
	if rec["stream"] != true || rec["max_tokens"] != 32 || rec["temperature"] != 0 || rec["top_p"] != nil || rec["tools"] == nil || rec["reasoning_effort"] != "high" {
		t.Errorf("record %v", rec)
	}
	// The shape is not changed by a body made from it.
	if again, _ := rq.Body("other", ForProbe); len(again["messages"].([]any)) != 2 {
		t.Errorf("the shape grew: %v", again["messages"])
	}
	// A shape's own lower limit and its n are kept.
	small := Request{MaxTokens: 32, TopLogprobs: 20, Thinking: true, Shape: `{"max_tokens":8,"n":1,"temperature":0.6}`}
	if rec, _ := small.Body("x", ForRecord); rec["max_tokens"] != 8 || rec["n"] != 1.0 {
		t.Errorf("record in a shape with max_tokens 8: %v", rec)
	}
	if s, _ := ShapeOf([]byte(`{"n":1,"messages":[]}`)); s != `{"n":1}` {
		t.Errorf("n dropped: %s", s)
	}
	legacy, _ := DefaultRequest.Body("hi", ForProbe)
	b, _ := json.Marshal(legacy)
	if string(b) != `{"chat_template_kwargs":{"enable_thinking":false},"logprobs":true,"messages":[{"content":"hi","role":"user"}],"temperature":0,"top_logprobs":20}` {
		t.Errorf("format-1 probe %s", b)
	}
}

// A probe's frame is the frame of the request its shape was taken from; another tool, sampling or
// max_tokens is another frame. The check's own fields are not part of it.
func TestFrameSum(t *testing.T) {
	var src map[string]any
	json.Unmarshal([]byte(agentBody), &src)
	rq := Request{MaxTokens: 32, TopLogprobs: 20, Thinking: true, Shape: agentShape(t)}
	probe, _ := rq.Body("a secret prompt", ForProbe)
	probe["model"], probe["stream"] = "qwen3.8-27b", true
	if FrameSum(probe) != FrameSum(src) || rq.Shape.FrameSum() != FrameSum(src) {
		t.Error("the probe's frame is not its source's")
	}
	src["logprobs"], src["top_logprobs"] = true, 20 // cover
	if FrameSum(src) != FrameSum(probe) {
		t.Error("cover changed the frame")
	}
	for k, v := range map[string]any{"temperature": 0.6, "max_tokens": 16384.0, "tool_choice": "required"} {
		var c map[string]any
		json.Unmarshal([]byte(agentBody), &c)
		c[k] = v
		if FrameSum(c) == FrameSum(probe) {
			t.Errorf("%s changed, frame the same", k)
		}
	}
}
