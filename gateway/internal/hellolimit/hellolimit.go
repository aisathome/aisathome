// Package hellolimit limits how often one node token may connect to the gateway: a token bucket per
// token, so a broken or hostile node that reconnects in a tight loop is turned away before the
// gateway upgrades the connection, reads its hello and registers it. The simultaneous connections of a
// token are capped elsewhere (the gateway's max_nodes_per_token); this caps how often.
//
// A key is whatever names the token to the caller: the gateway passes a hash of the token, never the
// token, so neither the map nor anything logged from it holds a credential. Only an attempt the caller
// has authenticated makes or takes from a bucket (Allow); before authentication, Check refuses a key
// whose bucket is already empty, so a token that keeps being refused costs no authentication either,
// while an unknown token, which never gets a bucket, cannot fill the map.
//
// Memory is bounded: a bucket untouched long enough to have refilled completely is dropped (keeping it
// is the same as starting a new one; refusals it had not reported yet stay in the total, Refused), and
// the map holds at most MaxKeys
// buckets. When it is full of buckets still in use, a new key is allowed without one: the limit fails
// open, never shut, so a crowd of tokens cannot lock out an honest node.
//
// SPDX-License-Identifier: Apache-2.0
package hellolimit

import (
	"math"
	"sync"
	"time"
)

const (
	// DefaultMaxKeys bounds the buckets kept: far above the node tokens of a pilot network (each is a
	// few dozen bytes), well below what would matter for memory.
	DefaultMaxKeys = 65536
	// LogEvery is how often a token that keeps being refused is reported (Decision.Log).
	LogEvery = time.Minute
	// sweepFull: with the map full, stale buckets are looked for at most this often, so a full map
	// does not cost a walk over it on every attempt.
	sweepFull = time.Second
)

// Options set a limiter's rate and burst.
type Options struct {
	// PerMinute is the refill rate, attempts a minute; 0 or less turns the limit off.
	PerMinute float64
	// Burst is the most attempts allowed at once, and what a new token starts with; 0 or less turns
	// the limit off.
	Burst int
	// MaxKeys bounds the buckets kept; 0 or less: DefaultMaxKeys.
	MaxKeys int
	// Now is the clock; nil: time.Now.
	Now func() time.Time
}

// Limiter is the per-token buckets. A nil *Limiter is off: it allows everything.
type Limiter struct {
	perSec  float64
	burst   float64
	maxKeys int
	now     func() time.Time
	// idle: a bucket untouched this long has refilled completely (burst/perSec), and its last report
	// is older than LogEvery.
	idle time.Duration

	mu      sync.Mutex
	buckets map[string]*bucket
	swept   time.Time
	refused int64 // attempts refused since the limiter was made
}

type bucket struct {
	tokens float64
	last   time.Time // when tokens was last brought up to date
	// logged: when a refusal of this key was last reported; held: refusals since then, not yet reported.
	logged time.Time
	held   int
	who    Who // the latest Allow's, for reports
}

// New makes a limiter, or nil (off) when the rate or the burst is not above zero.
func New(o Options) *Limiter {
	if o.PerMinute <= 0 || o.Burst <= 0 {
		return nil
	}
	if o.MaxKeys <= 0 {
		o.MaxKeys = DefaultMaxKeys
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	l := &Limiter{perSec: o.PerMinute / 60, burst: float64(o.Burst), maxKeys: o.MaxKeys, now: o.Now,
		buckets: map[string]*bucket{}}
	l.idle = max(time.Duration(l.burst/l.perSec*float64(time.Second)), LogEvery)
	return l
}

// Who names a token in reports: what the caller learned when it authenticated the token (its node
// id and operator), never the token. Allow keeps the latest with the bucket, so that a refusal from
// Check, which runs before authentication, can name the token too.
type Who struct{ Node, Operator string }

// Decision is the answer to one attempt.
type Decision struct {
	// OK: the attempt may go on. Allow took one from its bucket; a refused attempt takes nothing.
	OK bool
	// RetryAfter (refused only): when the bucket next allows one, at least a second.
	RetryAfter time.Duration
	// Log (refused only): report this refusal; Refused is how many of the key's attempts were refused
	// since its last report, this one included, and Who names the token. At most one report per key
	// per LogEvery.
	Log     bool
	Refused int
	Who     Who
}

// Allow decides one attempt by key, of a token the caller has authenticated (who names it), and takes
// one from its bucket when it may go on. Only Allow makes a bucket.
func (l *Limiter) Allow(key string, who Who) Decision {
	if l == nil {
		return Decision{OK: true}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now() // under the lock: a later attempt never sees an earlier time than one before it
	if now.Sub(l.swept) >= l.idle {
		l.sweepLocked(now)
	}
	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= l.maxKeys && now.Sub(l.swept) >= sweepFull {
			l.sweepLocked(now)
		}
		if len(l.buckets) >= l.maxKeys {
			return Decision{OK: true} // full of buckets in use: fail open
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.who = who
	l.refillLocked(b, now)
	if b.tokens >= 1 {
		b.tokens--
		return Decision{OK: true}
	}
	return l.refuseLocked(b, now)
}

// Check is the cheap answer before authentication: refused when key has a bucket and it is empty,
// otherwise OK. It takes nothing and makes no bucket, so a key no authenticated attempt has used
// (an unknown token) never gets one; such an attempt goes on to authentication and Allow.
func (l *Limiter) Check(key string) Decision {
	if l == nil {
		return Decision{OK: true}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil {
		return Decision{OK: true}
	}
	now := l.now()
	l.refillLocked(b, now)
	if b.tokens >= 1 {
		return Decision{OK: true}
	}
	return l.refuseLocked(b, now)
}

// refillLocked brings b's tokens up to now. Its time only moves forward: a clock that steps back
// (or an attempt timed before the last one) adds nothing and moves nothing.
func (l *Limiter) refillLocked(b *bucket, now time.Time) {
	if d := now.Sub(b.last); d > 0 {
		b.tokens = math.Min(l.burst, b.tokens+d.Seconds()*l.perSec)
		b.last = now
	}
}

// refuseLocked counts a refused attempt on b and says when to retry and whether to report it.
func (l *Limiter) refuseLocked(b *bucket, now time.Time) Decision {
	l.refused++
	b.held++
	wait := time.Duration(math.Ceil((1-b.tokens)/l.perSec)) * time.Second
	dec := Decision{RetryAfter: max(wait, time.Second)}
	if b.logged.IsZero() || now.Sub(b.logged) >= LogEvery {
		dec.Log, dec.Refused, dec.Who = true, b.held, b.who
		b.logged, b.held = now, 0
	}
	return dec
}

// sweepLocked drops the buckets untouched for idle (b.last is never before b.logged).
func (l *Limiter) sweepLocked(now time.Time) {
	for k, b := range l.buckets {
		if now.Sub(b.last) >= l.idle {
			delete(l.buckets, k)
		}
	}
	l.swept = now
}

// Refused is how many attempts were refused since the limiter was made; 0 when it is off.
func (l *Limiter) Refused() int64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.refused
}

// Keys is how many buckets are kept.
func (l *Limiter) Keys() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}
