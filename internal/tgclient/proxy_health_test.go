package tgclient

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func waitProbe(t *testing.T, h *proxyHealth) {
	t.Helper()
	h.mu.Lock()
	done := h.inFlight
	h.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("probe did not finish")
		}
	}
}

func TestProxyHealthSingleFlightAndFreshness(t *testing.T) {
	var h proxyHealth
	var calls atomic.Int32
	release := make(chan struct{})
	probe := func(ctx context.Context) error {
		calls.Add(1)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for i := 0; i < 20; i++ {
		_, ok := h.snapshot(context.Background(), probe)
		if ok {
			t.Fatal("unverified connected")
		}
	}
	close(release)
	waitProbe(t, &h)
	if calls.Load() != 1 {
		t.Fatalf("not single flight: %d", calls.Load())
	}
	checked, ok := h.snapshot(context.Background(), probe)
	if checked.IsZero() || !ok {
		t.Fatal("fresh successful probe unavailable")
	}
	h.mu.Lock()
	h.checkedAt = time.Now().Add(-proxyProbeMaxAge - time.Second)
	h.mu.Unlock()
	release2 := make(chan struct{})
	_, ok = h.snapshot(context.Background(), func(context.Context) error { <-release2; return errors.New("offline") })
	if ok {
		t.Fatal("expired health claimed connected")
	}
	close(release2)
	waitProbe(t, &h)
	_, ok = h.snapshot(context.Background(), probe)
	if ok {
		t.Fatal("failed health claimed connected")
	}
}

func TestProxyHealthCompletionCannotReviveCanceledOrReplacementRunner(t *testing.T) {
	var old, fresh proxyHealth
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	old.snapshot(ctx, func(context.Context) error { <-release; return nil })
	cancel()
	close(release)
	waitProbe(t, &old)
	if _, ok := old.snapshot(ctx, func(context.Context) error { t.Error("probe started after cancel"); return nil }); ok {
		t.Fatal("canceled instance healthy")
	}
	fresh.mu.Lock()
	ok := fresh.healthy
	at := fresh.checkedAt
	fresh.mu.Unlock()
	if ok || !at.IsZero() {
		t.Fatal("old completion polluted replacement")
	}
}
