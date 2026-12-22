package scheduler

import (
	"context"
	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNetworkWorkerPauseResumeCannotOverlapOrCommitStaleFailure(t *testing.T) {
	dir := t.TempDir()
	q, e := queue.Open(filepath.Join(dir, "q.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	continuityTasks(t, q, dir, 1, 2)
	entered, release, second := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	var calls atomic.Int32
	r := probeResolverFunc(func(ctx context.Context, _ queue.Task) (downloader.Source, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
			return nil, &queue.NetworkError{Cause: context.DeadlineExceeded}
		}
		close(second)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	s := New(q, r, Options{MaxConcurrent: 2, RetryLimit: 3})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { unblock(); cancel(); <-done }()
	<-entered
	if e = s.Pause(ctx, "0"); e != nil {
		t.Fatal(e)
	}
	if e = s.Resume(ctx, "0"); e != nil {
		t.Fatal(e)
	}
	select {
	case <-second:
		t.Error("replacement worker started before previous execution relinquished ownership")
	case <-time.After(200 * time.Millisecond):
	}
	unblock()
	select {
	case <-second:
	case <-time.After(time.Second):
		t.Fatal("replacement never started")
	}
	time.Sleep(150 * time.Millisecond)
	v, _ := q.Get(ctx, "0")
	if v.Status != queue.StatusRunning || v.RetryCount != 0 {
		t.Fatalf("old execution overwrote replacement: %+v", v)
	}
	if e = s.Pause(ctx, "0"); e != nil {
		t.Fatal(e)
	}
}
