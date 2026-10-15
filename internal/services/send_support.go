package services

import (
	"context"
	"sync"
	"time"
)

// Pacer is the shared send-rate limiter.
//
// The previous RateLimiter was constructed inside each campaign run, so every
// campaign started with a fresh burst allowance and the configured rate was a
// per-campaign figure rather than a platform-wide one. Ten campaigns run back to
// back therefore sent ten full bursts, never a sustained limit. One pacer per
// process is the shared state the setting was always meant to describe.
type Pacer struct {
	mu         sync.Mutex
	interval   time.Duration
	pauseEvery int
	pauseFor   time.Duration
	sent       int
	last       time.Time
	started    bool
}

// NewPacer returns a pacer at perSecond messages/second, pausing pauseFor after
// every pauseEvery messages.
func NewPacer(perSecond, pauseEvery int, pauseFor time.Duration) *Pacer {
	if perSecond <= 0 {
		perSecond = 2
	}
	if pauseEvery <= 0 {
		pauseEvery = 50
	}
	if pauseFor <= 0 {
		pauseFor = 5 * time.Second
	}
	// Integer division here floors, so a rate above the divisor would produce a
	// zero interval and disable pacing entirely. Clamping to 1 means the
	// fastest expressible rate is one message per interval, never unlimited.
	interval := time.Second / time.Duration(perSecond)
	if interval <= 0 {
		interval = time.Millisecond
	}
	return &Pacer{interval: interval, pauseEvery: pauseEvery, pauseFor: pauseFor}
}

// Wait blocks until the caller may send the next message.
func (p *Pacer) Wait(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := time.Now()
	if p.started {
		if wait := p.interval - now.Sub(p.last); wait > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
	} else {
		p.started = true
	}

	p.sent++
	if p.pauseEvery > 0 && p.sent%p.pauseEvery == 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(p.pauseFor):
		}
	}

	p.last = time.Now()
	return nil
}

// SentCount reports how many messages the pacer has paced.
func (p *Pacer) SentCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent
}

// Reset clears pacing state so a resumed worker does not immediately pause.
func (p *Pacer) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = 0
	p.started = false
	p.last = time.Time{}
}

// RateLimiter is the previous per-campaign limiter, kept as a thin alias so
// existing callers and tests keep working. New code should use Pacer, which is
// shared across campaigns.
type RateLimiter = Pacer

// NewRateLimiter returns a pacer with the same signature as before.
func NewRateLimiter(perSecond, pauseEvery int, pauseFor time.Duration) *Pacer {
	return NewPacer(perSecond, pauseEvery, pauseFor)
}

// sharedPacer is the process-wide send rate.
//
// Created per campaign previously, so every campaign started with a fresh burst
// allowance and the configured rate was a per-campaign figure. Ten campaigns
// back to back sent ten full bursts and never a sustained limit.
var (
	sharedPacerMu sync.Mutex
	sharedPacer   *Pacer
	sharedPacing  pacerKey
)

// pacerKey identifies a pacing configuration. A change to the rate, the burst
// size or the pause duration has to take effect without a restart, exactly as a
// change to the daily cap does.
type pacerKey struct {
	perSecond  int
	pauseEvery int
	pauseFor   time.Duration
}

func newSharedPacer(perSecond, pauseEvery int, pauseFor time.Duration) *Pacer {
	sharedPacerMu.Lock()
	defer sharedPacerMu.Unlock()

	key := pacerKey{perSecond: perSecond, pauseEvery: pauseEvery, pauseFor: pauseFor}
	if sharedPacer != nil && sharedPacing != key {
		sharedPacer = nil
	}
	if sharedPacer == nil {
		sharedPacer = NewPacer(perSecond, pauseEvery, pauseFor)
		sharedPacing = key
	}
	return sharedPacer
}

// sharedBudget is the process-wide sending allowance.
//
// A budget created per campaign was reset by every campaign and by every
// restart, so SMS_DAILY_MAX was not a daily cap at all: the documented failure
// mode in config.go -- a runaway retry burning a month's allowance in one run --
// was entirely possible. One process-wide budget bounds the whole deployment.
var (
	sharedBudgetMu sync.Mutex
	sharedBudget   *DailyBudget
)

func newSharedDailyBudget(max int, nowFn func() time.Time) *DailyBudget {
	sharedBudgetMu.Lock()
	defer sharedBudgetMu.Unlock()

	// A changed limit must take effect; otherwise an operator who lowers the cap
	// after a runaway would keep the old, higher one until a restart.
	if sharedBudget != nil && sharedBudget.max != max {
		sharedBudget = nil
	}
	if sharedBudget == nil {
		sharedBudget = NewDailyBudget(max, nowFn)
	}
	return sharedBudget
}

// ResetSharedSendState clears the process-wide pacer and budget. Used by tests
// and available to an operator-triggered reset.
func ResetSharedSendState() {
	sharedBudgetMu.Lock()
	sharedBudget = nil
	sharedBudgetMu.Unlock()

	sharedPacerMu.Lock()
	sharedPacer = nil
	sharedPacing = pacerKey{}
	sharedPacerMu.Unlock()
}

// atomicAddInt increments a counter shared between the send workers.
//
// The outcome counters are plain ints in a struct, so a mutex is used rather
// than atomic.AddInt64: a 64-bit atomic operation needs 8-byte alignment that an
// int field does not guarantee, and reinterpreting one through unsafe would
// compile on 64-bit and fail on 32-bit at run time.
func atomicAddInt(mu *sync.Mutex, counter *int, delta int) {
	mu.Lock()
	*counter += delta
	mu.Unlock()
}
