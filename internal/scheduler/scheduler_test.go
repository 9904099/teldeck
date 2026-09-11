package scheduler

import (
	"context"
	"io"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
)

type blockingResolver struct {
	active, max atomic.Int32
	release     chan struct{}
}
type blockingSource struct {
	r    *blockingResolver
	read bool
}

func (b *blockingResolver) Resolve(context.Context, queue.Task) (downloader.Source, error) {
	return &blockingSource{r: b}, nil
}
func (s *blockingSource) Size() int64 { return 1 }
func (s *blockingSource) ReadAt(p []byte, off int64) (int, error) {
	if off > 0 {
		return 0, io.EOF
	}
	if !s.read {
		s.read = true
		n := s.r.active.Add(1)
		for {
			m := s.r.max.Load()
			if n <= m || s.r.max.CompareAndSwap(m, n) {
				break
			}
		}
		<-s.r.release
		s.r.active.Add(-1)
	}
	p[0] = 'x'
	return 1, io.EOF
}

func TestSchedulerNeverExceedsConfiguredFileConcurrency(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := queue.Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := &blockingResolver{release: make(chan struct{})}
	for _, id := range []string{"a", "b", "c"} {
		dir := t.TempDir()
		if err := s.Add(ctx, queue.Task{ID: id, FileName: id, TargetPath: filepath.Join(dir, id), TempPath: filepath.Join(dir, id+".part"), ExpectedSize: 1, Status: queue.StatusQueued}); err != nil {
			t.Fatal(err)
		}
	}
	sch := New(s, r, Options{MaxConcurrent: 2, ChunkSize: 1})
	go sch.Run(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for r.active.Load() != 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := r.active.Load(); got != 2 {
		t.Fatalf("active=%d", got)
	}
	if got := r.max.Load(); got != 2 {
		t.Fatalf("max=%d", got)
	}
	close(r.release)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tasks, _ := s.List(ctx)
		done := 0
		for _, x := range tasks {
			if x.Status == queue.StatusCompleted {
				done++
			}
		}
		if done == 3 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("tasks did not complete")
}

type slowResolver struct{ release chan struct{} }
type slowSource struct{ release chan struct{} }

func (r slowResolver) Resolve(context.Context, queue.Task) (downloader.Source, error) {
	return slowSource{r.release}, nil
}
func (s slowSource) Size() int64 { return 1 }
func (s slowSource) ReadAt(p []byte, off int64) (int, error) {
	<-s.release
	p[0] = 'x'
	return 1, io.EOF
}
func TestPauseThenResumePreservesTaskAndCompletes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := queue.Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	release := make(chan struct{})
	dir := t.TempDir()
	task := queue.Task{ID: "p", FileName: "p", TargetPath: filepath.Join(dir, "p"), TempPath: filepath.Join(dir, "p.part"), ExpectedSize: 1, Status: queue.StatusQueued}
	if err := s.Add(ctx, task); err != nil {
		t.Fatal(err)
	}
	sch := New(s, slowResolver{release}, Options{MaxConcurrent: 1, ChunkSize: 1, RetryLimit: 2, RetryBaseDelay: time.Millisecond})
	go sch.Run(ctx)
	deadline := time.Now().Add(time.Second)
	for {
		got, _ := s.Get(ctx, "p")
		if got.Status == queue.StatusRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not running")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := sch.Pause(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, "p")
	if got.Status != queue.StatusPaused {
		t.Fatalf("status=%s", got.Status)
	}
	close(release)
	time.Sleep(30 * time.Millisecond)
	got, _ = s.Get(ctx, "p")
	if got.Status != queue.StatusPaused {
		t.Fatalf("worker overwrote pause: %s", got.Status)
	}
	if err := sch.Resume(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(time.Second)
	for {
		got, _ = s.Get(ctx, "p")
		if got.Status == queue.StatusCompleted {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("not complete: %+v", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type retryResolver struct{ attempts atomic.Int32 }

func (r *retryResolver) Resolve(context.Context, queue.Task) (downloader.Source, error) {
	if r.attempts.Add(1) == 1 {
		return nil, io.ErrUnexpectedEOF
	}
	return memoryOneByte{}, nil
}

type memoryOneByte struct{}

func (memoryOneByte) Size() int64 { return 1 }
func (memoryOneByte) ReadAt(p []byte, _ int64) (int, error) {
	p[0] = 'x'
	return 1, io.EOF
}

func TestSchedulerAutomaticallyRetriesTransientFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := queue.Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	if err := s.Add(ctx, queue.Task{ID: "retry", FileName: "retry", TargetPath: filepath.Join(dir, "retry"), TempPath: filepath.Join(dir, "retry.part"), ExpectedSize: 1, Status: queue.StatusQueued}); err != nil {
		t.Fatal(err)
	}
	r := &retryResolver{}
	sch := New(s, r, Options{MaxConcurrent: 1, ChunkSize: 1, RetryLimit: 2, RetryBaseDelay: 5 * time.Millisecond})
	go sch.Run(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := s.Get(ctx, "retry")
		if got.Status == queue.StatusCompleted {
			if got.RetryCount != 1 {
				t.Fatalf("retry_count=%d", got.RetryCount)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	got, _ := s.Get(ctx, "retry")
	t.Fatalf("not completed: %+v", got)
}

type cancelResolver struct{}
type cancelSource struct{ ctx context.Context }

func (cancelResolver) Resolve(ctx context.Context, _ queue.Task) (downloader.Source, error) {
	return cancelSource{ctx}, nil
}
func (cancelSource) Size() int64 { return 1 }
func (s cancelSource) ReadAt([]byte, int64) (int, error) {
	<-s.ctx.Done()
	return 0, s.ctx.Err()
}

func TestSchedulerShutdownReturnsRunningTaskToQueue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s, err := queue.Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	if err := s.Add(ctx, queue.Task{ID: "shutdown", FileName: "shutdown", TargetPath: filepath.Join(dir, "shutdown"), TempPath: filepath.Join(dir, "shutdown.part"), ExpectedSize: 1, Status: queue.StatusQueued}); err != nil {
		t.Fatal(err)
	}
	sch := New(s, cancelResolver{}, Options{MaxConcurrent: 1, ChunkSize: 1, RetryLimit: 2, RetryBaseDelay: time.Millisecond})
	done := make(chan struct{})
	go func() { sch.Run(ctx); close(done) }()
	deadline := time.Now().Add(time.Second)
	for {
		got, _ := s.Get(context.Background(), "shutdown")
		if got.Status == queue.StatusRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not running")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop")
	}
	got, _ := s.Get(context.Background(), "shutdown")
	if got.Status != queue.StatusQueued || got.RetryCount != 0 {
		t.Fatalf("status=%s retry_count=%d", got.Status, got.RetryCount)
	}
}
