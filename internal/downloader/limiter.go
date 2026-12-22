package downloader

import (
	"context"
	"sync"
	"time"
)

// RateLimiter is a process-wide token bucket shared by every download worker.
// A zero rate means unlimited. The rate can be changed while downloads run.
type RateLimiter struct {
	mu     sync.Mutex
	rate   int64
	tokens float64
	last   time.Time
}

func NewRateLimiter(rate int64) *RateLimiter {
	l := &RateLimiter{}
	l.SetRate(rate)
	return l
}

func (l *RateLimiter) SetRate(rate int64) {
	if l == nil {
		return
	}
	if rate < 0 {
		rate = 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rate = rate
	l.tokens = float64(rate)
	l.last = time.Now()
}

func (l *RateLimiter) Rate() int64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rate
}

// WaitN accounts n transferred bytes and sleeps while the bucket is in debt.
func (l *RateLimiter) WaitN(ctx context.Context, n int) error {
	if l == nil || n <= 0 {
		return nil
	}
	l.mu.Lock()
	if l.rate <= 0 {
		l.mu.Unlock()
		return nil
	}
	now := time.Now()
	burst := float64(l.rate)
	l.tokens += now.Sub(l.last).Seconds() * float64(l.rate)
	if l.tokens > burst {
		l.tokens = burst
	}
	l.last = now
	l.tokens -= float64(n)
	var delay time.Duration
	if l.tokens < 0 {
		delay = time.Duration(-l.tokens / float64(l.rate) * float64(time.Second))
	}
	l.mu.Unlock()
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
