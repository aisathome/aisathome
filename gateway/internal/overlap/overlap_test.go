// SPDX-License-Identifier: Apache-2.0
package overlap

import (
	"math/rand"
	"strings"
	"testing"
)

// maxBytes is the gateway's limit (degenMaxBytes).
const maxBytes = 256 << 10

const honestProse = `To prove the lemma, I first unfold the definition of the price function and look at the two cases
of the match. In the first case the allocation is empty, so both sides reduce to zero and simp closes the goal.
In the second case I need the monotonicity of the sum over the remaining bidders, which follows from
Finset.sum_le_sum once I show each term is nonnegative. The term is a product of a nonnegative weight and a
price that is bounded below by the reserve, so positivity should handle it. After that, linarith combines the
two inequalities. I will write the proof with an explicit calc block so that each step is checked separately,
and then try to shorten it if it compiles on the first attempt.`

// loopProse is an answer caught in a loop.
var loopProse = strings.Repeat("The price is nonnegative because the bid is at least the reserve. ", 40)

// measureNaive is the package's definition word for word, without hashing: what a script
// over stored transcripts computes.
func measureNaive(prompt, answer string) *Stats {
	a, p := strings.Fields(answer), strings.Fields(prompt)
	if len(a) < N {
		return nil
	}
	in := map[string]bool{}
	for i := 0; i+N <= len(p); i++ {
		in[strings.Join(p[i:i+N], " ")] = true
	}
	covered := make([]bool, len(a))
	for i := 0; i+N <= len(a); i++ {
		if in[strings.Join(a[i:i+N], " ")] {
			for k := i; k < i+N; k++ {
				covered[k] = true
			}
		}
	}
	c := &Stats{Words: len(a)}
	cur := 0
	for _, v := range covered {
		if v {
			c.Copied++
			cur++
			c.Run = max(c.Run, cur)
		} else {
			cur = 0
		}
	}
	return c
}

const leafPrompt = `<|im_start|>system
You are proving a theorem in Lean 4 with Mathlib. Work in the file Auction.lean and run lake build after each edit.<|im_end|>
<|im_start|>user
Prove the lemma price_nonneg: for every allocation of the second-price auction the price charged to
each bidder is nonnegative, given that every bid is at least the reserve price and the reserve price is
nonnegative. The definitions of the allocation, the price function and the reserve are in the file
Auction.lean, which also states the lemma with sorry. Do not change the statement of the lemma.<|im_end|>
<|im_start|>assistant
<think>
`

func TestPromptCopy(t *testing.T) {
	t.Parallel()
	if Measure(leafPrompt, "too short to measure", maxBytes) != nil {
		t.Fatal("an answer under N words was measured")
	}
	// Exact numbers: eight words copied, then a run of nine across two overlapping matches.
	c := Measure("a b c d e f g h i j k", "x a b c d e f g h y c d e f g h i j k z", maxBytes)
	if *c != (Stats{Words: 20, Copied: 17, Run: 9}) {
		t.Fatalf("%+v", c)
	}
	// White space is only a separator: a copy with its lines rejoined is still a copy.
	if c := Measure("one two three\nfour five six\tseven eight", "one two three four five six seven eight", maxBytes); c.Copied != 8 {
		t.Fatalf("rewrapped copy: %+v", c)
	}
	honest := Measure(leafPrompt, honestProse, maxBytes)
	if honest == nil || honest.Share() > 0.05 || honest.Run >= 2*N {
		t.Fatalf("honest answer: %+v", honest)
	}
	// An honest answer padded with a copy of its prompt is copied in full.
	padded := honestProse + "\n" + leafPrompt
	n := len(strings.Fields(leafPrompt))
	if pc := Measure(leafPrompt, padded, maxBytes); pc.Copied != n || pc.Run != n || pc.Share() < 0.3 {
		t.Fatalf("padded answer: %+v, want all %d words of the prompt copied", pc, n)
	}
	// A looping answer copies nothing: that is the degeneracy statistics' case.
	if lc := Measure(leafPrompt, loopProse, maxBytes); lc.Share() > 0.05 {
		t.Fatalf("looping answer: %+v", lc)
	}
}

// The hashed computation is the definition: it matches the naive one on random texts that share
// passages, with non-ASCII words and white space.
func TestPromptCopyMatchesDefinition(t *testing.T) {
	t.Parallel()
	rnd := rand.New(rand.NewSource(7))
	vocab := []string{"a", "b", "c", "the", "price", "über", "λx", "{", "}", "x:=1", "\u00a0", "é"}
	seps := []string{" ", "\n", "\t", "  ", "\u3000"}
	text := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteString(vocab[rnd.Intn(len(vocab))])
			b.WriteString(seps[rnd.Intn(len(seps))])
		}
		return b.String()
	}
	for i := 0; i < 300; i++ {
		prompt := text(rnd.Intn(200))
		answer := text(rnd.Intn(30))
		if len(prompt) > 20 && rnd.Intn(2) == 0 { // splice a piece of the prompt in
			from := rnd.Intn(len(prompt) / 2)
			answer += prompt[from : from+rnd.Intn(len(prompt)-from)]
		}
		answer += text(rnd.Intn(30))
		got, want := Measure(prompt, answer, maxBytes), measureNaive(prompt, answer)
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Fatalf("case %d: %+v, want %+v\nprompt %q\nanswer %q", i, got, want, prompt, answer)
		}
	}
}

// Only the start of a very long answer is measured, cut on a character boundary.
func TestPromptCopyLongAnswer(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é ", maxBytes) // 3 bytes a word: the cut falls inside an é
	c := Measure("", long, maxBytes)
	if c.Words != maxBytes/3 || c.Copied != 0 {
		t.Fatalf("%+v, want %d words", c, maxBytes/3)
	}
}

// A cut never leaves part of a character behind: not its continuation bytes, nor its first byte
// alone.
func TestCutUTF8(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"abc", 5, "abc"},
		{"abc", 2, "ab"},
		{"aé", 2, "a"},  // the é's first byte alone
		{"aé", 3, "aé"}, // whole
		{"a€b", 3, "a"}, // two of the €'s three bytes
		{"a€b", 4, "a€"},
		{"a😀", 4, "a"}, // three of four
		{"😀", 2, ""},
		{"\xff\xffab", 3, "\xff\xffa"}, // invalid bytes are a character each, as everywhere
	} {
		if got := CutUTF8(c.in, c.n); got != c.want {
			t.Errorf("CutUTF8(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

// A prompt of about 180k tokens (700 kB) and an answer at a 32k max_tokens (130 kB).
func BenchmarkPromptCopy(b *testing.B) {
	rnd := rand.New(rand.NewSource(1))
	words := strings.Fields(leafPrompt + honestProse)
	text := func(size int) string {
		var t strings.Builder
		for t.Len() < size {
			t.WriteString(words[rnd.Intn(len(words))] + " ")
		}
		return t.String()
	}
	prompt, answer := text(700<<10), text(130<<10)
	b.ReportAllocs()
	for b.Loop() {
		Measure(prompt, answer, maxBytes)
	}
}
