package tgclient

import (
	"context"
	"errors"
	"log"
	"net"
	"time"

	"github.com/gotd/td/exchange"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tgerr"
)

// Categories are allowlisted; never render errors, accounts, URLs or peers.
func connectionReason(err error) string {
	if err == nil {
		return "unexpected_exit"
	}
	if auth.IsUnauthorized(err) || tgerr.Is(err, "AUTH_KEY_UNREGISTERED", "AUTH_KEY_DUPLICATED", "SESSION_EXPIRED", "SESSION_REVOKED", "USER_DEACTIVATED", "USER_DEACTIVATED_BAN") {
		return "authorization_invalid"
	}
	if errors.Is(err, exchange.ErrKeyFingerprintNotFound) {
		return "key_fingerprint_invalid"
	}
	if errors.Is(err, context.Canceled) {
		return "internal_cancellation"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var n net.Error
	if errors.As(err, &n) && n.Timeout() {
		return "timeout"
	}
	return "connection_failure"
}

func retryDelay(previous time.Duration) time.Duration {
	if previous <= 0 {
		return time.Second
	}
	if previous >= 30*time.Second {
		return 30 * time.Second
	}
	next := previous * 2
	if next > 30*time.Second {
		next = 30 * time.Second
	}
	return next
}

// OnDead is synchronous in gotd's connection teardown. Never lock, log or
// restart here; dropping a diagnostic is preferable to delaying reconnection.
func (r *runner) onDead(err error) {
	select {
	case r.events <- connectionReason(err):
	default:
	}
}

// One watcher per generation, with no HTTP/task/keepalive dependency. gotd
// retains full ownership of live reconnects; only completed Run may be replaced.
func (s *Service) supervise(id string, r *runner) {
	defer close(r.supervisedDone)
	for {
		select {
		case reason := <-r.events:
			log.Printf("telegram_connection phase=connection_dead generation=%d reason=%s", r.generation, reason)
		case <-r.done:
			goto exited
		}
	}
exited:
	log.Printf("telegram_connection phase=run_exit generation=%d reason=%s", r.generation, r.exitReason)
	if s.ctx.Err() != nil || r.suppressed.Load() || r.terminal() {
		return
	}
	delay := time.Until(r.retryAfter)
	for {
		timer := time.NewTimer(delay)
		select {
		case <-s.ctx.Done():
			timer.Stop()
			return
		case <-r.suppressDone:
			timer.Stop()
			return
		case <-timer.C:
		}
		s.appMu.Lock()
		s.mu.Lock()
		current := s.runners[id]
		s.mu.Unlock()
		if s.ctx.Err() != nil || s.proxyBlocked() || current != r || r.suppressed.Load() || r.terminal() {
			s.appMu.Unlock()
			return
		}
		replacement, err := s.startRunner(id)
		s.appMu.Unlock()
		if err == nil && replacement != r {
			return
		}
		// Local construction failures also back off, retaining the old state/owner.
		delay = retryDelay(delay)
		log.Printf("telegram_connection phase=restart_wait generation=%d reason=construction_failure", r.generation)
	}
}

func (r *runner) terminal() bool {
	return r.terminalFailure.Load() != 0
}
