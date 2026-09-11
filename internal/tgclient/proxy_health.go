package tgclient

import (
	"context"
	"sync"
	"time"
)

const proxyProbeRefresh = 2 * time.Second
const proxyProbeMaxAge = 5 * time.Second

// Owned by one immutable runner instance, never shared with a replacement.
// Probe completion cannot update service lifecycle or a new runner's state.
type proxyHealth struct {
	mu        sync.Mutex
	checkedAt time.Time
	healthy   bool
	inFlight  chan struct{}
}

func (h *proxyHealth) snapshot(ctx context.Context, probe func(context.Context) error) (time.Time, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if ctx.Err() != nil {
		return h.checkedAt, false
	}
	checked, healthy := h.checkedAt, h.healthy && !h.checkedAt.IsZero() && now.Sub(h.checkedAt) < proxyProbeMaxAge
	if h.inFlight == nil && (h.checkedAt.IsZero() || now.Sub(h.checkedAt) >= proxyProbeRefresh) {
		done := make(chan struct{})
		h.inFlight = done
		go func() {
			probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			err := probe(probeCtx)
			ok := err == nil && probeCtx.Err() == nil
			cancel()
			h.mu.Lock()
			h.checkedAt = time.Now()
			h.healthy = ok && ctx.Err() == nil
			h.inFlight = nil
			close(done)
			h.mu.Unlock()
		}()
	}
	return checked, healthy
}
