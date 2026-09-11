package scheduler

import (
	"context"
	"errors"
	"os"
	"sync"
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
}

type Scheduler struct {
	store    *queue.Store
	resolver Resolver
	opts     Options
	notify   chan struct{}
	mu       sync.Mutex
	active   map[string]context.CancelFunc
	probes   map[string]networkProbe
}

func New(store *queue.Store, resolver Resolver, opts Options) *Scheduler {
	if opts.MaxConcurrent < 1 {
		opts.MaxConcurrent = 1
	}
	if opts.ChunkSize < 1 {
		opts.ChunkSize = 512 * 1024
	}
	if opts.RetryBaseDelay <= 0 {
		opts.RetryBaseDelay = time.Second
	}
	s := &Scheduler{store: store, resolver: resolver, opts: opts, notify: make(chan struct{}, 1), active: map[string]context.CancelFunc{}, probes: map[string]networkProbe{}}
	if lifecycle, ok := resolver.(interface {
		SetDownloadInvalidator(func(context.Context, string) error)
	}); ok {
		lifecycle.SetDownloadInvalidator(s.suspendAccount)
	}
	return s
}

func (s *Scheduler) Run(ctx context.Context) {
	var workers sync.WaitGroup
	workers.Add(1)
	go func() { defer workers.Done(); s.networkLoop(ctx) }()
	for i := 0; i < s.opts.MaxConcurrent; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			s.worker(ctx)
		}()
	}
	<-ctx.Done()
	s.mu.Lock()
	for _, cancel := range s.active {
		cancel()
	}
	s.mu.Unlock()
	workers.Wait()
}

func (s *Scheduler) worker(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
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
		source, resolveErr := s.resolver.Resolve(taskCtx, task)
		if resolveErr == nil {
			resolveErr = s.bindSource(taskCtx, task, source)
		}
		if resolveErr == nil {
			resolveErr = downloader.NewWithRate(s.store, s.opts.ChunkSize, s.opts.SpeedLimit).Run(taskCtx, task.ID, source)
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
	timer := time.NewTimer(100 * time.Millisecond)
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
