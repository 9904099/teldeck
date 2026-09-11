package scheduler

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
)

// The timer must never act like a user's Resume operation.
func TestRecoveryRetryTimerDoesNotReviveManualState(t *testing.T) {
	for _, status := range []queue.Status{queue.StatusPaused, queue.StatusCanceled} {
		t.Run(string(status), func(t *testing.T) {
			dir := t.TempDir()
			store, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			task := queue.Task{ID: "timer", FileName: "file", TargetPath: filepath.Join(dir, "file"), TempPath: filepath.Join(dir, "file.part"), ExpectedSize: 1, Status: queue.StatusRetryWait, RetryCount: 1}
			if err = store.Add(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			sch := New(store, nil, Options{RetryLimit: 2})
			task, err = store.Get(context.Background(), task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if status == queue.StatusPaused {
				err = sch.Pause(context.Background(), task.ID)
			} else {
				err = sch.Cancel(context.Background(), task.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			sch.releaseRetry(context.Background(), task, time.Millisecond)
			got, err := store.Get(context.Background(), task.ID)
			if err != nil || got.Status != status || got.RetryCount != 1 {
				t.Fatalf("manual state overwritten: %+v err=%v", got, err)
			}
		})
	}
}

func TestRecoveryRunningCancelDoesNotRetry(t *testing.T) {
	dir := t.TempDir()
	store, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	task := queue.Task{ID: "cancel", FileName: "file", TargetPath: filepath.Join(dir, "file"), TempPath: filepath.Join(dir, "file.part"), ExpectedSize: 1, Status: queue.StatusQueued}
	if err = store.Add(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	sch := New(store, cancelResolver{}, Options{RetryLimit: 2, RetryBaseDelay: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { sch.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(time.Second)
	for {
		sch.mu.Lock()
		active := sch.active[task.ID] != nil
		sch.mu.Unlock()
		if active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not active")
		}
		time.Sleep(time.Millisecond)
	}
	if err = sch.Cancel(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	for {
		sch.mu.Lock()
		active := sch.active[task.ID] != nil
		sch.mu.Unlock()
		if !active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("still active")
		}
		time.Sleep(time.Millisecond)
	}
	got, err := store.Get(context.Background(), task.ID)
	if err != nil || got.Status != queue.StatusCanceled || got.RetryCount != 0 {
		t.Fatalf("cancellation retried: %+v err=%v", got, err)
	}
}

type connectionFailureResolver struct {
	attempts  atomic.Int32
	stage     string
	permanent bool
}

func (r *connectionFailureResolver) Resolve(ctx context.Context, _ queue.Task) (downloader.Source, error) {
	attempt := r.attempts.Add(1)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if r.stage == "resolve" && (attempt == 1 || r.permanent) {
		return nil, fmt.Errorf("engine forcibly closed: %w", context.Canceled)
	}
	return &connectionFailureSource{fail: r.stage == "read" && (attempt == 1 || r.permanent)}, nil
}

type connectionFailureSource struct{ fail bool }

func (*connectionFailureSource) Size() int64 { return 2 }
func (s *connectionFailureSource) ReadAt(p []byte, off int64) (int, error) {
	if off == 0 {
		p[0] = 'a'
		return 1, nil
	}
	if s.fail {
		return 0, fmt.Errorf("invoke pool: engine forcibly closed: %w", context.Canceled)
	}
	p[0] = 'b'
	return 1, io.EOF
}
func TestRecoveryRetriesInternalCancellation(t *testing.T) {
	for _, stage := range []string{"resolve", "read"} {
		for _, permanent := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/permanent=%t", stage, permanent), func(t *testing.T) {
				dir := t.TempDir()
				store, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
				task := queue.Task{ID: "recovery", FileName: "file", TargetPath: filepath.Join(dir, "file"), TempPath: filepath.Join(dir, "file.part"), ExpectedSize: 2, Status: queue.StatusQueued}
				if err = store.Add(context.Background(), task); err != nil {
					t.Fatal(err)
				}
				r := &connectionFailureResolver{stage: stage, permanent: permanent}
				sch := New(store, r, Options{ChunkSize: 1, RetryLimit: 2, RetryBaseDelay: time.Millisecond})
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{})
				go func() { sch.Run(ctx); close(done) }()
				defer func() { cancel(); <-done }()
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					got, err := store.Get(context.Background(), task.ID)
					if err != nil {
						t.Fatal(err)
					}
					if got.Status == queue.StatusFailed || got.Status == queue.StatusCompleted {
						want := queue.StatusCompleted
						count := 1
						attempts := int32(2)
						if permanent {
							want = queue.StatusFailed
							count = 2
							attempts = 3
						}
						if got.Status != want || got.RetryCount != count || r.attempts.Load() != attempts {
							t.Fatalf("status=%s retry_count=%d attempts=%d", got.Status, got.RetryCount, r.attempts.Load())
						}
						if !permanent {
							b, err := os.ReadFile(task.TargetPath)
							if err != nil || string(b) != "ab" {
								t.Fatalf("resumed content=%q err=%v", b, err)
							}
						}
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
				t.Fatal("recovery did not terminate")
			})
		}
	}
}
