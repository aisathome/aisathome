// Does the model check's probe shape still match the traffic? (modelcheck.go, docs/modelcheck.md)
//
// A reference recorded in a request shape (node/modelcheck, Format2) makes each probe the request the
// shape was taken from, with another prompt: the same tools, sampling, max_tokens and template
// switches. When the traffic changes (a new opencode release with other tools, a project's other
// sampling), the shape no longer matches it, and probes stand out again until the reference is
// recorded anew. frameWatch notes the frame (modelcheck.FrameSum: every field a node sees but the
// messages and the check's own) of each request of the shape's kind (with tools, or without, as the
// shape) to a checked node, per model, and once a day logs a warning when none matched the shape.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"log/slog"
	"sync"
	"time"

	"github.com/aisathome/aisathome/node/modelcheck"
)

const (
	// frameWindow is how long requests are counted before the shape is judged.
	frameWindow = 24 * time.Hour
	// frameMinRequests: fewer requests of the shape's kind in a window say nothing.
	frameMinRequests = 20
)

// frameWatch counts, per model with a shaped reference, the requests of its kind and those whose
// frame is the shape's. Its own lock; never taken with another held.
type frameWatch struct {
	mu   sync.Mutex
	want map[string]frameWant // model: the shape's frame
	seen map[string]*frameSeen
}

type frameWant struct {
	sum   string
	tools bool // the shape has tools: only requests with tools are of its kind
}

type frameSeen struct {
	since          time.Time
	total, matched int
}

// newFrameWatch watches the shaped references among refs (nil when there is none).
func newFrameWatch(refs map[string]*mcRef) *frameWatch {
	w := &frameWatch{want: map[string]frameWant{}, seen: map[string]*frameSeen{}}
	for model, r := range refs {
		if s := r.ref.Request.Shape; s != "" {
			w.want[model] = frameWant{sum: s.FrameSum(), tools: s.HasTools()}
		}
	}
	if len(w.want) == 0 {
		return nil
	}
	return w
}

// note counts one request body as a node gets it, for model, at now.
func (w *frameWatch) note(model string, body map[string]any, now time.Time) {
	if w == nil {
		return
	}
	want, ok := w.want[model]
	if !ok || hasTools(body) != want.tools {
		return
	}
	match := modelcheck.FrameSum(body) == want.sum // outside the lock: it encodes the tools
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.seen[model]
	if s == nil {
		s = &frameSeen{since: now}
		w.seen[model] = s
	}
	s.total++
	if match {
		s.matched++
	}
}

// check closes the windows older than frameWindow: a window of frameMinRequests or more requests none
// of which had the shape's frame is logged as a warning. It returns the models so warned (tests).
func (w *frameWatch) check(now time.Time, log *slog.Logger) []string {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var warned []string
	for model, s := range w.seen {
		if now.Sub(s.since) < frameWindow {
			continue
		}
		if s.total >= frameMinRequests && s.matched == 0 {
			log.Warn("model check: no request of the last day had the probes' request shape, so probes stand out: record the reference again in the current shape (docs/modelcheck.md)",
				"model", model, "requests", s.total)
			warned = append(warned, model)
		}
		delete(w.seen, model)
	}
	return warned
}
