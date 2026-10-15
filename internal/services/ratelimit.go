package services

import (
	"fmt"
	"sync"
	"time"
)

// DailyBudget caps how many messages may be sent in a UTC day, so a runaway
// retry loop cannot burn an entire month's allowance in one afternoon.
type DailyBudget struct {
	mu     sync.Mutex
	max    int
	used   int
	dayKey string
	nowFn  func() time.Time
}

// NewDailyBudget returns a budget of max messages per UTC day. max <= 0 means
// unlimited.
func NewDailyBudget(max int, nowFn func() time.Time) *DailyBudget {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &DailyBudget{max: max, nowFn: nowFn}
}

// Allow reserves one message, reporting whether it fits in today's budget.
func (b *DailyBudget) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.max <= 0 {
		return true
	}

	today := b.nowFn().UTC().Format("2006-01-02")
	if b.dayKey != today {
		// New UTC day: the allowance resets.
		b.dayKey = today
		b.used = 0
	}

	if b.used >= b.max {
		return false
	}
	b.used++
	return true
}

// Used reports how many messages have been sent today.
func (b *DailyBudget) Used() int {
	b.mu.Lock()
	defer b.mu.Unlock()

	today := b.nowFn().UTC().Format("2006-01-02")
	if b.dayKey != today {
		return 0
	}
	return b.used
}

// Remaining reports how many messages are left today (unlimited if max <= 0).
func (b *DailyBudget) Remaining() int {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.max <= 0 {
		return -1
	}
	today := b.nowFn().UTC().Format("2006-01-02")
	if b.dayKey != today {
		return b.max
	}
	left := b.max - b.used
	if left < 0 {
		return 0
	}
	return left
}

// String renders the budget for operator-facing messages.
func (b *DailyBudget) String() string {
	if b.max <= 0 {
		return "no daily limit"
	}
	return fmt.Sprintf("%d/%d used today", b.Used(), b.max)
}
