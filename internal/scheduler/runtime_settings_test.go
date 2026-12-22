package scheduler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/queue"
)

func TestRuntimeConcurrencyCanBeRaisedAndLowered(t *testing.T) {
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
	sch := New(s, r, Options{MaxConcurrent: 1, MaxWorkers: 4, ChunkSize: 1})
	go sch.Run(ctx)
	waitActive := func(want int32) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for r.active.Load() != want && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if got := r.active.Load(); got != want {
			t.Fatalf("active=%d want=%d", got, want)
		}
	}
	waitActive(1)
	time.Sleep(300 * time.Millisecond)
	if got := r.max.Load(); got != 1 {
		t.Fatalf("limit 1 exceeded: %d", got)
	}
	if _, err := sch.ApplyDownloadSettings(Settings{MaxConcurrent: 5, Parallel: 4}); err == nil {
		t.Fatal("limit above MaxWorkers accepted")
	}
	applied, err := sch.ApplyDownloadSettings(Settings{MaxConcurrent: 3, Parallel: 4, GlobalSpeedLimit: 1 << 20})
	if err != nil || applied.MaxConcurrent != 3 || applied.Parallel != 4 || applied.GlobalSpeedLimit != 1<<20 {
		t.Fatalf("applied=%+v err=%v", applied, err)
	}
	waitActive(3)
	close(r.release)
}

func TestResumeAfterRouteOnlyRequeuesPolicyPausedTasks(t *testing.T) {
	ctx := context.Background()
	s, err := queue.Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	add := func(id, account string, status queue.Status) {
		if err := s.Add(ctx, queue.Task{ID: id, AccountID: account, FileName: id, TargetPath: filepath.Join(dir, id), TempPath: filepath.Join(dir, id+".part"), ExpectedSize: 1, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	add("policy", "acc", queue.StatusQueued)
	add("other-account", "other", queue.StatusQueued)
	add("manual", "acc", queue.StatusPaused)
	if err := s.SuspendNetworkAccount(ctx, ""); err != nil {
		t.Fatal(err)
	}
	sch := New(s, &blockingResolver{release: make(chan struct{})}, Options{})
	if err := sch.resumeAfterRoute(ctx, []string{"acc"}); err != nil {
		t.Fatal(err)
	}
	want := map[string]queue.Status{"policy": queue.StatusQueued, "other-account": queue.StatusPaused, "manual": queue.StatusPaused}
	for id, status := range want {
		got, err := s.Get(ctx, id)
		if err != nil || got.Status != status {
			t.Fatalf("%s status=%s err=%v want %s", id, got.Status, err, status)
		}
	}
}

func TestPrioritizeMovesWaitingTasksToFront(t *testing.T) {
	ctx := context.Background()
	s, err := queue.Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	for _, id := range []string{"first", "second", "third"} {
		if err := s.Add(ctx, queue.Task{ID: id, FileName: id, TargetPath: filepath.Join(dir, id), TempPath: filepath.Join(dir, id+".part"), ExpectedSize: 1, Status: queue.StatusQueued}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.Prioritize(ctx, []string{"third", "second"}); err != nil || n != 2 {
		t.Fatalf("prioritized=%d err=%v", n, err)
	}
	for _, want := range []string{"third", "second", "first"} {
		task, ok, err := s.ClaimNext(ctx)
		if err != nil || !ok || task.ID != want {
			t.Fatalf("claimed=%s ok=%v err=%v want %s", task.ID, ok, err, want)
		}
	}
	counts, err := s.StatusCounts(ctx)
	if err != nil || counts[queue.StatusRunning] != 3 {
		t.Fatalf("counts=%v err=%v", counts, err)
	}
}
