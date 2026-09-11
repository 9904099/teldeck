package scheduler

import (
	"context"
	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
	"path/filepath"
	"testing"
	"time"
)

type probeResolverFunc func(context.Context, queue.Task) (downloader.Source, error)

func (f probeResolverFunc) Resolve(c context.Context, t queue.Task) (downloader.Source, error) {
	return f(c, t)
}
func probeQueue(t *testing.T, ids []string, size int64) *queue.Store {
	t.Helper()
	q, e := queue.Open(filepath.Join(t.TempDir(), "q.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { q.Close() })
	for _, id := range ids {
		if e = q.Add(context.Background(), queue.Task{ID: id, AccountID: id, Status: queue.StatusRunning, ExpectedSize: size}); e != nil {
			t.Fatal(e)
		}
		if e = q.WaitNetwork(context.Background(), id, 0, time.Now().Add(-time.Second)); e != nil {
			t.Fatal(e)
		}
	}
	return q
}
func TestNetworkProbeCannotDeleteReplacementWorkerCancel(t *testing.T) {
	q := probeQueue(t, []string{"a"}, 2)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s := New(q, probeResolverFunc(func(context.Context, queue.Task) (downloader.Source, error) {
		close(entered)
		<-release
		return identifiedSource{"file", false}, nil
	}), Options{})
	cs, _ := q.DueNetwork(context.Background(), time.Now())
	go func() { s.probeNetwork(context.Background(), cs[0]); close(done) }()
	<-entered
	if e := s.Pause(context.Background(), "a"); e != nil {
		t.Fatal(e)
	}
	if e := s.Resume(context.Background(), "a"); e != nil {
		t.Fatal(e)
	}
	workerCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.mu.Lock()
	s.active["a"] = cancel
	s.mu.Unlock()
	close(release)
	<-done
	if e := s.Pause(context.Background(), "a"); e != nil {
		t.Fatal(e)
	}
	if workerCtx.Err() == nil {
		t.Fatal("stale probe deleted replacement worker cancellation handle")
	}
}
func TestNetworkProbeSlowAccountDoesNotStarveHealthyAccount(t *testing.T) {
	q := probeQueue(t, []string{"a", "b"}, 2)
	s := New(q, probeResolverFunc(func(ctx context.Context, task queue.Task) (downloader.Source, error) {
		if task.AccountID == "a" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return identifiedSource{"file", false}, nil
	}), Options{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.networkLoop(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		v, _ := q.Get(ctx, "b")
		if v.Status == queue.StatusQueued {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("healthy account recovery blocked behind slow account probe")
}
func TestNetworkProbePrefersReadableCandidateOverEmpty(t *testing.T) {
	q := probeQueue(t, []string{"a"}, 0)
	if e := q.Add(context.Background(), queue.Task{ID: "nonempty", AccountID: "a", Status: queue.StatusQueued, ExpectedSize: 2}); e != nil {
		t.Fatal(e)
	}
	cs, e := q.DueNetwork(context.Background(), time.Now())
	if e != nil || len(cs) != 1 || cs[0].Task.ID != "nonempty" {
		t.Fatalf("empty candidate starves readable candidate: %+v %v", cs, e)
	}
}

type emptyProbeSource struct{}

func (emptyProbeSource) Size() int64 { return 0 }
func (emptyProbeSource) ReadAt([]byte, int64) (int, error) {
	panic("empty metadata is not a transport probe")
}
func TestNetworkProbeEmptySourceCannotReleaseAccount(t *testing.T) {
	q := probeQueue(t, []string{"a"}, 0)
	s := New(q, probeResolverFunc(func(context.Context, queue.Task) (downloader.Source, error) { return emptyProbeSource{}, nil }), Options{})
	cs, _ := q.DueNetwork(context.Background(), time.Now())
	s.probeNetwork(context.Background(), cs[0])
	v, _ := q.Get(context.Background(), "a")
	if v.Status != queue.StatusNetworkWait {
		t.Fatalf("empty source released circuit: %s", v.Status)
	}
}
