package tgclient

import (
	"context"
	"errors"
	"io"

	"github.com/9904099/teldeck/internal/queue"
	"github.com/gotd/td/rpc"
	"github.com/gotd/td/tgerr"
)

var errDownloadAccountStarting = errors.New("download_account_starting")

func classifyDownloadError(ctx context.Context, r *runner, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if r != nil && (r.suppressed.Load() || r.terminal()) {
		return errors.New("connection_policy_changed")
	}
	// Telegram RPC rejection is not an unhealthy network path.
	var rejection *tgerr.Error
	if errors.As(err, &rejection) {
		return err
	}
	// Successful writes without an ACK are not a healthy path. Match gotd's
	// typed exhaustion, not generic retry text. A closed engine likewise cannot
	// serve downloads; caller cancellation and lifecycle withdrawal win above.
	var ackLimit *rpc.RetryLimitReachedErr
	if errors.As(err, &ackLimit) || errors.Is(err, rpc.ErrEngineClosed) {
		return &queue.NetworkError{Cause: err}
	}
	if errors.Is(err, errDownloadAccountStarting) || queue.IsNetworkError(err) || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return &queue.NetworkError{Cause: err}
	}
	return err
}

// Registered once at scheduler construction; invoked under application lifecycle
// lock, before logout/route replacement can let stale downloads revive.
func (s *Service) SetDownloadInvalidator(fn func(context.Context, string) error) {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	s.invalidateDownloads = fn
}
func (s *Service) withdrawDownloads(ctx context.Context, account string) error {
	if s.invalidateDownloads != nil {
		return s.invalidateDownloads(ctx, account)
	}
	return nil
}
