package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
)

type Resolver interface {
	Resolve(context.Context, queue.Task) (downloader.Source, error)
}

type Options struct {
	MaxConcurrent  int
	ChunkSize      int
	RetryLimit     int
	RetryBaseDelay time.Duration
	SpeedLimit     int64
	// Parallel is the number of chunk requests in flight per file (default 1).
	Parallel int
	// MaxWorkers is the upper bound MaxConcurrent may be raised to at runtime.
	MaxWorkers int
	// GlobalSpeedLimit caps the combined throughput of all files (0 = off).
	GlobalSpeedLimit int64
}

// Settings are the download knobs adjustable while the scheduler runs.
type Settings struct {
	MaxConcurrent    int   `json:"max_concurrent"`
	Parallel         int   `json:"parallel_chunks"`
	GlobalSpeedLimit int64 `json:"speed_limit"`
	MaxWorkers       int   `json:"max_workers"`
}

type Scheduler struct {
	store    *queue.Store
	resolver Resolver
	opts     Options
	notify   chan struct{}
	mu       sync.Mutex
	active   map[string]context.CancelFunc
	probes   map[string]networkProbe
	limit    atomic.Int32
	parallel atomic.Int32
	limitMu  sync.Mutex
	limitCh  chan struct{}
	stats    *downloader.Stats
	limiter  *downloader.RateLimiter
}

func New(store *queue.Store, resolver Resolver, opts Options) *Scheduler {
	if opts.MaxConcurrent < 1 {
		opts.MaxConcurrent = 1
	}
	if opts.MaxWorkers < opts.MaxConcurrent {
		opts.MaxWorkers = opts.MaxConcurrent
	}
	if opts.ChunkSize < 1 {
		opts.ChunkSize = 512 * 1024
	}
	if opts.Parallel < 1 {
		opts.Parallel = 1
	}
	if opts.RetryBaseDelay <= 0 {
		opts.RetryBaseDelay = time.Second
	}
	s := &Scheduler{store: store, resolver: resolver, opts: opts, notify: make(chan struct{}, 1), active: map[string]context.CancelFunc{}, probes: map[string]networkProbe{}, limitCh: make(chan struct{}), stats: downloader.NewStats(), limiter: downloader.NewRateLimiter(opts.GlobalSpeedLimit)}
	s.limit.Store(int32(opts.MaxConcurrent))
	s.parallel.Store(int32(opts.Parallel))
	if lifecycle, ok := resolver.(interface {
		SetDownloadInvalidator(func(context.Context, string) error)
	}); ok {
		lifecycle.SetDownloadInvalidator(s.suspendAccount)
	}
	if lifecycle, ok := resolver.(interface {
		SetRouteRestorer(func(context.Context, []string) error)
	}); ok {
		lifecycle.SetRouteRestorer(s.resumeAfterRoute)
	}
	return s
}

// Stats exposes live per-task transfer speeds.
func (s *Scheduler) Stats() *downloader.Stats { return s.stats }

func (s *Scheduler) DownloadSettings() Settings {
	return Settings{MaxConcurrent: int(s.limit.Load()), Parallel: int(s.parallel.Load()), GlobalSpeedLimit: s.limiter.Rate(), MaxWorkers: s.opts.MaxWorkers}
}

// ApplyDownloadSettings changes limits for future claims and chunk requests.
// Lowering concurrency never interrupts running files; extra workers simply
// stop claiming once their current file finishes.
func (s *Scheduler) ApplyDownloadSettings(settings Settings) (Settings, error) {
	if settings.MaxConcurrent < 1 || settings.MaxConcurrent > s.opts.MaxWorkers {
		return s.DownloadSettings(), fmt.Errorf("max_concurrent must be between 1 and %d", s.opts.MaxWorkers)
	}
	if settings.Parallel < 1 || settings.Parallel > 16 {
		return s.DownloadSettings(), fmt.Errorf("parallel_chunks must be between 1 and 16")
	}
	if settings.GlobalSpeedLimit < 0 {
		return s.DownloadSettings(), fmt.Errorf("speed_limit cannot be negative")
	}
	s.parallel.Store(int32(settings.Parallel))
	s.limiter.SetRate(settings.GlobalSpeedLimit)
	s.limitMu.Lock()
	s.limit.Store(int32(settings.MaxConcurrent))
	close(s.limitCh)
	s.limitCh = make(chan struct{})
	s.limitMu.Unlock()
	s.wake()
	return s.DownloadSettings(), nil
}

func (s *Scheduler) limitChanged() <-chan struct{} {
	s.limitMu.Lock()
	defer s.limitMu.Unlock()
	return s.limitCh
}

func (s *Scheduler) Run(ctx context.Context) {
	var workers sync.WaitGroup
	workers.Add(1)
	go func() { defer workers.Done(); s.networkLoop(ctx) }()
	for i := 0; i < s.opts.MaxWorkers; i++ {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			s.worker(ctx, index)
		}(i)
	}
	<-ctx.Done()
	s.mu.Lock()
	for _, cancel := range s.active {
		cancel()
	}
	s.mu.Unlock()
	workers.Wait()
}

func (s *Scheduler) worker(ctx context.Context, index int) {
	for {
		if ctx.Err() != nil {
			return
		}
		if index >= int(s.limit.Load()) {
			// Above the current concurrency limit: sleep without polling SQLite.
			changed := s.limitChanged()
			if index >= int(s.limit.Load()) {
				select {
				case <-ctx.Done():
					return
				case <-changed:
				}
			}
			continue
		}
		s.mu.Lock()
		task, ok, err := s.store.ClaimNext(ctx)
		if err != nil {
			s.mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			s.wait(ctx)
			continue
		}
		if !ok {
			s.mu.Unlock()
			s.wait(ctx)
			continue
		}
		// Manual resume can queue an ID while its canceled execution is unwinding.
		// Do not create another execution until the old owner finishes all callbacks.
		if _, owned := s.active[task.ID]; owned {
			_, _ = s.store.RequeueRunning(ctx, task.ID)
			s.mu.Unlock()
			s.wait(ctx)
			continue
		}
		taskCtx, cancel := context.WithCancel(ctx)
		s.active[task.ID] = cancel
		s.mu.Unlock()
		// Another queued file may be waiting; let the next idle worker look now
		// instead of at its fallback timer.
		s.wake()
		source, resolveErr := s.resolver.Resolve(taskCtx, task)
		if resolveErr == nil {
			resolveErr = s.bindSource(taskCtx, task, source)
		}
		if resolveErr == nil {
			worker := downloader.NewWithOptions(s.store, downloader.Options{ChunkSize: s.opts.ChunkSize, SpeedLimit: s.opts.SpeedLimit, Parallel: int(s.parallel.Load()), Limiter: s.limiter, Stats: s.stats})
			resolveErr = worker.Run(taskCtx, task.ID, source)
		}
		s.finishAttempt(ctx, taskCtx, task, cancel, resolveErr)
	}
}

// Claim, user intent and result publication share mu. Keep active ownership until
// every terminal/retry/network transition is published; no ID-only ABA window.
func (s *Scheduler) finishAttempt(ctx, taskCtx context.Context, task queue.Task, cancel context.CancelFunc, resolveErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.wake()
	defer delete(s.active, task.ID)
	defer cancel()
	if taskCtx.Err() != nil {
		if ctx.Err() != nil {
			_, _ = s.store.RequeueRunning(context.Background(), task.ID)
		}
		return
	}
	if resolveErr == nil {
		return
	}
	current, err := s.store.Get(context.Background(), task.ID)
	if err != nil || current.Status != queue.StatusRunning {
		return
	}
	if errors.Is(resolveErr, queue.ErrSourceChanged) {
		_, _ = s.store.BlockRunning(context.Background(), task.ID)
		return
	}
	if queue.IsNetworkError(resolveErr) {
		downloaded := current.DownloadedBytes
		if info, e := os.Lstat(current.TempPath); e == nil && info.Mode().IsRegular() {
			downloaded = info.Size()
		}
		_ = s.store.WaitNetwork(context.Background(), task.ID, downloaded, time.Now().Add(networkDelay(0)))
		return
	}
	message := resolveErr.Error()
	if s.opts.RetryLimit > 0 {
		scheduled, retrying, retryErr := s.store.ScheduleRetry(context.Background(), task.ID, message, s.opts.RetryLimit)
		if retryErr == nil && retrying {
			delay := s.opts.RetryBaseDelay * time.Duration(1<<min(current.RetryCount, 6))
			go s.releaseRetry(ctx, scheduled, delay)
			return
		}
	}
	_, _ = s.store.FailRunning(context.Background(), task.ID, message)
}

func (s *Scheduler) releaseRetry(ctx context.Context, task queue.Task, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
		if released, err := s.store.ReleaseRetry(ctx, task); err == nil && released {
			s.wake()
		}
	}
}

func (s *Scheduler) wait(ctx context.Context) {
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-s.notify:
	case <-timer.C:
	}
}

func (s *Scheduler) wake() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *Scheduler) Pause(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.SetStatus(ctx, id, queue.StatusPaused, ""); err != nil {
		return err
	}
	if cancel := s.active[id]; cancel != nil {
		cancel()
	}
	for _, probe := range s.probes {
		if probe.taskID == id {
			probe.cancel()
		}
	}
	return nil
}

func (s *Scheduler) Resume(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.Resume(ctx, id); err != nil {
		return err
	}
	s.wake()
	return nil
}

func (s *Scheduler) Cancel(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.SetStatus(ctx, id, queue.StatusCanceled, ""); err != nil {
		return err
	}
	if cancel := s.active[id]; cancel != nil {
		cancel()
	}
	for _, probe := range s.probes {
		if probe.taskID == id {
			probe.cancel()
		}
	}
	return nil
}

func (s *Scheduler) Retry(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.Retry(ctx, id); err != nil {
		return err
	}
	s.wake()
	return nil
}

func (s *Scheduler) Notify() { s.wake() }

// resumeAfterRoute re-queues downloads that a successful application route
// change paused (marked connection_policy_changed) for the restarted accounts.
// Tasks the user paused manually carry no marker and stay paused.
func (s *Scheduler) resumeAfterRoute(ctx context.Context, accounts []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.store.ResumePolicyPaused(ctx, accounts); err != nil {
		return err
	}
	s.wake()
	return nil
}
