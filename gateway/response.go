// Answer assembly, secret restoration, and safe error categories.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/privacy"
	"github.com/aisathome/aisathome/protocol"
)

// restoreAnswer puts redacted secrets back into the text of a non-streaming answer (never
// into tool arguments; see the restore policy in internal/privacy).
func restoreAnswer(a map[string]any, red *privacy.Redactor) map[string]any {
	if !red.Restoring() {
		return a
	}
	choices, _ := a["choices"].([]any)
	for _, c := range choices {
		cm, _ := c.(map[string]any)
		msg, _ := cm["message"].(map[string]any)
		if msg == nil {
			continue
		}
		for _, f := range []string{"content", "reasoning_content"} {
			if s, ok := msg[f].(string); ok {
				msg[f] = red.Restore(s)
			}
		}
	}
	return a
}

// assemble turns streamed chunks into one non-streaming chat.completion object. With
// logprobs (the request asked for them) the chunks' logprobs are joined in the OpenAI shape:
// choices[0].logprobs = {"content": [one entry per token, in order]} (null if the node sent
// none).
func assemble(id, model string, chunks []json.RawMessage, u protocol.Usage, logprobs bool) map[string]any {
	var content, reasoning strings.Builder
	lp := map[string][]json.RawMessage{} // logprobs: "content" (and e.g. "refusal") → entries
	finish := "stop"
	type call struct {
		id, typ, name string
		args          strings.Builder
	}
	var calls []*call // by stream index; arguments arrive in pieces
	var legacy *call  // a legacy function_call, in pieces too
	for _, c := range chunks {
		var ch struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
					FunctionCall *struct { // the legacy single call
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function_call"`
				} `json:"delta"`
				FinishReason *string         `json:"finish_reason"`
				Logprobs     json.RawMessage `json:"logprobs"`
			} `json:"choices"`
		}
		if json.Unmarshal(c, &ch) != nil {
			continue
		}
		for _, choice := range ch.Choices {
			if logprobs {
				joinLogprobs(lp, choice.Logprobs)
			}
			content.WriteString(choice.Delta.Content)
			reasoning.WriteString(choice.Delta.ReasoningContent)
			for _, tc := range choice.Delta.ToolCalls {
				if tc.Index < 0 || tc.Index > 255 {
					continue
				}
				for len(calls) <= tc.Index {
					calls = append(calls, &call{typ: "function"})
				}
				k := calls[tc.Index]
				if tc.ID != "" {
					k.id = tc.ID
				}
				if tc.Type != "" {
					k.typ = tc.Type
				}
				if tc.Function.Name != "" {
					k.name = tc.Function.Name
				}
				k.args.WriteString(tc.Function.Arguments)
			}
			if fc := choice.Delta.FunctionCall; fc != nil {
				if legacy == nil {
					legacy = &call{}
				}
				if fc.Name != "" {
					legacy.name = fc.Name
				}
				legacy.args.WriteString(fc.Arguments)
			}
			if choice.FinishReason != nil {
				finish = *choice.FinishReason
			}
		}
	}
	msg := map[string]any{"role": "assistant", "content": content.String()}
	if reasoning.Len() > 0 {
		msg["reasoning_content"] = reasoning.String()
	}
	if len(calls) > 0 {
		var tcs []any
		for _, k := range calls {
			tcs = append(tcs, map[string]any{"id": k.id, "type": k.typ,
				"function": map[string]any{"name": k.name, "arguments": k.args.String()}})
		}
		msg["tool_calls"] = tcs
	}
	if legacy != nil { // in the shape it came in (the guard checks it as a call)
		msg["function_call"] = map[string]any{"name": legacy.name, "arguments": legacy.args.String()}
	}
	if (len(calls) > 0 || legacy != nil) && content.Len() == 0 {
		msg["content"] = nil // as OpenAI returns it for pure tool calls
	}
	choice := map[string]any{"index": 0, "message": msg, "finish_reason": finish}
	if logprobs {
		choice["logprobs"] = nil
		if len(lp) > 0 {
			choice["logprobs"] = lp
		}
	}
	return map[string]any{
		"id": "chatcmpl-" + id, "object": "chat.completion", "created": time.Now().Unix(), "model": model,
		"choices": []any{choice},
		"usage": map[string]any{"prompt_tokens": u.PromptTokens, "completion_tokens": u.CompletionTokens,
			"total_tokens":          u.PromptTokens + u.CompletionTokens,
			"prompt_tokens_details": map[string]any{"cached_tokens": u.CachedTokens}},
	}
}

// joinLogprobs appends one chunk's logprobs object ({"content": [...]}) to lp. Fields that
// are not arrays (null) or not OpenAI's ("content", "refusal") are skipped.
func joinLogprobs(lp map[string][]json.RawMessage, raw json.RawMessage) {
	var obj map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &obj) != nil {
		return
	}
	for k, v := range obj {
		var entries []json.RawMessage
		if (k != "content" && k != "refusal") || json.Unmarshal(v, &entries) != nil || entries == nil {
			continue // only the fields of OpenAI's shape
		}
		lp[k] = append(lp[k], entries...)
	}
}

// wantsLogprobs reports whether a chat request asked for logprobs (OpenAI: "logprobs": true).
func wantsLogprobs(body map[string]any) bool { return body["logprobs"] == true }

// dropLogprobs removes logprobs from a streamed chunk: for a request that did not ask for
// them (a node sent them anyway), and for pieces a guard holds back. Unparseable chunks and
// chunks without logprobs come back unchanged.
func dropLogprobs(raw []byte) []byte {
	if !bytes.Contains(raw, []byte(`"logprobs"`)) {
		return raw
	}
	var c map[string]any
	if json.Unmarshal(raw, &c) != nil {
		return raw
	}
	choices, _ := c["choices"].([]any)
	changed := false
	for _, ch := range choices {
		if cm, ok := ch.(map[string]any); ok {
			if _, has := cm["logprobs"]; has {
				delete(cm, "logprobs")
				changed = true
			}
		}
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(c)
	if err != nil {
		return raw
	}
	return out
}

// withModel makes a streamed chunk name model, the name the answering node offers its model
// under (qwen3.8-27b, qwen3.8-27b-q3), so that a request for a role ("deep") shows which model
// answered. llama-server already names the model it was asked for, which the gateway sets to
// that name (run), and such chunks pass unchanged; a chunk that names another (an engine's own
// file name, say) or none is rewritten. Unparseable chunks pass unchanged.
func withModel(raw []byte, model string) []byte {
	want, _ := json.Marshal(model)
	if model == "" || bytes.Contains(raw, append([]byte(`"model":`), want...)) {
		return raw
	}
	var c map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber() // numbers pass as written
	if d.Decode(&c) != nil || c == nil {
		return raw
	}
	c["model"] = model
	out, err := json.Marshal(c)
	if err != nil {
		return raw
	}
	return out
}

var engineStatusRe = regexp.MustCompile(`engine returned \d{3}`)

// nodeErrCategory is the category of a node's error frame: from its code (protocol.Code...) when
// it has one, else from its text (errCategory, for nodes before protocol.FeatureErrorCodes). Both
// give the same category for the same failure; a code this gateway does not know is a node error.
func nodeErrCategory(m protocol.Msg) string {
	switch m.Code {
	case "":
		return errCategory(m.Error)
	case protocol.CodeContextLengthExceeded:
		return "context_length_exceeded"
	case protocol.CodeEngineStatus:
		if m.Status >= 100 && m.Status <= 999 { // what engineStatusRe takes from the text
			return fmt.Sprintf("engine returned %d", m.Status)
		}
	case protocol.CodeEngineUnreachable:
		return "engine unreachable"
	case protocol.CodeEngineStalled:
		return "engine stalled"
	case protocol.CodeEngineStreamEnded:
		return "engine stream ended early"
	case protocol.CodePaused:
		return "node paused"
	}
	return "node error" // protocol.CodeCancelled and protocol.CodeInternal too, as their texts
}

// knownFeatures returns those of a node's features (hello) that this gateway knows, each once.
func knownFeatures(fs []string) []string {
	var out []string
	for _, f := range protocol.Features() {
		if slices.Contains(fs, f) {
			out = append(out, f)
		}
	}
	return out
}

// errCategory reduces an error from a node to a fixed category. Node text is untrusted and
// may quote the prompt (older nodes forward engine response bodies), so it is never logged
// or passed on as is.
func errCategory(msg string) string {
	switch {
	case isContextOverflow(msg):
		return "context_length_exceeded"
	case engineStatusRe.MatchString(msg):
		return engineStatusRe.FindString(msg)
	case strings.Contains(msg, "engine unreachable"):
		return "engine unreachable"
	case strings.Contains(msg, "engine stalled"):
		return "engine stalled"
	case strings.Contains(msg, "ended before the answer was complete"), msg == "engine stream ended early": // the category again (onError's error)
		return "engine stream ended early"
	case msg == "node paused", msg == "node disconnected", msg == "node stalled", msg == "client too slow",
		msg == "node sent more output than requested", msg == "node token's buffer share full", msg == "context canceled":
		return msg
	}
	return "node error"
}

// isContextOverflow recognises llama-server's context errors: before generation (HTTP 400,
// "exceed_context_size_error") and during it ("Context size has been exceeded").
func isContextOverflow(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "context_length_exceeded") || strings.Contains(m, "exceed_context_size_error") ||
		strings.Contains(m, "exceeds the available context") ||
		strings.Contains(m, "context size has been exceeded")
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }
