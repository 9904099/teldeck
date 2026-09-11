package scheduler

import (
	"context"
	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type identifiedSource struct {
	id     string
	broken bool
}

func (s identifiedSource) Identity() string { return s.id }
func (s identifiedSource) Size() int64      { return 2 }
func (s identifiedSource) ReadAt(p []byte, off int64) (int, error) {
	if off == 0 {
		p[0] = 'a'
		return 1, nil
	}
	if s.broken {
		return 0, &queue.NetworkError{Cause: context.DeadlineExceeded}
	}
	p[0] = 'z'
	return 1, nil
}

type identifiedResolver struct{ source identifiedSource }

func (r identifiedResolver) Resolve(context.Context, queue.Task) (downloader.Source, error) {
	return r.source, nil
}
func TestNetworkRestartRejectsSameSizeDifferentSourceIdentity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "q.db")
	q, err := queue.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	continuityTasks(t, q, dir, 1, 2)
	_, stop := runContinuity(q, identifiedResolver{identifiedSource{"original-file", true}})
	awaitTask(t, q, "0", queue.StatusNetworkWait)
	stop()
	q.Close()
	q, err = queue.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if err = q.RecoverInterrupted(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, stop = runContinuity(q, identifiedResolver{identifiedSource{"replacement-same-size", false}})
	defer stop()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		v, _ := q.Get(context.Background(), "0")
		if v.Status == queue.StatusBlockedSourceChanged {
			b, err := os.ReadFile(filepath.Join(dir, "0.part"))
			if err != nil || string(b) != "a" {
				t.Fatalf("partial modified %q %v", b, err)
			}
			return
		}
		if v.Status == queue.StatusCompleted {
			t.Fatal("mixed same-size source was appended and completed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("source identity was not rejected")
}
