// SPDX-License-Identifier: Apache-2.0
package tokenizer

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// The tokenizer reads text the gateway did not write: requests' prompts and what nodes answer. The
// targets below hold it to what the gateway relies on for any text: it returns, it loses no text, and
// its two ways of counting agree. `go test` runs the seeds; the nightly workflow fuzzes each for a
// while (.github/workflows/stress.yml).

var fuzzSeeds = []string{
	"", " ", "\n", "Hello, world!", "it's they'RE we'll I'd 'ſ", " leading and trailing  ", "a\r\n\r\nb \n c",
	"tabs\t\tand   runs   ", "数学 と 日本語 üñí é 👩‍👩‍👧 🇳🇴", "x = 3.14159e-10; y != 0x7f", "\x00\x01\x7f", "\xff\xfe broken \xc3",
	"<|im_start|>user\n<|im_end|><|endoftext|>", "<think>\n\n</think>\n\n<tool_call>", "<|im_start", "<<|im_end|>>",
	strings.Repeat("in", 40), strings.Repeat(" ", 70) + "x", strings.Repeat("'", 9) + "s", "   　 end",
}

// FuzzPretokenize: the pieces are the text, in order, with nothing lost, added or empty. Text that is
// not UTF-8 is cut as JSON would have decoded it (each bad byte one U+FFFD).
func FuzzPretokenize(f *testing.F) {
	for _, s := range fuzzSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		want := s
		if !utf8.ValidString(s) {
			want = string([]rune(s))
		}
		var got strings.Builder
		pretokenize(s, func(p string) {
			if p == "" {
				t.Fatalf("an empty piece in %q", s)
			}
			got.WriteString(p)
		})
		if got.String() != want {
			t.Fatalf("pieces of %q join to %q, want %q", s, got.String(), want)
		}
	})
}

// FuzzEncode: any text is encoded without a panic, Count is the number of ids Encode gives, every id
// is one the tokenizer knows, the ids' bytes add up to the text's (so no text is dropped or counted
// twice), and the same text gives the same ids again (the cache changes nothing).
func FuzzEncode(f *testing.F) {
	tk, err := Load("../../testdata/qwen38-mini-tokenizer.json", "")
	if err != nil {
		f.Fatal(err)
	}
	for _, s := range fuzzSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		ids := tk.Encode(s)
		if n := tk.Count(s); n != len(ids) {
			t.Fatalf("Count(%q) = %d, Encode gives %d ids", s, n, len(ids))
		}
		text := s
		if !utf8.ValidString(s) {
			text = string([]rune(s))
		}
		total := 0
		for _, id := range ids {
			if _, ok := tk.idLen[id]; !ok {
				t.Fatalf("Encode(%q) gave the id %d, which the tokenizer does not have", s, id)
			}
			total += tk.TokenBytes(id)
		}
		if total != len(text) {
			t.Fatalf("the ids of %q are %d bytes, the text is %d", s, total, len(text))
		}
		again := tk.Encode(s)
		if len(again) != len(ids) {
			t.Fatalf("Encode(%q) gave %d ids, then %d", s, len(ids), len(again))
		}
		for i := range ids {
			if ids[i] != again[i] {
				t.Fatalf("Encode(%q) gave other ids the second time", s)
			}
		}
	})
}
