package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
)

// Equal jitter: 0.5..1.0 of capped exponential delay. Never probe HTTP health;
// only re-resolution plus a real file byte can release the account circuit.
func networkDelay(attempt int) time.Duration {
	capDelay := time.Second * time.Duration(1<<min(attempt, 6))
	if capDelay > time.Minute {
		capDelay = time.Minute
	}
	return capDelay/2 + time.Duration(rand.Int64N(int64(capDelay/2)+1))
}

type networkProbe struct {
	taskID string
	cancel context.CancelFunc
}

func (s *Scheduler) suspendAccount(ctx context.Context, account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.SuspendNetworkAccount(ctx, account); err != nil {
		return err
	}
	for id, cancel := range s.active {
		task, err := s.store.Get(ctx, id)
		if account == "" || err != nil || task.AccountID == account {
			cancel()
		}
	}
	for id, probe := range s.probes {
		if account == "" || id == account {
			probe.cancel()
		}
	}
	return nil
}
func (s *Scheduler) bindSource(ctx context.Context, task queue.Task, source downloader.Source) error {
	if identified, ok := source.(interface{ Identity() string }); ok {
		return s.store.BindSource(ctx, task.ID, identified.Identity())
	}
	return nil
}
func (s *Scheduler) networkLoop(ctx context.Context) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var probes sync.WaitGroup
	defer probes.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		circuits, err := s.store.DueNetwork(ctx, time.Now())
		if err != nil {
			continue
		}
		for _, c := range circuits {
			if ctx.Err() != nil {
				return
			}
			probes.Add(1)
			go func(c queue.NetworkCircuit) { defer probes.Done(); s.probeNetwork(ctx, c) }(c)
		}
	}
}
func (s *Scheduler) probeNetwork(ctx context.Context, c queue.NetworkCircuit) {
	// Probes are read-only and bounded even when gotd keeps Run alive forever.
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	s.mu.Lock()
	// One in-flight probe per account, separate from worker cancellation ownership.
	if _, busy := s.probes[c.AccountID]; busy {
		s.mu.Unlock()
		cancel()
		return
	}
	current, err := s.store.Get(ctx, c.Task.ID)
	if err != nil || current.Status != queue.StatusNetworkWait || !current.UpdatedAt.Equal(c.Task.UpdatedAt) {
		s.mu.Unlock()
		cancel()
		return
	}
	s.probes[c.AccountID] = networkProbe{taskID: c.Task.ID, cancel: cancel}
	s.mu.Unlock()
	stage := "resolve"
	source, err := s.resolver.Resolve(probeCtx, c.Task)
	if err == nil {
		stage = "bind"
		err = s.bindSource(probeCtx, c.Task, source)
	}
	if err == nil {
		if source.Size() == 0 && c.Task.ExpectedSize == 0 {
			// No transport evidence exists for an empty source. Keep the circuit open;
			// DueNetwork prefers a nonempty candidate when one becomes available.
			err = &queue.NetworkError{Cause: errors.New("empty_source_cannot_verify_transport")}
		} else if source.Size() != c.Task.ExpectedSize {
			err = queue.ErrSourceChanged
		} else {
			// Probe the continuation path, never append. Worker will re-resolve identity
			// and reconcile real .part length again before any write.
			var off int64
			stage = "stat"
			if info, e := os.Lstat(c.Task.TempPath); e == nil {
				off = info.Size()
			} else if !errors.Is(e, os.ErrNotExist) {
				err = e
			}
			if err == nil && source.Size() > 0 {
				if off >= source.Size() {
					off = source.Size() - 1
				}
				var b [1]byte
				var n int
				stage = "read"
				n, err = source.ReadAt(b[:], off)
				if n == 1 && errors.Is(err, io.EOF) {
					err = nil
				}
				if n != 1 && err == nil {
					err = io.ErrUnexpectedEOF
				}
			}
		}
	}
	s.mu.Lock()
	delete(s.probes, c.AccountID)
	canceled := probeCtx.Err() != nil
	cancel()
	if ctx.Err() == nil {
		if err == nil && !canceled {
			if released, e := s.store.ReleaseNetwork(ctx, c); e == nil && released {
				s.wake()
			}
		} else {
			// A probe's timeout is networking; manual cancellation is not. Unknown and
			// permanent failures terminate only this candidate, not every account task.
			if !canceled && !queue.IsNetworkError(err) {
				status := queue.StatusFailed
				message := sourceProbeReason(stage, err)
				if errors.Is(err, queue.ErrSourceChanged) {
					status = queue.StatusBlockedSourceChanged
					message = "source_changed"
				}
				_ = s.store.FinishNetworkTask(ctx, c, status, message)
			}
			_ = s.store.DeferNetwork(ctx, c, time.Now().Add(networkDelay(c.Attempt+1)))
		}
	}
	s.mu.Unlock()
}

// Persist only fixed category/stage codes, never error text (which can contain
// proxy credentials or local paths). Unknown failures remain terminal; missing
// catalog metadata is not proof that the remote message no longer exists.
func sourceProbeReason(stage string, err error) string {
	var path *os.PathError
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "source_probe_catalog_missing:" + stage
	case stage == "stat", errors.As(err, &path), errors.Is(err, os.ErrPermission),
		errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT),
		errors.Is(err, syscall.EROFS), errors.Is(err, syscall.EIO):
		return "source_probe_storage_failed:" + stage
	case stage == "read":
		return "source_probe_read_failed:read"
	default:
		return "source_probe_failed:" + stage
	}
}
