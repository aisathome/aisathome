// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"fmt"
	"strings"
	"time"

	"github.com/aisathome/aisathome/node/setup"
)

// refusal is what the pilot tells the volunteer of a card it cannot use now, in one frame for every cause:
// what happened, the memory other programs hold on the card when it was measured (the one cause a volunteer
// can change at once; else the cause's own hint, if any), and what happens to the task. The client's "Postponed:" line says the same, shorter.
// The figures behind it (the tier, the test) go to the log line only.
type refusal struct {
	desc      string    // the card ("NVIDIA GeForce RTX 4080")
	totalMiB  int       // its memory
	cause     string    // what happened, after "AIs@home could not use this GPU (<card>): "
	short     string    // the same for the client's line, which starts with it
	othersMiB int       // the memory other programs held on the card; 0 when not measured or not material (othersOn)
	othersAt  bool      // othersMiB is from an earlier test, a remembered refusal's: told in the past, as of that test
	hint      string    // what the volunteer can do instead, when othersMiB is 0; "" for none
	until     time.Time // when the card is tried again
	detail    []any     // for the log line
}

// outcome is what became of the task of a refusal.
type outcome int

const (
	postponed   outcome = iota // postponed until the refusal's until
	endedError                 // ended, as an error
	endedServed                // ended, for the credit of what it served before
)

// whenText is how a refusal writes a time: "2 Jan 13:04 UTC".
func whenText(t time.Time) string { return t.UTC().Format("2 Jan 15:04") + " UTC" }

// message is the refusal as the volunteer reads it (the summary's error, the task's stderr), for how.
func (f refusal) message(how outcome) string {
	var b strings.Builder
	fmt.Fprintf(&b, "AIs@home could not use this GPU (%s): %s.", f.desc, f.cause)
	if f.othersMiB > 0 && f.totalMiB > 0 && f.othersAt {
		fmt.Fprintf(&b, " Other programs used %s GB of its %s GB of memory during that test: close them (a game, a browser, another GPU task).",
			gb(f.othersMiB), gb(f.totalMiB))
	} else if f.othersMiB > 0 && f.totalMiB > 0 {
		fmt.Fprintf(&b, " Other programs use %s GB of its %s GB of memory: close them (a game, a browser, another GPU task).",
			gb(f.othersMiB), gb(f.totalMiB))
	} else if f.hint != "" {
		b.WriteString(" " + f.hint)
	}
	switch how {
	case postponed:
		// Not "the task is tried again": on Linux the postponed task completes once the delay is over, and
		// the next task tries the card (postpone.go).
		fmt.Fprintf(&b, " The task is postponed; AIs@home tries this GPU again after %s.", whenText(f.until))
	case endedError:
		b.WriteString(" The task ends with an error.")
	case endedServed:
		b.WriteString(" The task ends; what it served before still counts.")
	}
	return b.String()
}

// postponeReason is the refusal for the client's "Postponed:" line (postponeReason cuts it to fit).
func (f refusal) postponeReason() string {
	others := ""
	if f.othersMiB > 0 && f.totalMiB > 0 {
		others = fmt.Sprintf("; other programs use %s of its %s GB", gb(f.othersMiB), gb(f.totalMiB))
	}
	return fmt.Sprintf("%s%s; tried again after %s", f.short, others, whenText(f.until))
}

// slowRefusal is the refusal of card d below the speed floor minTPS at its test p (p.At; the other programs'
// memory then). s is that test when it ran in this pilot, nil when the refusal was remembered.
func slowRefusal(d Device, p speedPass, s *setup.Speed, minTPS float64) refusal {
	f := refusal{desc: d.Desc, totalMiB: d.TotalMiB, othersMiB: p.OthersMiB, until: p.At.Add(slowCacheFor),
		hint:   "If its clocks or power limit are lowered, undo that.",
		short:  fmt.Sprintf("this GPU writes %.1f tokens/s after a long prompt, AIs@home needs %g", p.TPS, minTPS),
		detail: []any{"tps", p.TPS, "min_tps", minTPS, "tested_at", p.At.UTC().Format(time.RFC3339), "others_mib", p.OthersMiB, "others_when", p.OthersWhen}}
	if s != nil {
		f.cause = fmt.Sprintf("it writes %.1f tokens/s after a %d-token prompt, the network needs at least %g", s.TPS, s.PromptTokens, minTPS)
	} else {
		f.cause = fmt.Sprintf("it wrote %.1f tokens/s at its speed test at %s, the network needs at least %g", p.TPS, whenText(p.At), minTPS)
		f.othersAt = true
	}
	return f
}

// memoryRefusal is the refusal of card d whose engine ran out of its memory for tier t (p: when, and the other
// programs' memory; memoryOthers).
func memoryRefusal(d Device, t setup.Tier, p speedPass) refusal {
	return refusal{desc: d.Desc, totalMiB: d.TotalMiB, othersMiB: p.OthersMiB, until: p.At.Add(memoryRetryAfter),
		cause: "it ran out of memory while loading the model", short: "this GPU ran out of memory loading the model",
		detail: []any{"tier", t.Name, "tier_text", t.Text(), "needs_free_mib", t.MinFreeMiB, "others_mib", p.OthersMiB, "others_when", p.OthersWhen}}
}
