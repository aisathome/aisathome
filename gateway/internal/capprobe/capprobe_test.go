// SPDX-License-Identifier: Apache-2.0
package capprobe

import (
	"encoding/json"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

// wordCount is a stand-in tokenizer: 1.25 tokens a word and 30 for the template.
func wordCount(text string) int { return 30 + len(strings.Fields(text))*5/4 }

// A prompt fills the context to its target, never past the limit, with the needle once and early, and
// four to eight decoys under other labels; each prompt is new.
func TestBuild(t *testing.T) {
	t.Parallel()
	const slack = 0.05 // the intro and the labelled sentences before a value move it in the text
	for _, ctx := range []int{4096, 81920, 196608} {
		p, err := Build(ctx, 0.9, 32, wordCount)
		if err != nil {
			t.Fatal(err)
		}
		limit := ctx - 32 - 64
		if !p.Counted || p.Tokens > limit || p.Tokens < p.Target*97/100 || p.Tokens != wordCount(p.Text) {
			t.Errorf("ctx %d: %d tokens (target %d, limit %d, counted %v)", ctx, p.Tokens, p.Target, limit, p.Counted)
		}
		if n := strings.Count(p.Text, p.Needle); n != 1 || len(normal(p.Needle)) != 8 {
			t.Errorf("ctx %d: needle %q %d times", ctx, p.Needle, n)
		}
		at := float64(strings.Index(p.Text, p.Needle)) / float64(len(p.Text))
		if p.Depth < minDepth || p.Depth > maxDepth || at < minDepth-slack || at > maxDepth+slack {
			t.Errorf("ctx %d: depth %.3f, needle at %.3f of the text", ctx, p.Depth, at)
		}
		if len(p.Decoys) < minDecoys || len(p.Decoys) > maxDecoys {
			t.Errorf("ctx %d: %d decoys", ctx, len(p.Decoys))
		}
		seen, inBand := map[string]bool{normal(p.Needle): true}, 0
		for _, d := range p.Decoys {
			if at := float64(strings.Index(p.Text, d)) / float64(len(p.Text)); at >= minDepth-slack && at <= maxDepth+slack {
				inBand++
			}
			if seen[normal(d)] || strings.Count(p.Text, d) != 1 {
				t.Errorf("ctx %d: decoy %q is the needle, another decoy, or not once in the prompt", ctx, d)
			}
			seen[normal(d)] = true
		}
		if inBand < len(p.Decoys)-freeDecoys {
			t.Errorf("ctx %d: %d of %d decoys in the needle's band", ctx, inBand, len(p.Decoys))
		}
		if !strings.Contains(p.Text[strings.LastIndex(p.Text, "\n\n"):], p.Label) {
			t.Errorf("ctx %d: the question at the end does not name %q", ctx, p.Label)
		}
	}
	a, _ := Build(8192, 0.9, 32, wordCount)
	b, _ := Build(8192, 0.9, 32, wordCount)
	if a.Text == b.Text || a.Needle == b.Needle {
		t.Error("two prompts alike")
	}
}

// The wording differs from probe to probe: no sentence or question is common to all, and no fixed text
// stands before or after the needle in every prompt.
func TestWordingVaries(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(3, 4))
	labels, questions, before, after := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for range 50 {
		p, err := build(rng, 4096, 0.9, 32, wordCount)
		if err != nil {
			t.Fatal(err)
		}
		i := strings.Index(p.Text, p.Needle)
		labels[p.Label] = true
		questions[strings.ReplaceAll(p.Text[strings.LastIndex(p.Text, "\n\n"):], p.Label, "")] = true
		before[p.Text[max(0, i-12):i]] = true
		after[p.Text[i+len(p.Needle):min(len(p.Text), i+len(p.Needle)+12)]] = true
	}
	if len(labels) < 40 || len(questions) < 4 || len(before) < 30 || len(after) < 20 {
		t.Errorf("%d labels, %d questions, %d texts before the needle, %d after", len(labels), len(questions), len(before), len(after))
	}
}

// The labels of one prompt are told apart: none is part of another or of a filler sentence, so the
// question's label matches the needle's sentence alone, and a reader by label finds the needle.
func TestLabelsMatchByName(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(5, 6))
	for _, b := range labelBases {
		filler := true
		for _, w := range strings.Fields(b) {
			filler = filler && slices.Contains(words, w)
		}
		if filler {
			t.Errorf("label %q: every word of it is a filler word", b)
		}
		for _, o := range labelBases {
			if o != b && strings.Contains(o, b) {
				t.Errorf("label %q is part of %q", b, o)
			}
		}
	}
	for range 200 {
		p, err := build(rng, 2048, 0.9, 32, wordCount)
		if err != nil {
			t.Fatal(err)
		}
		m := Solver{}.FindStringSubmatch(p.Text)
		if m == nil || m[1] != p.Needle || !strings.Contains(m[0], p.Label) {
			t.Fatalf("read by label %q: %q, want %q", p.Label, m, p.Needle)
		}
		raw, _ := json.Marshal(Body("m", p.Text, 32))
		if m := (Solver{}).FindStringSubmatch(string(raw)); m == nil || m[1] != p.Needle {
			t.Fatalf("read from the request: %q, want %q", m, p.Needle)
		}
		if strings.Count(p.Text, p.Label) != 2 { // its sentence and the question
			t.Fatalf("label %q stands %d times in the prompt", p.Label, strings.Count(p.Text, p.Label))
		}
	}
}

// Without a tokenizer the size is an estimate that errs low; a count far above the estimate is cut back
// under the limit.
func TestBuildEstimateAndTrim(t *testing.T) {
	t.Parallel()
	p, err := Build(81920, 0.9, 32, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Counted || p.Tokens > 81920-96 || wordCount(p.Text) > 81920-96 {
		t.Errorf("estimate: %d tokens, %d by the stand-in", p.Tokens, wordCount(p.Text))
	}
	heavy := func(text string) int { return len(text) / 2 } // a tokenizer that sees twice the estimate
	p, err = build(rand.New(rand.NewPCG(1, 2)), 16384, 0.9, 32, heavy)
	if err != nil {
		t.Fatal(err)
	}
	if p.Tokens > 16384-96 || p.Tokens != heavy(p.Text) || !strings.Contains(p.Text, p.Needle) {
		t.Errorf("trimmed: %d tokens", p.Tokens)
	}
	// the smallest context and fill: the intro, the labelled values and the question count towards the
	// target, so the estimate ends within a sentence of it
	for range 20 {
		p, err = Build(minCtx, 0.25, 32, nil)
		if err != nil || p.Tokens > p.Target+40 || !strings.Contains(p.Text, p.Needle) {
			t.Fatalf("smallest: %d tokens for a target of %d, %v", p.Tokens, p.Target, err)
		}
	}
	if _, err := Build(256, 0.9, 32, nil); err == nil {
		t.Error("a context of 256 was probed")
	}
}

func TestJudge(t *testing.T) {
	t.Parallel()
	p := &Prompt{Needle: "K7QX-2M94", Decoys: []string{"ad3f 9kxw", "MNPR7734"}, Depth: 0.12, Tokens: 73000, Counted: true}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	dl := 240 * time.Second
	for name, c := range map[string]struct {
		a       Answer
		verdict string
		mark    bool
		reason  string
	}{
		"needle":           {Answer{OK: true, Text: "The code is k7qx 2m94.", Prefill: 73 * time.Second}, Pass, false, ""},
		"needle, slowly":   {Answer{OK: true, Text: "K7QX-2M94", Prefill: 730 * time.Second}, Pass, true, ""},
		"needle missing":   {Answer{OK: true, Text: "I cannot find a code.", Prefill: 60 * time.Second}, Fail, false, "did not give back"},
		"decoy":            {Answer{OK: true, Text: "AD3F-9KXW", Prefill: 60 * time.Second}, Fail, false, "another label"},
		"every code":       {Answer{OK: true, Text: "K7QX-2M94 or mnpr-7734", Prefill: 60 * time.Second}, Fail, false, "another label"},
		"empty answer":     {Answer{OK: true}, Fail, false, "did not give back"},
		"refused":          {Answer{Error: "context_length_exceeded"}, Fail, false, "refused the prompt for its length"},
		"engine error":     {Answer{Error: "engine returned 500"}, Fail, false, "engine returned 500"},
		"late":             {Answer{Late: true}, Slow, false, "no answer within"},
		"engine timed out": {Answer{Error: "engine stalled"}, Slow, false, "timed out"},
	} {
		at, err := Judge(p, c.a, dl, 200, "p-1", now)
		if err != nil || at.Verdict != c.verdict || at.SlowMark != c.mark || !strings.Contains(at.Reason, c.reason) ||
			at.PromptTokens != 73000 || !at.Counted || at.Node != "p-1" || !at.At.Equal(now) {
			t.Errorf("%s: %+v, %v", name, at, err)
		}
	}
	at, _ := Judge(p, Answer{OK: true, Text: p.Needle, Prefill: 73 * time.Second, NodePromptTokens: 72990}, dl, 200, "n", now)
	if at.PrefillMs != 73000 || at.PrefillTPS != 1000 || at.NodePromptTokens != 72990 || at.NeedleDepth != 0.12 {
		t.Errorf("numbers: %+v", at)
	}
	for _, a := range []Answer{{}, {Error: "node paused"}, {Error: "node disconnected"}} {
		if _, err := Judge(p, a, dl, 200, "n", now); err != ErrNoAnswer {
			t.Errorf("%+v: %v, want no answer", a, err)
		}
	}
}

func TestRecord(t *testing.T) {
	t.Parallel()
	r := &Record{}
	if r.Result() != Pending || r.Final() || r.FinalFail() {
		t.Fatal("a new record is decided")
	}
	r.File(Attempt{Verdict: Fail})
	if r.Result() != Fail || r.Final() || r.FinalFail() {
		t.Error("one fail is final")
	}
	r.File(Attempt{Verdict: Slow})
	if r.Result() != Slow || !r.Final() || r.FinalFail() {
		t.Errorf("fail then slow: %s, final %v, final fail %v", r.Result(), r.Final(), r.FinalFail())
	}
	r = &Record{}
	r.File(Attempt{Verdict: Slow})
	r.File(Attempt{Verdict: Fail})
	if r.Result() != Fail || !r.Final() || r.FinalFail() {
		t.Error("slow then fail is a final fail: one fail only")
	}
	r = &Record{}
	r.File(Attempt{Verdict: Fail})
	r.File(Attempt{Verdict: Fail})
	if !r.FinalFail() {
		t.Error("two fails are not a final fail")
	}
	r = &Record{}
	r.File(Attempt{Verdict: Slow})
	r.File(Attempt{Verdict: Pass})
	if r.Result() != Pass || !r.Final() {
		t.Error("a pass is not final")
	}
	r = &Record{}
	for range MaxDropped {
		r.Drop("node left")
	}
	if !r.Final() || r.Result() != Pending || r.LastDrop != "node left" {
		t.Error("a key without answers is tried for ever")
	}
	c := r.Clone()
	c.Attempts = append(c.Attempts, Attempt{})
	if len(r.Attempts) != 0 {
		t.Error("a clone shares its attempts")
	}
}

func TestKey(t *testing.T) {
	t.Parallel()
	a := Key("p-1", "p-1", "boinc", "11", "aisathome-node/0.11.0", "m")
	if a != Key("p-2", "p-2", "boinc", "11", "aisathome-node/0.11.0", "m") {
		t.Error("two pilots of one host and agent have two keys")
	}
	for _, b := range []string{Key("p-1", "p-1", "boinc", "12", "aisathome-node/0.11.0", "m"),
		Key("p-1", "p-1", "boinc", "11", "aisathome-node/0.12.0", "m"), Key("p-1", "p-1", "boinc", "11", "aisathome-node/0.11.0", "m2"),
		Key("p-1", "p-1", "boinc", "", "aisathome-node/0.11.0", "m"), Key("n-1", "", "", "", "", "m")} {
		if a == b {
			t.Errorf("%s: the same key", b)
		}
	}
}

func TestConfig(t *testing.T) {
	t.Parallel()
	c := Config{Enabled: true}
	if err := c.Normalize(); err != nil || c.Fill != DefaultFill || c.AnswerTokens != 32 || c.DeadlineSec != 240 || *c.MinPrefillTPS != 200 || c.Withhold {
		t.Fatalf("defaults: %+v, %v", c, err)
	}
	if c.Ctx("qwen3.8-27b-q3") != 81920 || c.Ctx("qwen3.8-27b") != 196608 || c.Ctx("other") != 0 {
		t.Error("the tier table's contexts")
	}
	c.Models = map[string]int{"qwen3.8-27b": 0, "other": 8192}
	if c.Ctx("qwen3.8-27b") != 0 || c.Ctx("other") != 8192 || c.Ctx("qwen3.8-27b-q3") != 81920 {
		t.Error("models")
	}
	zero := 0.0
	if c := (Config{MinPrefillTPS: &zero}); c.Normalize() != nil || *c.MinPrefillTPS != 0 {
		t.Error("min_prefill_tps 0 is not kept")
	}
	for name, bad := range map[string]Config{
		"fill":     {Fill: 0.99},
		"answer":   {AnswerTokens: 4},
		"deadline": {DeadlineSec: 900},
		"models":   {Models: map[string]int{"m": 100}},
	} {
		if bad.Normalize() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestChunkText(t *testing.T) {
	t.Parallel()
	if s := ChunkText([]byte(`{"choices":[{"delta":{"reasoning_content":"a","content":"b"}}]}`)); s != "ab" {
		t.Errorf("%q", s)
	}
	if ChunkText([]byte(`{"choices":[]}`)) != "" || ChunkText([]byte(`not json`)) != "" {
		t.Error("text from nothing")
	}
}

func TestCard(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	recs := map[string]*Record{
		"a": {Key: "a", Node: "p-1", Host: "boinc/11", Agent: "aisathome-node/0.11.0", Model: "m", Ctx: 81920,
			Attempts: []Attempt{{At: now, Verdict: Fail, Reason: "x", PromptTokens: 73000, Counted: true, PrefillMs: 60000, PrefillTPS: 1216}, {At: now, Verdict: Fail}}},
		"b": {Key: "b", Node: "n-1", Model: "m", Ctx: 81920, Dropped: 1, LastDrop: "node left"},
		"c": {Key: "c", Node: "n-2", Model: "m", Ctx: 81920, Attempts: []Attempt{{At: now, Verdict: Pass, PromptTokens: 70000}}},
	}
	c := NewCard(recs, "observe-only", func(string) bool { return true }, func(time.Duration) string { return "now" }, now)
	if c.Failing != 1 || c.Pending != 1 || len(c.Rows) != 3 || c.Rows[0].Key != "a" || c.Rows[1].Key != "b" ||
		c.Rows[0].Where != "boinc/11 · aisathome-node/0.11.0" || c.Rows[1].Reason != "last try: node left" ||
		!strings.Contains(c.Rows[2].Prompt, "estimated") {
		t.Errorf("%+v", c)
	}
}
