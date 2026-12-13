// SPDX-License-Identifier: Apache-2.0
package count

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/aisathome/aisathome/gateway/internal/tokenizer"
)

// The counter reads what clients send (the request it renders) and what nodes answer (the chunks it
// gathers). The targets below hold it to what credit relies on for any of that: it returns, it
// renders the same request the same way, and the prompt ends where the answer starts. `go test`
// runs the seeds; the nightly workflow fuzzes each for a while (.github/workflows/stress.yml).

var bodySeeds = []string{
	`{}`, `null`, `{"messages":[]}`, `{"messages":"x"}`, `{"messages":[1,null,"x",{"role":7},{"role":"user","content":7}]}`,
	`{"messages":[{"role":"user","content":"first"},{"role":"assistant","content":"one","reasoning_content":"EARLIER"},{"role":"user","content":"second"}]}`,
	`{"chat_template_kwargs":{"preserve_reasoning":"x","enable_thinking":false,"reasoning_effort":"low"},"messages":[{"role":"user","content":"hi"}]}`,
	`{"reasoning_effort":"medium","chat_template_kwargs":{"preserve_thinking":null},"messages":[{"role":"system","content":"be brief"}]}`,
	`{"tools":[{"type":"function","function":{"name":"read","parameters":{"<":"&"}}}],"messages":[{"role":"user","content":"Read notes.txt."},` +
		`{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{\"path\":\"notes.txt\",\"n\":[1,{\"a\":2}]}"}}]},` +
		`{"role":"tool","tool_call_id":"c1","content":"The notes say: buy milk."},{"role":"tool","content":"<tool_response>x</tool_response>"}]}`,
	`{"messages":[{"role":"user","content":"x"},{"role":"assistant","tool_calls":[{"name":"f","arguments":{"b":1,"a":"s"}},"bad",{"function":7}]}]}`,
	`{"messages":[{"role":"user","content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"x"}},{"video":"v"},{"text":7}]}]}`,
	`{"messages":[{"role":"user","content":"Read notes.txt."},{"role":"assistant","content":[{"type":"text","text":"The notes"},{"type":"text","text":"say to buy"}]}]}`,
	`{"messages":[{"role":"assistant","content":"","reasoning_content":"The user wants a summary."}]}`,
}

// templateSeeds are the request bodies of the template fixture (TestRenderPromptMatchesTemplate).
func templateSeeds(f *testing.F) []string {
	raw, err := os.ReadFile("../../testdata/qwen38-template-fixture.json")
	if err != nil {
		f.Fatal(err)
	}
	var fx struct {
		Cases []struct {
			Body json.RawMessage `json:"body"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		f.Fatal(err)
	}
	var out []string
	for _, c := range fx.Cases {
		out = append(out, string(c.Body))
	}
	return out
}

// FuzzRenderPrompt: any request body renders, twice the same, and the prompt ends with the
// generation prompt: an open thinking part when the request thinks, an empty one when it does not.
func FuzzRenderPrompt(f *testing.F) {
	for _, s := range append(bodySeeds, templateSeeds(f)...) {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var body map[string]any
		if json.Unmarshal(data, &body) != nil {
			return
		}
		p, a := RenderPrompt(body)
		if again, _ := RenderPrompt(body); again != p {
			t.Fatalf("rendered twice differently:\n%q\n%q", p, again)
		}
		end := "<|im_start|>assistant\n<think>\n\n</think>\n\n"
		if a.thinking {
			end = "<|im_start|>assistant\n<think>\n"
		}
		if !strings.HasSuffix(p, end) {
			t.Fatalf("the prompt does not end with %q: %q", end, p)
		}
		HasPrefill(body)
	})
}

var streamSeeds = []string{
	`{"choices":[{"delta":{"reasoning_content":"Let me think."}}]}` + "\n" + `{"choices":[{"delta":{"content":"Sure. "}}]}` + "\n" +
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"bash","arguments":"{\"cmd\":"}}]}}]}` + "\n" +
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":" \"ls\"}"}}]}}]}` + "\nnot json\n" +
		`{"choices":[{"delta":{"tool_calls":[{"index":999,"function":{"name":"x"}}]}}]}`,
	`{"choices":[{"delta":{"content":"The notes say to buy milk"}}]}` + "\n" + `{"choices":[{"delta":{"content":"."},"finish_reason":"stop"}]}`,
	`{"choices":[{"delta":{"reasoning_content":"The user wants a summary. Short."}}]}` + "\n" + `{"choices":[{"delta":{"content":"Milk."}}]}`,
	`{"choices":[{"delta":{"content":"x"},"logprobs":{"content":[{"token":"x","logprob":-0.1}]}}]}`,
	`{"choices":[{"delta":{"content":"abc"},"finish_reason":"made up"}]}` + "\n" + `{"choices":[{"delta":{"content":"def"},"finish_reason":7}]}`,
	`{"choices":[{"delta":{"tool_calls":[{"index":-1,"function":{"name":"x"}}]}}]}`, `{"choices":[],"usage":{"completion_tokens":9}}`,
	`{"choices":"x"}`, `null`, "",
}

// FuzzMeter: a request and a node's chunks (one per line) are metered and counted with the gateway's
// tokenizer: every part returns, and without a prefill the output counted for credit is the output
// as Text gives it.
func FuzzMeter(f *testing.F) {
	for i, s := range streamSeeds {
		f.Add([]byte(bodySeeds[i%len(bodySeeds)]), []byte(s))
	}
	tok, err := tokenizer.Load("../../testdata/qwen38-mini-tokenizer.json", "")
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, data, stream []byte) {
		var body map[string]any
		json.Unmarshal(data, &body)
		m := NewMeter(body, nil, tok)
		for _, line := range strings.Split(string(stream), "\n") {
			m.Chunk([]byte(line))
		}
		m.Wait()
		if len(m.PromptIDs) != tok.Count(m.Prompt) {
			t.Fatalf("%d prompt ids, %d counted", len(m.PromptIDs), tok.Count(m.Prompt))
		}
		gen, next := m.Text()
		m.Conversations(next)
		m.Empty()
		for _, closeThink := range []bool{true, false} {
			counted := m.Generated(&m.Output, closeThink)
			tok.Count(counted)
			tok.Count(m.GeneratedReasoning(&m.Output))
			if closeThink && !HasPrefill(body) && counted != gen {
				t.Fatalf("counted %q, output %q", counted, gen)
			}
		}
	})
}
