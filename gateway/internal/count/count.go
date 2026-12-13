// Package count holds the gateway's own token counts (credit): the prompt is the request the
// gateway forwarded, rendered with the model's chat template (Qwen3.8's chat_template.jinja,
// rewritten here in Go); the output is the text, reasoning and tool calls the gateway relayed.
// Nodes report their own counts too; with a tokenizer configured those are only recorded for
// comparison, never used for credit.
//
// The rendering follows the template closely but is not a Jinja engine: tool definitions are
// written with sorted keys (as the node receives them from the gateway), and images count as
// their three marker tokens. Small differences cost a token or two per message.
//
// The gateway records what a Meter gathers (usage, credit, the prefix cache); this package only
// renders the prompt and gathers the output.
//
// SPDX-License-Identifier: Apache-2.0
package count

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/aisathome/aisathome/gateway/internal/tokenizer"
)

const (
	effortXHigh = "Reasoning effort is set to xhigh. Please think carefully through the task, validate key assumptions, consider plausible alternatives, and prioritize correctness, consistency, and clarity in the final answer."
	effortLow   = "Reasoning effort is set to low. Keep your thinking brief and focused, moving directly to the conclusion without unnecessary elaboration."
	toolsHead   = "# Tools\n\nYou have access to the following functions:\n\n<tools>"
	toolsTail   = "\n\nIf you choose to call a function ONLY reply in the following format with NO suffix:\n\n<tool_call>\n<function=example_function_name>\n<parameter=example_parameter_1>\nvalue_1\n</parameter>\n<parameter=example_parameter_2>\nThis is the value for the second parameter\nthat can span\nmultiple lines\n</parameter>\n</function>\n</tool_call>\n\n<IMPORTANT>\nReminder:\n- Function calls MUST follow the specified format: an inner <function=...></function> block must be nested within <tool_call></tool_call> XML tags\n- Required parameters MUST be specified\n- You may provide optional reasoning for your function call in natural language BEFORE the function call, but NOT after\n- If there is no function call available, answer the question like normal with your current knowledge and do not tell the user about function calls\n</IMPORTANT>"
)

// Args are the chat template's switches a request may set (chat_template_kwargs, or
// reasoning_effort at the top level).
type Args struct {
	thinking, preserve bool
	effort             string
}

// argsOf reads the switches as the node's llama-server applies them. Earlier turns'
// reasoning: the installer starts llama-server with --no-reasoning-preserve,
// which in llama.cpp v0.5.0 sets the server's preserve_reasoning kwarg to false; a request's
// chat_template_kwargs replace the server's per key. A boolean preserve_reasoning becomes the
// template's preserve_thinking; a preserve_thinking in the request is passed as given and wins
// (the template preserves only on exactly true, or when it is undefined).
func argsOf(body map[string]any) Args {
	a := Args{thinking: true, preserve: false, effort: "xhigh"}
	if e, ok := body["reasoning_effort"].(string); ok {
		a.effort = e
	}
	if kw, ok := body["chat_template_kwargs"].(map[string]any); ok {
		if v, ok := kw["enable_thinking"].(bool); ok {
			a.thinking = v
		}
		if v, set := kw["preserve_thinking"]; set {
			a.preserve = v == true
		} else if v, set := kw["preserve_reasoning"]; set {
			b, isBool := v.(bool)
			a.preserve = b || !isBool // not a boolean: not applied, preserve_thinking stays undefined
		}
		if e, ok := kw["reasoning_effort"].(string); ok {
			a.effort = e
		}
	}
	return a
}

// RenderPrompt renders the messages and tools of body as the node's engine does, with the
// generation prompt for the assistant's answer.
func RenderPrompt(body map[string]any) (string, Args) {
	a := argsOf(body)
	var b strings.Builder
	instr := ""
	if a.thinking {
		switch a.effort {
		case "low":
			instr = effortLow
		case "medium":
		default:
			instr = effortXHigh
		}
	}
	msgs, _ := body["messages"].([]any)
	msg := func(i int) map[string]any { m, _ := msgs[i].(map[string]any); return m }
	role := func(i int) string { r, _ := msg(i)["role"].(string); return r }
	firstSystem := len(msgs) > 0 && role(0) == "system"
	sysContent := ""
	if firstSystem {
		sysContent = strings.TrimSpace(renderContent(msg(0)["content"]))
	}
	if tools, _ := body["tools"].([]any); len(tools) > 0 {
		b.WriteString("<|im_start|>system\n")
		if instr != "" {
			b.WriteString(instr + "\n\n")
		}
		b.WriteString(toolsHead)
		for _, t := range tools {
			b.WriteString("\n" + pyJSON(t))
		}
		b.WriteString("\n</tools>" + toolsTail)
		if sysContent != "" {
			b.WriteString("\n\n" + sysContent)
		}
		b.WriteString("<|im_end|>\n")
	} else if sysContent != "" {
		b.WriteString("<|im_start|>system\n")
		if instr != "" {
			b.WriteString(instr + "\n\n")
		}
		b.WriteString(sysContent + "<|im_end|>\n")
	} else if instr != "" {
		b.WriteString("<|im_start|>system\n" + instr + "<|im_end|>\n")
	}
	lastQuery := len(msgs) - 1
	for i := len(msgs) - 1; i >= 0; i-- {
		if role(i) == "user" {
			c := strings.TrimSpace(renderContent(msg(i)["content"]))
			if !(strings.HasPrefix(c, "<tool_response>") && strings.HasSuffix(c, "</tool_response>")) {
				lastQuery = i
				break
			}
		}
	}
	for i := range msgs {
		m := msg(i)
		content := strings.TrimSpace(renderContent(m["content"]))
		switch role(i) {
		case "user":
			b.WriteString("<|im_start|>user\n" + content + "<|im_end|>\n")
		case "assistant":
			reasoning, _ := m["reasoning_content"].(string)
			if a.preserve || i > lastQuery {
				b.WriteString("<|im_start|>assistant\n<think>\n" + strings.TrimSpace(reasoning) + "\n</think>\n\n" + content)
			} else {
				b.WriteString("<|im_start|>assistant\n" + content)
			}
			calls, _ := m["tool_calls"].([]any)
			var cs []ToolCall
			for _, c := range calls {
				cm, _ := c.(map[string]any)
				if f, ok := cm["function"].(map[string]any); ok {
					cm = f
				}
				name, _ := cm["name"].(string)
				args, _ := cm["arguments"].(string)
				if args == "" {
					if o, ok := cm["arguments"].(map[string]any); ok {
						args = string(mustJSON(o))
					}
				}
				cs = append(cs, ToolCall{Name: name, Args: args})
			}
			b.WriteString(renderCalls(content, cs))
			b.WriteString("<|im_end|>\n")
		case "tool":
			if i > 0 && role(i-1) != "tool" {
				b.WriteString("<|im_start|>user")
			}
			b.WriteString("\n<tool_response>\n" + content + "\n</tool_response>")
			if i == len(msgs)-1 || role(i+1) != "tool" {
				b.WriteString("<|im_end|>\n")
			}
		}
	}
	b.WriteString("<|im_start|>assistant\n")
	if a.thinking {
		b.WriteString("<think>\n")
	} else {
		b.WriteString("<think>\n\n</think>\n\n")
	}
	return b.String(), a
}

// renderContent is the template's render_content: a string, or the text of content parts.
func renderContent(c any) string {
	switch v := c.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, p := range v {
			pm, _ := p.(map[string]any)
			typ, _ := pm["type"].(string)
			switch {
			case pm["image"] != nil || pm["image_url"] != nil || typ == "image" || typ == "image_url":
				b.WriteString("<|vision_start|><|image_pad|><|vision_end|>")
			case pm["video"] != nil || typ == "video":
				b.WriteString("<|vision_start|><|video_pad|><|vision_end|>")
			default:
				t, _ := pm["text"].(string)
				b.WriteString(t)
			}
		}
		return b.String()
	}
	return ""
}

type ToolCall struct{ Name, Args string }

// renderCalls writes tool calls as the template does: one <parameter> per argument, strings
// as they are and other values as JSON.
func renderCalls(content string, calls []ToolCall) string {
	var b strings.Builder
	for i, c := range calls {
		switch {
		case i > 0:
			b.WriteString("\n<tool_call>\n<function=" + c.Name + ">\n")
		case strings.TrimSpace(content) != "":
			b.WriteString("\n\n<tool_call>\n<function=" + c.Name + ">\n")
		default:
			b.WriteString("<tool_call>\n<function=" + c.Name + ">\n")
		}
		for _, kv := range orderedObject(c.Args) {
			v := kv.raw
			var s string
			if json.Unmarshal(v, &s) == nil {
				v = []byte(s)
			} else {
				v = []byte(pyJSONRaw(v))
			}
			b.WriteString("<parameter=" + kv.key + ">\n" + string(v) + "\n</parameter>\n")
		}
		b.WriteString("</function>\n</tool_call>")
	}
	return b.String()
}

type keyRaw struct {
	key string
	raw json.RawMessage
}

// orderedObject returns the members of a JSON object in their order (nil if s is not one).
func orderedObject(s string) []keyRaw {
	d := json.NewDecoder(strings.NewReader(s))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var out []keyRaw
	for d.More() {
		t, err := d.Token()
		k, ok := t.(string)
		if err != nil || !ok {
			return out
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return out
		}
		out = append(out, keyRaw{k, v})
	}
	return out
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// pyJSON writes v as Jinja's tojson does (Python's separators ", " and ": ", no HTML
// escaping), with keys sorted as encoding/json sends them to the node.
func pyJSON(v any) string {
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	e.Encode(v)
	return pyJSONRaw(bytes.TrimSpace(buf.Bytes()))
}

// pyJSONRaw rewrites compact JSON with Python's separators, keeping key order.
func pyJSONRaw(raw []byte) string {
	var b strings.Builder
	inStr, esc := false, false
	for _, c := range raw {
		if inStr {
			b.WriteByte(c)
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
			b.WriteByte(c)
		case ',':
			b.WriteString(", ")
		case ':':
			b.WriteString(": ")
		case ' ', '\n', '\r', '\t':
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// ---------------------------------------------------------------- the meter of one request

// maxMetered bounds the output text kept per request for counting (far above any real
// answer: max_tokens is capped at 32,768).
const maxMetered = 1 << 20

// Meter collects what one request costs the node: the rendered prompt (tokenized in the
// background while the node works) and the output the gateway relays.
type Meter struct {
	ready     chan struct{}
	Prompt    string
	args      Args
	Hashes    []uint64 // the prompt's block hashes, when rendered before routing (nil = not)
	PromptIDs []int32  // with a tokenizer
	Forms     []string // an ended answer's conversation as later prompts start (Conversations), once metered
	prefill   *prefill // the request ends with an assistant message the engine continues, or nil

	Output // all the output the node sent
}

// Wait waits until the prompt is rendered and, with a tokenizer, counted. Prompt, Hashes and
// PromptIDs may be read after it.
func (m *Meter) Wait() { <-m.ready }

// Thinking reports whether the request's answer starts with thinking (enable_thinking).
func (m *Meter) Thinking() bool { return m.args.thinking }

// HasPrefill reports whether body ends with an assistant message the engine continues
// (prefillOf).
func HasPrefill(body map[string]any) bool { return prefillOf(body) != nil }

// prefill is a request's last message when it is the assistant's (opencode's notice at its step
// limit, for one): llama-server continues that message (prefill_assistant, its default) instead
// of starting a new answer, and llama.cpp v0.5.0 (b11146) streams the message back at the start
// of the answer, as if generated; b12342 does not. That text came with the request: it is not
// output. Its parts are as the template renders them.
type prefill struct {
	reasoning, content string
	parts              string // content given as text parts, joined as llama.cpp may stream them back
	thinking           bool   // only reasoning was given: the engine goes on with it, the answer's thinking is open
}

// prefillOf is body's prefill, chosen as llama-server does (continue_final_message "auto"; a node
// is never sent that field): a last message from the assistant without tool calls (with them the
// engine refuses the request). It continues the reasoning when the message has reasoning and no
// content, else the content.
func prefillOf(body map[string]any) *prefill {
	msgs, _ := body["messages"].([]any)
	if len(msgs) == 0 {
		return nil
	}
	m, _ := msgs[len(msgs)-1].(map[string]any)
	if r, _ := m["role"].(string); r != "assistant" {
		return nil
	}
	if calls, _ := m["tool_calls"].([]any); len(calls) > 0 {
		return nil
	}
	reasoning, _ := m["reasoning_content"].(string)
	p := &prefill{reasoning: strings.TrimSpace(reasoning), content: strings.TrimSpace(renderContent(m["content"]))}
	parts, _ := m["content"].([]any)
	var texts []string
	for _, x := range parts {
		pm, _ := x.(map[string]any)
		if t, ok := pm["text"].(string); ok {
			texts = append(texts, t)
		}
	}
	p.parts = strings.TrimSpace(strings.Join(texts, "\n\n"))
	c, _ := m["content"].(string)
	p.thinking = reasoning != "" && c == "" && len(parts) == 0
	return p
}

// Output is generated output (reasoning, answer, tool calls) gathered from streamed chunks.
type Output struct {
	Reasoning, Content strings.Builder
	Calls              []*ToolCall
	size               int
	Finish             string // the last finish_reason the node sent (the gateway's signals.go)
}

// Empty: no generated text at all.
func (m *Output) Empty() bool {
	return m.Reasoning.Len() == 0 && m.Content.Len() == 0 && len(m.Calls) == 0
}

// Rendered is a request's prompt rendered before metering starts (the gateway renders and
// hashes each request once, for routing and credit).
type Rendered struct {
	Prompt string
	Args   Args
	Hashes []uint64 // the prompt's block hashes, kept in the meter for the gateway
	IDs    []int32  // the prompt's tokens, or nil
}

// NewMeter starts metering nb; cp is its conversation if already rendered (nil = render it).
func NewMeter(nb map[string]any, cp *Rendered, tok *tokenizer.Tokenizer) *Meter {
	m := &Meter{ready: make(chan struct{}), prefill: prefillOf(nb)}
	if cp != nil {
		m.Prompt, m.args, m.Hashes, m.PromptIDs = cp.Prompt, cp.Args, cp.Hashes, cp.IDs
	}
	go func() {
		defer close(m.ready)
		if cp == nil {
			m.Prompt, m.args = RenderPrompt(nb)
		}
		if tok != nil && m.PromptIDs == nil {
			m.PromptIDs = tok.Encode(m.Prompt)
		}
	}()
	return m
}

// Chunk takes the generated text of one streamed chunk.
func (m *Output) Chunk(data []byte) {
	if m.size > maxMetered {
		return
	}
	var c struct {
		Choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				ToolCalls        []struct {
					Index    int `json:"index"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
			FinishReason json.RawMessage `json:"finish_reason"` // raw: a wrong type must not hide the chunk's text
		} `json:"choices"`
	}
	if json.Unmarshal(data, &c) != nil {
		return
	}
	for _, ch := range c.Choices {
		if f := finishOf(ch.FinishReason); f != "" {
			m.Finish = f
		}
	}
	// The bound counts the text kept, not the chunk: logprobs (top_logprobs 20 is about 1.5 kB
	// a token) stopped the count of a long answer after some 700 tokens.
	for _, ch := range c.Choices {
		m.Content.WriteString(ch.Delta.Content)
		m.Reasoning.WriteString(ch.Delta.ReasoningContent)
		m.size += len(ch.Delta.Content) + len(ch.Delta.ReasoningContent)
		for _, tc := range ch.Delta.ToolCalls {
			if tc.Index < 0 || tc.Index > 255 {
				continue
			}
			for len(m.Calls) <= tc.Index {
				m.Calls = append(m.Calls, &ToolCall{})
			}
			m.Calls[tc.Index].Name += tc.Function.Name
			m.Calls[tc.Index].Args += tc.Function.Arguments
			m.size += len(tc.Function.Name) + len(tc.Function.Arguments)
		}
	}
}

// finishOf is a chunk's finish_reason as the usage log may keep it: one of the values engines
// send, "other" for any other text (never the node's own words), "" for none.
func finishOf(raw json.RawMessage) string {
	var f string
	if len(raw) == 0 || json.Unmarshal(raw, &f) != nil || f == "" {
		return ""
	}
	switch f {
	case "stop", "length", "tool_calls", "content_filter", "function_call":
		return f
	}
	return "other"
}

// Text is what the model generated after the prompt (reasoning, the end of thinking, the
// answer and its tool calls), and next is how the answer reappears in the next prompt of the
// conversation (for the cache).
func (m *Meter) Text() (gen, next string) {
	return m.render(&m.Output, true)
}

// Conversations is the conversation, the answer included, in each form a later prompt of it can
// start with (the gateway's session.go): next as Text gives it (a tool result follows, and the
// client sends the reasoning back); with empty reasoning (a client that does not send it back: the
// template renders an empty thinking part); and once a new user message follows, without the
// thinking part at all, as the template drops earlier turns' reasoning unless reasoning is
// preserved: the reasoning of every assistant turn, not only this answer's (in a tool loop the
// earlier answers since the last user message carry theirs in this prompt, and lose it then too).
// Duplicates may occur.
func (m *Meter) Conversations(next string) []string {
	out := []string{m.Prompt + next}
	calls := make([]ToolCall, len(m.Calls))
	for k, c := range m.Calls {
		calls[k] = *c
	}
	content := m.Content.String()
	answer := strings.TrimSpace(content) + renderCalls(content, calls) + "<|im_end|>\n"
	if m.args.thinking {
		out = append(out, m.Prompt+"\n</think>\n\n"+answer)
	}
	const start = "<|im_start|>assistant\n"
	if i := strings.LastIndex(m.Prompt, start); !m.args.preserve && i >= 0 {
		out = append(out, withoutReasoning(m.Prompt[:i+len(start)])+answer)
	}
	return out
}

// withoutReasoning is a rendered conversation with each assistant turn's thinking part removed,
// as RenderPrompt renders turns before the last user message (<think>, the reasoning, and the
// </think> with the blank line after it).
func withoutReasoning(p string) string {
	const open, end = "<|im_start|>assistant\n<think>\n", "\n</think>\n\n"
	if !strings.Contains(p, open) {
		return p
	}
	var b strings.Builder
	for {
		i := strings.Index(p, open)
		if i < 0 {
			break
		}
		j := strings.Index(p[i+len(open):], end)
		if j < 0 {
			break
		}
		b.WriteString(p[:i] + "<|im_start|>assistant\n")
		p = p[i+len(open)+j+len(end):]
	}
	b.WriteString(p)
	return b.String()
}

// Generated is o as the engine generated it after this prompt, for counting: as render gives it,
// but after a prefill without the prefill streamed back and without an end of thinking the
// prompt already holds.
func (m *Meter) Generated(o *Output, closeThink bool) string {
	p := m.prefill
	if p == nil {
		gen, _ := m.render(o, closeThink)
		return gen
	}
	calls := make([]ToolCall, len(o.Calls))
	for i, c := range o.Calls {
		calls[i] = *c
	}
	gen := m.GeneratedReasoning(o)
	if p.thinking && closeThink {
		gen += "\n</think>\n\n"
	}
	all := o.Content.String()
	content, ok := strings.CutPrefix(all, p.content)
	if !ok && p.parts != "" {
		content = strings.TrimPrefix(all, p.parts)
	}
	return gen + content + renderCalls(all, calls)
}

// GeneratedReasoning is o's reasoning without a continued message's reasoning streamed back.
func (m *Meter) GeneratedReasoning(o *Output) string {
	if m.prefill == nil {
		return o.Reasoning.String()
	}
	return strings.TrimPrefix(o.Reasoning.String(), m.prefill.reasoning)
}

// render is o as the model generated it after this prompt. closeThink: the end of thinking
// was generated (an answer that broke off during its reasoning has none yet).
func (m *Meter) render(o *Output, closeThink bool) (gen, next string) {
	calls := make([]ToolCall, len(o.Calls))
	for i, c := range o.Calls {
		calls[i] = *c
	}
	content := o.Content.String()
	tc := renderCalls(content, calls)
	think, thinkNext := "", ""
	if m.args.thinking {
		think = o.Reasoning.String()
		if closeThink {
			think += "\n</think>\n\n"
		}
		thinkNext = strings.TrimSpace(o.Reasoning.String()) + "\n</think>\n\n"
	}
	return think + content + tc, thinkNext + strings.TrimSpace(content) + tc + "<|im_end|>\n"
}
