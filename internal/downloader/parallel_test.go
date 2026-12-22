package downloader

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/queue"
)

// slowSource records the maximum number of concurrent ReadAt calls and can
// fail one specific offset to model a dropped chunk in the middle of a file.
type slowSource struct {
	data     []byte
	delay    time.Duration
	failAt   int64
	inFlight atomic.Int32
	peak     atomic.Int32
	mu       sync.Mutex
	offsets  []int64
}

func (s *slowSource) Size() int64 { return int64(len(s.data)) }
func (s *slowSource) ReadAt(p []byte, off int64) (int, error) {
	current := s.inFlight.Add(1)
	defer s.inFlight.Add(-1)
	for {
		peak := s.peak.Load()
		if current <= peak || s.peak.CompareAndSwap(peak, current) {
			break
		}
	}
	s.mu.Lock()
	s.offsets = append(s.offsets, off)
	s.mu.Unlock()
	time.Sleep(s.delay)
	if s.failAt >= 0 && off == s.failAt {
		return 0, errors.New("synthetic chunk failure")
	}
	if off >= int64(len(s.data)) {
		return 0, io.EOF
	}
	n := copy(p, s.data[off:])
	if int(off)+n == len(s.data) {
		return n, io.EOF
	}
	return n, nil
}

func parallelTask(t *testing.T, id string, size int64) (*queue.Store, queue.Task) {
	t.Helper()
	dir := t.TempDir()
	store, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	target := filepath.Join(dir, id+".bin")
	task := queue.Task{ID: id, FileName: id, TargetPath: target, TempPath: target + ".part", ExpectedSize: size, Status: queue.StatusRunning}
	if err := store.Add(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	return store, task
}

func TestParallelTransferWritesInOrderAndRunsConcurrently(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), 64) // 1024 bytes
	store, task := parallelTask(t, "parallel", int64(len(payload)))
	source := &slowSource{data: payload, delay: 5 * time.Millisecond, failAt: -1}
	stats := NewStats()
	worker := NewWithOptions(store, Options{ChunkSize: 64, Parallel: 4, Stats: stats})
	if err := worker.Run(context.Background(), task.ID, source); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(task.TargetPath)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch err=%v len=%d", err, len(got))
	}
	if peak := source.peak.Load(); peak < 2 || peak > 4 {
		t.Fatalf("parallel reads peak=%d, want 2..4", peak)
	}
	if len(stats.Speeds()) != 0 {
		t.Fatal("finished task must leave the live speed registry")
	}
}

func TestParallelTransferResumesFromUnalignedOffset(t *testing.T) {
	payload := bytes.Repeat([]byte("resume-"), 100)
	store, task := parallelTask(t, "unaligned", int64(len(payload)))
	if err := os.WriteFile(task.TempPath, payload[:37], 0o600); err != nil {
		t.Fatal(err)
	}
	source := &slowSource{data: payload, failAt: -1}
	if err := NewWithOptions(store, Options{ChunkSize: 64, Parallel: 3}).Run(context.Background(), task.ID, source); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(task.TargetPath)
	if !bytes.Equal(got, payload) {
		t.Fatal("resumed payload mismatch")
	}
	source.mu.Lock()
	defer source.mu.Unlock()
	for _, off := range source.offsets {
		if off != 37 && off%64 != 0 {
			t.Fatalf("chunk request at %d is not realigned to the chunk grid", off)
		}
	}
}

func TestParallelTransferFailureLeavesGapFreePartFile(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), 640)
	store, task := parallelTask(t, "gap", int64(len(payload)))
	source := &slowSource{data: payload, failAt: 192, delay: time.Millisecond}
	err := NewWithOptions(store, Options{ChunkSize: 64, Parallel: 4}).Run(context.Background(), task.ID, source)
	if err == nil {
		t.Fatal("expected chunk failure")
	}
	info, statErr := os.Stat(task.TempPath)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if info.Size() != 192 {
		t.Fatalf(".part size=%d, want contiguous prefix 192", info.Size())
	}
	if _, err := os.Stat(task.TargetPath); !os.IsNotExist(err) {
		t.Fatal("target must not be published after a failed chunk")
	}
}

func TestRateLimiterSharedBudget(t *testing.T) {
	limiter := NewRateLimiter(1000)
	ctx := context.Background()
	started := time.Now()
	// The first second of budget is available immediately; the next 500 bytes
	// must wait roughly half a second.
	if err := limiter.WaitN(ctx, 1000); err != nil {
		t.Fatal(err)
	}
	if err := limiter.WaitN(ctx, 500); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed < 400*time.Millisecond {
		t.Fatalf("limiter did not throttle: %s", elapsed)
	}
	limiter.SetRate(0)
	started = time.Now()
	if err := limiter.WaitN(ctx, 1<<30); err != nil || time.Since(started) > 50*time.Millisecond {
		t.Fatal("zero rate must be unlimited")
	}
}

func TestStatsReportsSlidingSpeed(t *testing.T) {
	stats := NewStats()
	clock := time.Unix(1000, 0)
	stats.now = func() time.Time { return clock }
	stats.begin("a")
	for i := 0; i < 8; i++ {
		clock = clock.Add(500 * time.Millisecond)
		stats.add("a", 500)
	}
	speed := stats.Speeds()["a"]
	if speed < 900 || speed > 1100 {
		t.Fatalf("speed=%f, want about 1000 B/s", speed)
	}
	clock = clock.Add(10 * time.Second)
	if speed := stats.Speeds()["a"]; speed != 0 {
		t.Fatalf("stalled task speed=%f", speed)
	}
}
