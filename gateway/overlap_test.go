// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aisathome/aisathome/gateway/internal/overlap"
	"github.com/aisathome/aisathome/protocol"
)

// The two statistics catch different padding, so both are needed: a copy of the prompt passes
// the degeneracy tails (and any likelihood check) and only the overlap sees it; a loop copies
// nothing and the tails see it.
func TestPaddingAndLoopSeparated(t *testing.T) {
	t.Parallel()
	const prompt = "<|im_start|>user\nProve the lemma price_nonneg: for every allocation of the second-price auction " +
		"the price charged to each bidder is nonnegative, given that every bid is at least the reserve price and " +
		"the reserve price is nonnegative. The definitions are in the file Auction.lean, which also states the " +
		"lemma with sorry. Do not change the statement of the lemma.<|im_end|>\n<|im_start|>assistant\n"
	padded := honestProse + "\n" + prompt
	loop := strings.Repeat("The price is nonnegative because the bid is at least the reserve. ", 40)
	if measureText(honestProse).degenerate() || overlap.Measure(prompt, honestProse, degenMaxBytes).Share() > 0.05 {
		t.Fatal("honest prose flagged")
	}
	if measureText(padded).degenerate() {
		t.Fatal("the padded answer is degenerate: the test no longer shows what only the overlap catches")
	}
	if c := overlap.Measure(prompt, padded, degenMaxBytes); c.Copied != len(strings.Fields(prompt)) {
		t.Fatalf("padded: %+v, want the whole prompt copied", c)
	}
	if !measureText(loop).degenerate() || overlap.Measure(prompt, loop, degenMaxBytes).Share() > 0.05 {
		t.Fatalf("loop: text %+v, copy %+v", measureText(loop), overlap.Measure(prompt, loop, degenMaxBytes))
	}
	// A long text is cut on a character (overlap.CutUTF8): the first byte of an é left alone used
	// to count as an odd character.
	if m := measureText(strings.Repeat("é", degenMaxBytes/2) + "aé"); m.Odd != 0 {
		t.Fatalf("a cut é counted: %+v", m)
	}
}

// The overlap is taken from the text that earns credit: the meter's generated text against its
// rendered prompt, for an answer that can earn credit only, and a continued message streamed
// back (llama.cpp b11146) is not a copy.
func TestCountOutputOverlap(t *testing.T) {
	t.Parallel()
	g := newTestGateway(t, Config{TokenizerFile: "testdata/qwen38-mini-tokenizer.json"})
	defer g.Close()
	const task = "Prove the lemma price_nonneg: for every allocation of the second-price auction the price charged to each bidder is nonnegative."
	measure := func(messages, outcome string, content string, undelivered ...string) *overlap.Stats {
		t.Helper()
		var body map[string]any
		if err := json.Unmarshal([]byte(`{"messages":[`+messages+`]}`), &body); err != nil {
			t.Fatal(err)
		}
		m := newMeter(body, nil, g.tok)
		m.Wait()
		chunk := []byte(`{"choices":[{"delta":{"content":` + mustJSONString(content) + `}}]}`)
		sent := &delivered{}
		m.Chunk(chunk)
		sent.Chunk(chunk)
		for _, u := range undelivered { // the node sent it, the client never got it
			m.Chunk([]byte(`{"choices":[{"delta":{"content":` + mustJSONString(u) + `}}]}`))
		}
		rec := &usageRecord{Outcome: outcome, Tokens: &creditTokens{Prompt: 100}}
		g.countOutput(rec, m, sent, protocol.Usage{}, 4096)
		return rec.facts.copy
	}
	user := `{"role":"user","content":` + mustJSONString(task) + `}`
	if c := measure(user, "ok", honestProse); c == nil || c.Copied != 0 {
		t.Fatalf("honest: %+v", c)
	}
	// The template writes <|im_end|> onto the message's last word: that word is not in the prompt.
	if c := measure(user, "ok", honestProse+"\n\n"+task+"\n"+task); c == nil || c.Copied != 2*(len(strings.Fields(task))-1) {
		t.Fatalf("padded: %+v", c)
	}
	if c := measure(user, "cancelled", honestProse+" "+task); c == nil || c.Copied == 0 {
		t.Fatalf("cancelled: %+v", c)
	}
	if c := measure(user, "cancelled", honestProse, " "+task); c == nil || c.Copied != 0 {
		t.Fatalf("a cancelled answer measured with text that never reached the client: %+v", c)
	}
	if c := measure(user, "failed", honestProse+" "+task); c != nil {
		t.Fatalf("a failed answer measured: %+v", c)
	}
	notice := strings.Repeat("Tools are disabled until next user input, respond with text only. ", 3)
	prefill := user + `,{"role":"assistant","content":` + mustJSONString(notice) + `}`
	if c := measure(prefill, "ok", notice+" "+honestProse); c == nil || c.Copied != 0 {
		t.Fatalf("a continued message streamed back counted as a copy: %+v", c)
	}
}
