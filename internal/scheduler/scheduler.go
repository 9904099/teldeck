package scheduler

import (
	"context"
	"errors"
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
	return &Scheduler{store: store, resolver: resolver, opts: opts, notify: make(chan struct{}, 1), active: map[string]context.CancelFunc{}}
}

func (s *Scheduler) Run(ctx context.Context) {
	var workers sync.WaitGroup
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
		task, ok, err := s.store.ClaimNext(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.wait(ctx)
			continue
		}
		if !ok {
			s.wait(ctx)
			continue
		}
		taskCtx, cancel := context.WithCancel(ctx)
		s.mu.Lock()
		s.active[task.ID] = cancel
		s.mu.Unlock()
		source, resolveErr := s.resolver.Resolve(taskCtx, task)
		if resolveErr == nil {
			resolveErr = downloader.NewWithRate(s.store, s.opts.ChunkSize, s.opts.SpeedLimit).Run(taskCtx, task.ID, source)
		}
		cancel()
		s.mu.Lock()
		delete(s.active, task.ID)
		s.mu.Unlock()
		if resolveErr != nil {
			current, getErr := s.store.Get(context.Background(), task.ID)
			if getErr == nil && current.Status == queue.StatusRunning {
				if errors.Is(resolveErr, context.Canceled) && ctx.Err() != nil {
					_, _ = s.store.RequeueRunning(context.Background(), task.ID)
					continue
				}
				message := resolveErr.Error()
				if !errors.Is(resolveErr, context.Canceled) && s.opts.RetryLimit > 0 {
					retrying, retryErr := s.store.ScheduleRetry(context.Background(), task.ID, message, s.opts.RetryLimit)
					if retryErr == nil && retrying {
						delay := s.opts.RetryBaseDelay * time.Duration(1<<min(current.RetryCount, 6))
						go s.releaseRetry(ctx, task.ID, delay)
						continue
					}
				}
				_ = s.store.SetStatus(context.Background(), task.ID, queue.StatusFailed, message)
			}
		}
	}
}

func (s *Scheduler) releaseRetry(ctx context.Context, id string, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
		if err := s.store.Resume(context.Background(), id); err == nil {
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
	if err := s.store.SetStatus(ctx, id, queue.StatusPaused, ""); err != nil {
		return err
	}
	s.mu.Lock()
	cancel := s.active[id]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (s *Scheduler) Resume(ctx context.Context, id string) error {
	if err := s.store.Resume(ctx, id); err != nil {
		return err
	}
	s.wake()
	return nil
}

func (s *Scheduler) Cancel(ctx context.Context, id string) error {
	if err := s.store.SetStatus(ctx, id, queue.StatusCanceled, ""); err != nil {
		return err
	}
	s.mu.Lock()
	cancel := s.active[id]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (s *Scheduler) Retry(ctx context.Context, id string) error {
	if err := s.store.Retry(ctx, id); err != nil {
		return err
	}
	s.wake()
	return nil
}

func (s *Scheduler) Notify() { s.wake() }
