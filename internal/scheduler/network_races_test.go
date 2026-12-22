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

func TestNetworkProbeRequiresRealReadNotOnlyResolve(t *testing.T) {
	dir := t.TempDir()
	q, err := queue.Open(filepath.Join(dir, "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	f := newTCPFixture(t)
	f.metadataReachable.Store(true)
	continuityTasks(t, q, dir, 1, int64(len(f.data)))
	_, stop := runContinuity(q, f)
	defer stop()
	awaitTask(t, q, "0", queue.StatusNetworkWait)
	time.Sleep(1200 * time.Millisecond)
	v, _ := q.Get(context.Background(), "0")
	if v.Status != queue.StatusNetworkWait || v.RetryCount != 0 {
		t.Fatalf("metadata reachability released circuit: %+v", v)
	}
	if f.calls.Load() < 5 {
		t.Fatal("no actual half-open read attempted")
	}
	f.offline.Store(false)
	awaitTask(t, q, "0", queue.StatusCompleted)
}

type heldProbe struct{ entered, released chan struct{} }

func (h heldProbe) Resolve(context.Context, queue.Task) (downloader.Source, error) { return h, nil }
func (h heldProbe) Size() int64                                                    { return 1 }
func (h heldProbe) ReadAt(p []byte, _ int64) (int, error) {
	close(h.entered)
	<-h.released
	p[0] = 'x'
	return 1, nil
}
func TestNetworkStaleSuccessfulProbeCannotReviveUserIntent(t *testing.T) {
	for _, action := range []string{"pause", "cancel", "delete", "logout", "proxy", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			dir := t.TempDir()
			q, err := queue.Open(filepath.Join(dir, "q.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer q.Close()
			continuityTasks(t, q, dir, 1, 1)
			if _, ok, err := q.ClaimNext(ctx); err != nil || !ok {
				t.Fatal(err)
			}
			if err = q.WaitNetwork(ctx, "0", 0, time.Now().Add(-time.Second)); err != nil {
				t.Fatal(err)
			}
			cs, err := q.DueNetwork(ctx, time.Now())
			if err != nil || len(cs) != 1 {
				t.Fatal(err)
			}
			h := heldProbe{make(chan struct{}), make(chan struct{})}
			s := New(q, h, Options{})
			done := make(chan struct{})
			go func() { s.probeNetwork(ctx, cs[0]); close(done) }()
			<-h.entered
			want := queue.StatusPaused
			switch action {
			case "pause":
				err = s.Pause(ctx, "0")
			case "cancel":
				err = s.Cancel(ctx, "0")
				want = queue.StatusCanceled
			case "delete":
				err = s.Pause(ctx, "0")
				if err == nil {
					err = q.DeleteInactive(ctx, []string{"0"})
				}
			case "logout":
				err = s.suspendAccount(ctx, "account")
			case "proxy":
				err = s.suspendAccount(ctx, "")
			case "shutdown":
				cancel()
				want = queue.StatusNetworkWait
			}
			if err != nil {
				close(h.released)
				<-done
				t.Fatal(err)
			}
			close(h.released)
			<-done
			v, err := q.Get(context.Background(), "0")
			if action == "delete" {
				if err == nil {
					t.Fatal("deleted task revived")
				}
			} else if err != nil || v.Status != want {
				t.Fatalf("stale success revived: %+v %v", v, err)
			}
			if _, err = os.Stat(filepath.Join(dir, "0")); !os.IsNotExist(err) {
				t.Fatal("probe wrote a file")
			}
		})
	}
}
func TestNetworkDelayCappedJitter(t *testing.T) {
	for _, attempt := range []int{0, 1, 4, 6, 20, 100} {
		upper := time.Second * time.Duration(1<<min(attempt, 6))
		if upper > time.Minute {
			upper = time.Minute
		}
		seen := map[time.Duration]bool{}
		for i := 0; i < 40; i++ {
			d := networkDelay(attempt)
			if d < upper/2 || d > upper {
				t.Fatalf("unbounded delay attempt=%d delay=%s", attempt, d)
			}
			seen[d] = true
		}
		if len(seen) < 2 {
			t.Fatal("missing jitter")
		}
	}
}
