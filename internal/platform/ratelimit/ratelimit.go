// Package ratelimit limits how often a key, such as a client IP or an email,
// may do something, with one token bucket per key held in memory. Limits
// are per process: with several instances each one counts on its own.
package ratelimit

import (
	"errors"
	"math"
	"sync"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Rule allows a burst of Burst requests, then one more every Every.
type Rule struct {
	Burst int
	Every time.Duration
}

// sweepAt is the bucket count at which full buckets, which hold no
// information, are dropped.
const sweepAt = 10_000

type bucket struct {
	tokens float64
	at     time.Time
}

// Limiter is safe for concurrent use.
type Limiter struct {
	rule  Rule
	clock contracts.Clock

	mu      sync.Mutex
	buckets map[string]*bucket
}

var errBadRule = errors.New("ratelimit: a rule needs a burst of at least 1 and a positive interval")

func New(rule Rule, clock contracts.Clock) (*Limiter, error) {
	if rule.Burst < 1 || rule.Every <= 0 {
		return nil, errBadRule
	}
	return &Limiter{rule: rule, clock: clock, buckets: make(map[string]*bucket)}, nil
}

// Allow takes a token for key. When none is left it returns false and how
// long until one is.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= sweepAt {
			l.sweep(now)
		}
		b = &bucket{tokens: float64(l.rule.Burst), at: now}
		l.buckets[key] = b
	}
	b.tokens = l.refill(b, now)
	b.at = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration(math.Ceil((1 - b.tokens) * float64(l.rule.Every)))
	return false, wait
}

func (l *Limiter) refill(b *bucket, now time.Time) float64 {
	elapsed := now.Sub(b.at)
	if elapsed <= 0 {
		return b.tokens
	}
	return math.Min(float64(l.rule.Burst), b.tokens+float64(elapsed)/float64(l.rule.Every))
}

// sweep drops buckets that have refilled completely.
func (l *Limiter) sweep(now time.Time) {
	for k, b := range l.buckets {
		if l.refill(b, now) >= float64(l.rule.Burst) {
			delete(l.buckets, k)
		}
	}
}

// Len returns how many keys are tracked.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}
