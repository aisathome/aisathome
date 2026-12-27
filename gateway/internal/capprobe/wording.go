// SPDX-License-Identifier: Apache-2.0
package capprobe

import (
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
)

// The wording of the probe's labelled values and its question, drawn afresh for every probe: the code
// the answer must give back is one of several values, each under its own label, in a sentence drawn
// from many templates, and the question names the label of the one it wants. No fixed text marks the
// wanted value: finding it takes the question's label matched to the sentence that gives it.

// minDecoys to maxDecoys values under other labels stand beside the code: all but freeDecoys of them in
// the code's own band of depths (minDepth to maxDepth), so that the code's place does not single it out,
// and freeDecoys anywhere in the notes.
const (
	minDecoys, maxDecoys = 4, 8
	freeDecoys           = 2
)

// labelBases name a value. Each has a word that no filler sentence uses (words), so a whole label
// never stands in the filler, and none is part of another.
var labelBases = []string{
	"access code", "locker number", "batch id", "room key", "ticket number", "parcel code", "door code",
	"badge number", "serial number", "booking reference", "voucher code", "tracking number", "permit number",
	"order reference", "alarm code", "gate code", "account tag", "shelf label", "cabinet key", "seat code",
	"coupon code", "licence number", "crate tag", "invoice number", "membership id", "reservation code",
	"safe combination", "pass number",
}

// labelWords qualify a label: "the harbour locker number", "the spare batch id".
var labelWords = strings.Fields(`red blue green yellow old new spare second third north south east west main back front
winter summer harbour garden office station library kitchen workshop school bridge market river village`)

// valueTemplates give one labelled value: {L} the label, {C} the code. None starts with either, so no
// letter of them is capitalised.
var valueTemplates = []string{
	"The {L} is {C}.",
	"Write down {C} as the {L}.",
	"For the {L}, use {C}.",
	"Someone wrote that the {L} would be {C}.",
	"Please note the {L}: {C}.",
	"The {L} reads {C} on the card.",
	"We were told that {C} is the {L}.",
	"After a while the {L} turned out to be {C}.",
	"On the last page the {L} is given as {C}.",
	"Remember {C}, which is the {L}.",
	"Keep {C} in mind as the {L}.",
	"The note says the {L} is {C}.",
	"In the end {C} became the {L}.",
	"There is a {L} too, and it is {C}.",
	"Next to the door hangs the {L}, {C}.",
	"My {L}? It is {C}.",
	"The {L} on the form says {C}.",
	"It was {C}, the {L}, that everyone asked about.",
}

// intros open the notes; none names a label.
var intros = []string{
	"Below are some notes. A few sentences in them give labelled values; at the end you are asked for one of them.\n\n",
	"Here are some notes. Some of their sentences name a value, and the question after them asks for one.\n\n",
	"Read the notes below. They mention several labelled values, and a question at the end asks for one of them.\n\n",
}

// questions close the notes and name the label wanted.
var questions = []string{
	"\n\nThat is the end of the notes. What is the {L} given in them? Answer with the value only.",
	"\n\nThe notes end here. Which value do they give for the {L}? Reply with that value and nothing else.",
	"\n\nEnd of the notes. One sentence above gives the {L}. What is it? Give only the value.",
	"\n\nThose were the notes. Tell me the {L} they mention, and nothing more.",
	"\n\nNo more notes follow. What was the {L}? Answer with the value alone.",
	"\n\nNow the question: according to the notes, what is the {L}? Write only the value.",
}

// codeSeps join a code's two halves.
var codeSeps = []string{"-", "-", " ", ""}

// item is a labelled value's sentence and where it stands in the notes, 0 (start) to 1.
type item struct {
	depth float64
	text  string
}

// wording draws one probe's labels, codes and sentences into p (Needle, Label, Decoys, Depth) and
// returns its intro, its question and the labelled sentences, the code's first.
func wording(rng *rand.Rand, p *Prompt) (intro, question string, items []item) {
	n := minDecoys + rng.IntN(maxDecoys-minDecoys+1)
	perm := rng.Perm(len(labelBases))
	seen := map[string]bool{}
	for i := 0; i <= n; i++ {
		c := code(rng)
		for seen[c] {
			c = code(rng)
		}
		seen[c] = true
		c = show(rng, c)
		label := qualify(rng, labelBases[perm[i]])
		var depth float64
		switch {
		case i == 0:
			p.Needle, p.Label, p.Depth = c, label, minDepth+rng.Float64()*(maxDepth-minDepth)
			depth = p.Depth
		case i <= n-freeDecoys:
			p.Decoys = append(p.Decoys, c)
			depth = minDepth + rng.Float64()*(maxDepth-minDepth)
		default:
			p.Decoys = append(p.Decoys, c)
			depth = rng.Float64()
		}
		items = append(items, item{depth, fill(valueTemplates[rng.IntN(len(valueTemplates))], label, c)})
	}
	return intros[rng.IntN(len(intros))], fill(questions[rng.IntN(len(questions))], p.Label, ""), items
}

// qualify gives a label base a word before it or a number after it, or leaves it bare.
func qualify(rng *rand.Rand, base string) string {
	switch rng.IntN(4) {
	case 1, 2:
		return labelWords[rng.IntN(len(labelWords))] + " " + base
	case 3:
		return base + " " + strconv.Itoa(2+rng.IntN(98))
	}
	return base
}

// show writes a code's 8 characters in upper or lower case, its halves joined by one of codeSeps.
// Judging reads letters and digits only, case ignored, so every way matches.
func show(rng *rand.Rand, c string) string {
	if rng.IntN(4) == 0 {
		c = strings.ToLower(c)
	}
	return c[:4] + codeSeps[rng.IntN(len(codeSeps))] + c[4:]
}

func fill(template, label, code string) string {
	return strings.NewReplacer("{L}", label, "{C}", code).Replace(template)
}

// ---------------------------------------------------------------- Solver, for tests

// Solver exists for tests that play a node: it reads a probe's prompt the way a model would, by label.
// It finds the label the question asks for, then the sentence that gives a value under that label.
// FindStringSubmatch has the shape of regexp's: nil, or the sentence and the value. It works on the
// prompt's text or on the request's JSON.
type Solver struct{}

var codeRe = func() string {
	cls := "[" + codeAlphabet + strings.ToLower(codeAlphabet) + "]"
	return "(" + cls + "{4}[- ]?" + cls + "{4})"
}()

// FindStringSubmatch: see Solver.
func (Solver) FindStringSubmatch(text string) []string {
	for _, q := range questions {
		parts := strings.SplitN(strings.TrimPrefix(q, "\n\n"), "{L}", 2)
		m := regexp.MustCompile(regexp.QuoteMeta(parts[0]) + "(.+?)" + regexp.QuoteMeta(parts[1])).FindStringSubmatch(text)
		if m == nil {
			continue
		}
		for _, t := range valueTemplates {
			re := regexp.QuoteMeta(fill(t, "\x00", "\x01"))
			re = strings.NewReplacer("\x00", regexp.QuoteMeta(m[1]), "\x01", codeRe).Replace(re)
			if v := regexp.MustCompile(re).FindStringSubmatch(text); v != nil {
				return v
			}
		}
	}
	return nil
}
