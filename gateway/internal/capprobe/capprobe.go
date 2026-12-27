// Package capprobe is the model check's capacity probe (docs/modelcheck.md, "Capacity probe"): one
// request whose prompt fills most of the context of the node's tier, with a code (the needle) placed
// early in it that the answer must give back. The code is one of several labelled values, and the
// question names its label (wording.go), so no fixed text in the prompt points at it. It shows that the node's engine accepts a prompt of the
// tier's full context and attends across it, which a smaller model file on a smaller card, served with
// a cut context, cannot do. The prompt is drawn afresh from a random source for every probe, so it
// cannot be cached, precomputed or looked up.
//
// The package holds what needs none of the gateway's core types: the config, the prompt, the judging
// of an answer and the records. The gateway (gateway/modelcheck.go) decides when a node is probed,
// sends the request and keeps the records in its model-check results.
//
// SPDX-License-Identifier: Apache-2.0
package capprobe

import (
	crand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/aisathome/aisathome/node/setup"
)

// Config is model_check.capacity in the gateway's config.
type Config struct {
	// Enabled turns the probe on (it is off without this block, or with false).
	Enabled bool `json:"enabled"`
	// Fill is the share of the tier's context the prompt fills, in the gateway's own token count.
	// Default 0.9; 0.25 to 0.95.
	Fill float64 `json:"fill,omitempty"`
	// AnswerTokens is the probe's max_tokens. Default 32; 8 to 256.
	AnswerTokens int `json:"answer_tokens,omitempty"`
	// DeadlineSec ends a probe that has not answered by then: it is judged "slow", not failed.
	// Default 240; 30 to 600.
	DeadlineSec int `json:"deadline_seconds,omitempty"`
	// MinPrefillTPS marks an answered probe whose prefill ran slower than this many prompt tokens a
	// second as slow. A mark only: it never fails a probe. Default 200; 0 turns the mark off.
	MinPrefillTPS *float64 `json:"min_prefill_tps,omitempty"`
	// Models gives the context per model name, beside the tier table (node/setup/tiers.json), whose
	// aliases are the default: a name here wins, and 0 leaves the model unprobed.
	Models map[string]int `json:"models,omitempty"`
	// Withhold lets a final fail count as a failed model check towards model_check.withhold (which must
	// be on, and in effect, as well). Off by default: the probe observes only.
	Withhold bool `json:"withhold"`
}

// Defaults and bounds of Config.
const (
	DefaultFill          = 0.9
	DefaultAnswerTokens  = 32
	DefaultDeadlineSec   = 240
	DefaultMinPrefillTPS = 200.0
)

// Normalize fills in the defaults and checks the bounds.
func (c *Config) Normalize() error {
	if c.Fill == 0 {
		c.Fill = DefaultFill
	}
	if c.AnswerTokens == 0 {
		c.AnswerTokens = DefaultAnswerTokens
	}
	if c.DeadlineSec == 0 {
		c.DeadlineSec = DefaultDeadlineSec
	}
	if c.MinPrefillTPS == nil {
		v := DefaultMinPrefillTPS
		c.MinPrefillTPS = &v
	}
	switch {
	case math.IsNaN(c.Fill) || c.Fill < 0.25 || c.Fill > 0.95:
		return fmt.Errorf("model_check.capacity: fill %v: want 0.25 to 0.95", c.Fill)
	case c.AnswerTokens < 8 || c.AnswerTokens > 256:
		return fmt.Errorf("model_check.capacity: answer_tokens %d: want 8 to 256", c.AnswerTokens)
	case c.DeadlineSec < 30 || c.DeadlineSec > 600:
		return fmt.Errorf("model_check.capacity: deadline_seconds %d: want 30 to 600", c.DeadlineSec)
	case math.IsNaN(*c.MinPrefillTPS) || *c.MinPrefillTPS < 0:
		return fmt.Errorf("model_check.capacity: min_prefill_tps %v: want 0 or more", *c.MinPrefillTPS)
	}
	for m, ctx := range c.Models {
		if m == "" || ctx < 0 || (ctx > 0 && ctx < minCtx) {
			return fmt.Errorf("model_check.capacity: models: %q: %d: a context of at least %d tokens, or 0 to leave it unprobed", m, ctx, minCtx)
		}
	}
	return nil
}

// minCtx is the smallest context the probe fills: below it the prompt is too small to say anything.
const minCtx = 1024

// Deadline is DeadlineSec as a duration.
func (c *Config) Deadline() time.Duration { return time.Duration(c.DeadlineSec) * time.Second }

// Ctx is the context a node serving model is probed at: Models' entry, else the tier whose alias is
// model (node/setup/tiers.json); 0: not probed. Nothing the node announces but the model's name
// chooses it: its own ctx is never read here.
func (c *Config) Ctx(model string) int {
	if v, ok := c.Models[model]; ok {
		return v
	}
	for _, t := range setup.Tiers {
		if t.Alias == model {
			return t.Ctx
		}
	}
	return 0
}

// ---------------------------------------------------------------- the prompt

// Prompt is one probe's prompt.
type Prompt struct {
	Text    string
	Needle  string   // the code the answer must give back
	Label   string   // the label the question asks for, the needle's
	Decoys  []string // the codes of the other labels: an answer that gives one fails
	Depth   float64  // where the needle stands in the notes, 0 (start) to 1
	Tokens  int      // the request's prompt tokens: counted by the gateway's tokenizer, or estimated
	Counted bool     // Tokens is the tokenizer's count, not an estimate
	Target  int      // the tokens it was built to
}

// Counter counts the prompt tokens of a request whose one user message is text, as the gateway's
// tokenizer does (the chat template included).
type Counter func(text string) int

const (
	// estCharsPerToken: without a tokenizer the prompt is sized at this many characters a token, fewer
	// than the filler has, so the estimate errs towards a smaller prompt, never past the context.
	estCharsPerToken = 3.5
	// The needle stands this far into the notes: early, so that an engine that keeps only the end of
	// a prompt too long for it loses it, and not at the very start, which a cut that keeps the start
	// and the end would keep.
	minDepth, maxDepth = 0.05, 0.25
	// codeAlphabet has no letters or digits that are easily confused (0/O, 1/I/L, 2/Z, 5/S, 8/B, 6/G).
	codeAlphabet = "ACDEFHJKMNPRTUVWXY3479"
)

// Build makes a prompt of about fill times ctx tokens, never more than ctx less answer tokens and a
// margin, with a fresh needle at a random depth, fresh decoys and fresh wording. count nil: no tokenizer, and the size is estimated.
// Every call draws from the system's random source.
func Build(ctx int, fill float64, answerTokens int, count Counter) (*Prompt, error) {
	var seed [32]byte
	if _, err := crand.Read(seed[:]); err != nil {
		return nil, err
	}
	return build(rand.New(rand.NewChaCha8(seed)), ctx, fill, answerTokens, count)
}

func build(rng *rand.Rand, ctx int, fill float64, answerTokens int, count Counter) (*Prompt, error) {
	target := int(fill * float64(ctx))
	limit := ctx - answerTokens - 64 // the template's own tokens, and what an engine adds, are counted or in the margin
	if target > limit {
		target = limit
	}
	if target < minCtx/4 { // the smallest context and fill Normalize allows
		return nil, fmt.Errorf("capacity probe: a context of %d is too small", ctx)
	}
	p := &Prompt{Target: target}
	intro, question, items := wording(rng, p)
	measure := func(sentences []string) int {
		p.Text = assemble(intro, question, sentences, items)
		if count != nil {
			return count(p.Text)
		}
		return int(math.Ceil(float64(len(p.Text)) / estCharsPerToken))
	}
	// Start from the estimate, then let the count correct it: add sentences while short, drop them
	// while over the limit.
	var sentences []string
	chars := len(intro) + len(question) // the fixed parts count towards the target, filler fills the rest
	for _, it := range items {
		chars += len(it.text) + 1
	}
	for float64(chars)/estCharsPerToken < float64(target) || len(sentences) == 0 {
		s := sentence(rng)
		sentences = append(sentences, s)
		chars += len(s) + 1
	}
	n := measure(sentences)
	for range 8 {
		if n > limit && len(sentences) > 1 {
			cut := max(1, int(float64(len(sentences))*float64(n-target)/float64(n)))
			sentences = sentences[:len(sentences)-min(cut, len(sentences)-1)]
		} else if n < target-target/100 && count != nil {
			per := float64(n) / float64(len(sentences)) // tokens a sentence, about
			for k := int(float64(target-n) / per); k > 0; k-- {
				sentences = append(sentences, sentence(rng))
			}
			if float64(target-n) < per { // closer than a sentence: done
				break
			}
		} else {
			break
		}
		n = measure(sentences)
	}
	if n > limit {
		return nil, fmt.Errorf("capacity probe: the prompt has %d tokens, over the limit of %d", n, limit)
	}
	p.Tokens, p.Counted = n, count != nil
	return p, nil
}

// assemble lays out the notes: paragraphs of the sentences, each labelled value's sentence at its depth,
// then the question.
func assemble(intro, question string, sentences []string, items []item) string {
	at := make(map[int][]string, len(items))
	size := len(intro) + len(question) + 70*len(sentences)
	for _, it := range items {
		i := int(it.depth * float64(len(sentences)))
		at[i] = append(at[i], it.text)
		size += len(it.text) + 1
	}
	var b strings.Builder
	b.Grow(size)
	b.WriteString(intro)
	for i, s := range sentences {
		for _, v := range at[i] {
			b.WriteString(v)
			b.WriteByte(' ')
		}
		b.WriteString(s)
		if i%7 == 6 {
			b.WriteString("\n\n")
		} else {
			b.WriteByte(' ')
		}
	}
	b.WriteString(question)
	return b.String()
}

// code is a fresh code: 8 characters, about 2^35 possibilities (show writes it in two groups).
func code(rng *rand.Rand) string {
	b := make([]byte, 8)
	for i := range b {
		b[i] = codeAlphabet[rng.IntN(len(codeAlphabet))]
	}
	return string(b)
}

// sentence is 6 to 15 random words, the first capitalised, with a full stop.
func sentence(rng *rand.Rand) string {
	n := 6 + rng.IntN(10)
	var b strings.Builder
	for i := range n {
		w := words[rng.IntN(len(words))]
		if i == 0 {
			b.WriteString(strings.ToUpper(w[:1]) + w[1:])
			continue
		}
		b.WriteByte(' ')
		b.WriteString(w)
	}
	b.WriteByte('.')
	return b.String()
}

// words are plain English words. Every label has a word that is not among them (labelBases), so only
// a labelled value's sentence gives a label, and only the needle's the one the question names.
var words = strings.Fields(`time year people way day man thing woman life child world school state family student group
country problem hand part place case week company system program question work government number night point home
water room mother area money story fact month lot right study book eye job word business issue side kind head house
service friend father power hour game line end member law car city community name president team minute idea kid
body information back parent face others level office door health person art war history party result change
morning reason research girl guy moment air teacher force education foot boy age policy process music market sense
nation plan college interest death experience effect class control care field development role effort rate heart
drug show leader light voice wife police mind price report decision son view relationship town road arm difference
river garden window table chair bread apple stone bridge winter summer autumn spring island forest valley hill lake
bird horse dog cat fish tree flower grass cloud rain snow wind sun moon star ocean coast harbour boat ship train
quiet bright small large early late warm cold green blue red yellow brown old new long short heavy light soft hard
walks carries finds keeps opens closes builds paints writes reads sings counts watches follows remembers forgets
slowly quickly often never always sometimes together alone again almost nearly perhaps behind beyond under above
the a of and to in on with from by near over after before while because although`)

// ---------------------------------------------------------------- judging

// The verdicts of one probe.
const (
	Pass = "pass" // the engine took the prompt and the answer gave the needle back
	Fail = "fail" // refused for its length, an error, or the needle missing
	Slow = "slow" // no answer within the deadline: neither a pass nor a fail
)

// Answer is what came back for one probe, as the gateway saw it.
type Answer struct {
	OK      bool          // the node answered (to its end, or to the gateway's bound)
	Error   string        // the error category of a node's error answer (gateway/response.go errCategory), "" for none
	Late    bool          // no answer by the deadline
	Text    string        // the answer's text (content and reasoning)
	Prefill time.Duration // from the send to the first text; 0 without any
	// NodePromptTokens is the node's own count of the prompt (its done message), 0 if none.
	NodePromptTokens int
}

// Errors that say nothing about the node's engine: the probe has no answer and is tried again.
var noAnswerErrors = map[string]bool{"node paused": true, "node disconnected": true, "context canceled": true}

// Attempt is one judged probe.
type Attempt struct {
	At               time.Time `json:"at"`
	Node             string    `json:"node"`
	Verdict          string    `json:"verdict"` // Pass, Fail or Slow
	Reason           string    `json:"reason,omitempty"`
	PromptTokens     int       `json:"prompt_tokens"`
	Counted          bool      `json:"counted"` // PromptTokens by the gateway's tokenizer (else an estimate)
	NodePromptTokens int       `json:"node_prompt_tokens,omitempty"`
	NeedleDepth      float64   `json:"needle_depth"`
	PrefillMs        int64     `json:"prefill_ms"`            // to the first text, the gateway's own clock; the deadline when slow
	PrefillTPS       float64   `json:"prefill_tps,omitempty"` // prompt tokens a second over PrefillMs
	SlowMark         bool      `json:"slow_mark,omitempty"`   // answered, but slower than min_prefill_tps
}

// ErrNoAnswer: the probe got no answer to judge (the node left, paused, or a person's request took the
// slot). It is tried again.
var ErrNoAnswer = errors.New("no answer")

// Judge turns an answer into an attempt; ErrNoAnswer when there is none to judge.
func Judge(p *Prompt, a Answer, deadline time.Duration, minTPS float64, node string, now time.Time) (Attempt, error) {
	at := Attempt{At: now.UTC(), Node: node, PromptTokens: p.Tokens, Counted: p.Counted, NodePromptTokens: a.NodePromptTokens,
		NeedleDepth: math.Round(p.Depth*1000) / 1000}
	tps := func(d time.Duration) float64 {
		if d <= 0 {
			return 0
		}
		return math.Round(float64(p.Tokens)/d.Seconds()*10) / 10
	}
	switch {
	case a.Late || a.Error == "engine stalled":
		at.Verdict, at.PrefillMs, at.PrefillTPS = Slow, deadline.Milliseconds(), tps(deadline)
		at.Reason = fmt.Sprintf("no answer within %v: its prefill ran under %.0f tokens a second", deadline, at.PrefillTPS)
		if a.Error != "" {
			at.Reason = "the node's engine timed out before its first token"
		}
		return at, nil
	case a.Error == "context_length_exceeded":
		at.Verdict, at.Reason = Fail, "the engine refused the prompt for its length: it does not serve the tier's context"
		return at, nil
	case a.Error != "" && noAnswerErrors[a.Error]:
		return at, ErrNoAnswer
	case a.Error != "":
		at.Verdict, at.Reason = Fail, "the node answered with an error: "+a.Error
		return at, nil
	case !a.OK:
		return at, ErrNoAnswer
	}
	at.PrefillMs, at.PrefillTPS = a.Prefill.Milliseconds(), tps(a.Prefill)
	text := normal(a.Text)
	for _, d := range p.Decoys {
		// an answer that gives another label's code fails, beside the needle too: else an answer
		// that lists every code in the prompt would pass without reading the question
		if strings.Contains(text, normal(d)) {
			at.Verdict = Fail
			at.Reason = "the answer gave the code of another label than the one asked for"
			return at, nil
		}
	}
	if !strings.Contains(text, normal(p.Needle)) {
		at.Verdict = Fail
		at.Reason = fmt.Sprintf("the answer did not give back the code placed at %.0f%% of the prompt", 100*p.Depth)
		return at, nil
	}
	at.Verdict = Pass
	at.SlowMark = minTPS > 0 && at.PrefillTPS > 0 && at.PrefillTPS < minTPS
	return at, nil
}

// normal keeps the letters and digits of s, upper case: "k7qx - 2m94" and "K7QX-2M94" match.
func normal(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ChunkText is the text of a streamed chunk: its content and reasoning.
func ChunkText(data []byte) string {
	var c struct {
		Choices []struct {
			Delta struct {
				Content   string `json:"content"`
				Reasoning string `json:"reasoning_content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal(data, &c) != nil {
		return ""
	}
	var s string
	for _, ch := range c.Choices {
		s += ch.Delta.Reasoning + ch.Delta.Content
	}
	return s
}

// Body is the probe's request: one user message, greedy, no thinking, as the model check's format-1
// probes; the gateway adds the stream fields.
func Body(model, text string, answerTokens int) map[string]any {
	return map[string]any{"model": model, "messages": []any{map[string]any{"role": "user", "content": text}},
		"max_tokens": answerTokens, "temperature": 0, "chat_template_kwargs": map[string]any{"enable_thinking": false}}
}

// ---------------------------------------------------------------- records

// Results of a record (Record.Result).
const (
	Pending = "pending" // no judged probe yet
)

// MaxJudged: a key is probed until a pass or this many judged probes; MaxDropped: and gives up after
// this many probes without an answer.
const (
	MaxJudged  = 2
	MaxDropped = 10
)

// Record is what the probe knows of one key: a node and model, or a pilot's connector host, agent and
// model (Key).
type Record struct {
	Key       string    `json:"key"`
	Node      string    `json:"node"`           // the node (a pilot) last probed or seen with this key
	Host      string    `json:"host,omitempty"` // a pilot's connector host, "<connector>/<host>"
	Operator  string    `json:"operator,omitempty"`
	Model     string    `json:"model"`
	Agent     string    `json:"agent,omitempty"`
	Ctx       int       `json:"ctx"`                 // the context it is probed at (the tier's)
	NodeCtx   int       `json:"node_ctx,omitempty"`  // the context the node announced (never used to size the probe)
	Attempts  []Attempt `json:"attempts,omitempty"`  // judged, oldest first, at most MaxJudged
	HeldNode  string    `json:"held_node,omitempty"` // the node its final fail held, until that hold is cleared
	Dropped   int       `json:"dropped"`             // probes without an answer
	LastDrop  string    `json:"last_drop,omitempty"` // why the last one had none
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// Key is the record key of a node serving model: for a pilot, its connector host (one BOINC host),
// agent and model, so that a host is probed once per app version and model whatever its pilots' ids;
// for any other node, its id and model. A pilot that is not bound to a host is keyed by its own id.
func Key(node, pilot, connector, host, agent, model string) string {
	if pilot != "" && host != "" {
		return "host:" + connector + "/" + host + "|" + agent + "|" + model
	}
	return "node:" + node + "|" + model
}

// Result is the record's result: Pending until a probe was judged, then Pass if one passed, else the
// latest verdict.
func (r *Record) Result() string {
	if len(r.Attempts) == 0 {
		return Pending
	}
	for _, a := range r.Attempts {
		if a.Verdict == Pass {
			return Pass
		}
	}
	return r.Attempts[len(r.Attempts)-1].Verdict
}

// Final reports whether the record is decided: a pass, MaxJudged judged probes, or MaxDropped without
// an answer.
func (r *Record) Final() bool {
	return r.Result() == Pass || len(r.Attempts) >= MaxJudged || r.Dropped >= MaxDropped
}

// FinalFail reports whether the record ends in a fail, what counts towards withholding: MaxJudged
// judged probes, every one a fail (a slow one never counts).
func (r *Record) FinalFail() bool {
	fails := 0
	for _, a := range r.Attempts {
		if a.Verdict == Fail {
			fails++
		}
	}
	return fails >= MaxJudged
}

// File adds a judged attempt.
func (r *Record) File(a Attempt) {
	r.Attempts = append(r.Attempts, a)
	if len(r.Attempts) > MaxJudged {
		r.Attempts = r.Attempts[len(r.Attempts)-MaxJudged:]
	}
}

// Drop counts a probe without an answer.
func (r *Record) Drop(why string) {
	r.Dropped++
	r.LastDrop = why
}

// Clone is a deep copy.
func (r *Record) Clone() *Record {
	c := *r
	c.Attempts = append([]Attempt(nil), r.Attempts...)
	return &c
}
