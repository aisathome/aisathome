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

// tokenBytes is every id's bytes: a vocabulary entry read back through GPT-2's byte alphabet, an added
// token as its text.
func tokenBytes(t testing.TB, tk *Tokenizer) map[int32][]byte {
	t.Helper()
	back := map[rune]byte{}
	for b, r := range bytesToUnicode() {
		back[r] = byte(b)
	}
	out := map[int32][]byte{}
	for s, id := range tk.vocab {
		var raw []byte
		for _, r := range s {
			b, ok := back[r]
			if !ok {
				t.Fatalf("the vocabulary entry %q (id %d) has %q, which is no byte", s, id, r)
			}
			raw = append(raw, b)
		}
		out[id] = raw
	}
	for _, l := range tk.added {
		for _, a := range l {
			out[a.id] = []byte(a.text)
		}
	}
	return out
}

// FuzzEncode: any text is encoded without a panic, Count is the number of ids Encode gives, every id
// is one the tokenizer knows, the ids' bytes put together are the text (nothing dropped, doubled or
// swapped), TokenBytes is each id's length, and the same text gives the same ids again (the cache
// changes nothing).
func FuzzEncode(f *testing.F) {
	tk, err := Load("../../testdata/qwen38-mini-tokenizer.json", "")
	if err != nil {
		f.Fatal(err)
	}
	for _, s := range fuzzSeeds {
		f.Add(s)
	}
	raw := tokenBytes(f, tk)
	f.Fuzz(func(t *testing.T, s string) {
		ids := tk.Encode(s)
		if n := tk.Count(s); n != len(ids) {
			t.Fatalf("Count(%q) = %d, Encode gives %d ids", s, n, len(ids))
		}
		text := s
		if !utf8.ValidString(s) {
			text = string([]rune(s))
		}
		var back []byte
		for _, id := range ids {
			b, ok := raw[id]
			if !ok {
				t.Fatalf("Encode(%q) gave the id %d, which the tokenizer does not have", s, id)
			}
			if tk.TokenBytes(id) != len(b) {
				t.Fatalf("TokenBytes(%d) = %d, the token is %d bytes", id, tk.TokenBytes(id), len(b))
			}
			back = append(back, b...)
		}
		if string(back) != text {
			t.Fatalf("the ids of %q read back as %q", text, back)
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
