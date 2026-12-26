// Package overlap measures how much of an answer is a copy of its own prompt. Text the
// model predicts well passes any likelihood check, and nothing predicts better than the prompt it
// was just given, so an honest answer padded with a copy of its prompt up to max_tokens would earn
// several times its credit unseen by a replay that scores the answer. This number sees it.
//
// Definition (docs/gateway/node-checks.md, "Answer checks and node signals"), so that a script can compute the
// same over stored transcripts:
//
//   - the answer is the generated text the gateway counts for credit (count.Meter.Generated: the
//     reasoning, the end of thinking, the answer and its tool calls as the chat template renders
//     them, without a continued message streamed back), at most its first maxBytes (CutUTF8);
//   - the prompt is the request as the chat template renders it (count.Meter.Prompt);
//   - words are what remains between runs of white space (Go's unicode.IsSpace, as strings.Fields);
//   - an answer word is copied if it lies inside some run of N consecutive answer words that
//     also occurs, word for word, somewhere in the prompt;
//   - words is the answer's word count, copied the copied words, run the longest stretch of
//     consecutive copied words. Answers under N words are not measured.
//
// Cost: one pass over the answer into a set of hashed N-grams (memory bounded by the answer,
// itself at most maxBytes), then one pass over the prompt with a rolling hash, without
// allocating or copying it: about 5 ms for a prompt of 180k tokens and a 32k-token answer
// (BenchmarkPromptCopy). Hashes are 64-bit; a false match is negligible at these sizes. No text is
// kept: the record gets the three numbers.
//
// SPDX-License-Identifier: Apache-2.0
package overlap

import (
	"unicode"
	"unicode/utf8"
)

// N is the length in words of a run that counts as copied: long enough that ordinary phrases
// and identifiers an answer shares with its prompt do not match by themselves.
const N = 8

// Stats is how much of one answer is a copy of its prompt (the usage record's signals.copy).
type Stats struct {
	Words  int `json:"words"`
	Copied int `json:"copied"`
	Run    int `json:"run"`
}

// Share is the copied share of the answer's words.
func (c *Stats) Share() float64 {
	if c == nil || c.Words == 0 {
		return 0
	}
	return float64(c.Copied) / float64(c.Words)
}

// FNV-1a, per word.
const (
	fnvOffset = 14695981039346656037
	fnvPrime  = 1099511628211
)

// asciiSpace marks the ASCII white space (unicode.IsSpace below utf8.RuneSelf).
var asciiSpace = [utf8.RuneSelf]bool{'\t': true, '\n': true, '\v': true, '\f': true, '\r': true, ' ': true}

// eachWord calls f with the hash of each word of s, in order, without allocating.
func eachWord(s string, f func(h uint64)) {
	in, h := false, uint64(fnvOffset)
	for i := 0; i < len(s); {
		b, size, space := s[i], 1, false
		if b < utf8.RuneSelf {
			space = asciiSpace[b]
		} else {
			var r rune
			r, size = utf8.DecodeRuneInString(s[i:])
			space = unicode.IsSpace(r)
		}
		if space {
			if in {
				f(h)
				in, h = false, fnvOffset
			}
		} else {
			in = true
			for j := i; j < i+size; j++ {
				h ^= uint64(s[j])
				h *= fnvPrime
			}
		}
		i += size
	}
	if in {
		f(h)
	}
}

// gramBase is the base of the rolling hash over word hashes, and gramTop its N-th power.
const gramBase = 0x9E3779B97F4A7C15

var gramTop = func() uint64 {
	p := uint64(1)
	for range N {
		p *= gramBase
	}
	return p
}()

// mix spreads a rolling hash's bits (splitmix64's finalizer), for the filter.
func mix(h uint64) uint64 {
	h ^= h >> 30
	h *= 0xBF58476D1CE4E5B9
	h ^= h >> 27
	h *= 0x94D049BB133111EB
	return h ^ h>>31
}

// eachGram calls f with the hash of each run of N consecutive words of s and the index of its
// first word: a rolling polynomial hash over the word hashes, one step a word.
func eachGram(s string, f func(at int, h uint64)) {
	var ring [N]uint64
	n, roll := 0, uint64(0)
	eachWord(s, func(w uint64) {
		roll = roll*gramBase + w - ring[n%N]*gramTop // the word N back leaves (0 at first)
		ring[n%N] = w
		n++
		if n >= N {
			f(n-N, mix(roll))
		}
	})
}

// Measure is how much of answer (its first maxBytes) is a copy of prompt, or nil below N words.
func Measure(prompt, answer string, maxBytes int) *Stats {
	answer = CutUTF8(answer, maxBytes)
	words := 0
	eachWord(answer, func(uint64) { words++ })
	if words < N {
		return nil
	}
	// The answer's runs, and a bit per run in a filter about 16 times their number, so that most of
	// the prompt's runs are passed over without a map lookup.
	found := make(map[uint64]bool, words-N+1)
	bits := uint64(1024)
	for bits < 16*uint64(words) {
		bits <<= 1
	}
	filter := make([]uint64, bits/64)
	eachGram(answer, func(_ int, h uint64) {
		found[h] = false
		filter[(h&(bits-1))/64] |= 1 << (h % 64)
	})
	eachGram(prompt, func(_ int, h uint64) {
		if filter[(h&(bits-1))/64]&(1<<(h%64)) == 0 {
			return
		}
		if _, ok := found[h]; ok {
			found[h] = true
		}
	})
	// Mark the words inside a found run: covered counts down from N at each run's start.
	c := &Stats{Words: words}
	left, cur := 0, 0
	eachGram(answer, func(at int, h uint64) {
		if found[h] {
			left = N
		}
		if left > 0 {
			c.Copied++
			cur++
			c.Run = max(c.Run, cur)
			left--
		} else {
			cur = 0
		}
	})
	// The last N-1 words start no run of their own: they are covered by the runs before them.
	for range N - 1 {
		if left > 0 {
			c.Copied++
			cur++
			c.Run = max(c.Run, cur)
			left--
		}
	}
	return c
}

// CutUTF8 is the start of t of at most n bytes, without a character cut in two.
func CutUTF8(t string, n int) string {
	if len(t) <= n {
		return t
	}
	t = t[:n]
	i := len(t) - 1
	for i > 0 && i > len(t)-utf8.UTFMax && !utf8.RuneStart(t[i]) {
		i--
	}
	if i >= 0 && !utf8.FullRuneInString(t[i:]) {
		t = t[:i]
	}
	return t
}
