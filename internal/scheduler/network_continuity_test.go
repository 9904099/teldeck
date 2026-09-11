package scheduler

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
)

// Only a loopback TCP server is used. No Telegram Session or external network.
// After the first chunk the peer resets TCP connections until restored.
type tcpFixture struct {
	addr              string
	data              []byte
	offline           atomic.Bool
	metadataReachable atomic.Bool
	calls             atomic.Int32
	once              sync.Once
}

func newTCPFixture(t *testing.T) *tcpFixture {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &tcpFixture{addr: l.Addr().String(), data: []byte("continuity-byte-compare")}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(time.Second))
				var off int64
				if binary.Read(c, binary.BigEndian, &off) != nil {
					return
				}
				f.calls.Add(1)
				if f.offline.Load() && !(off == -1 && f.metadataReachable.Load()) {
					_ = c.(*net.TCPConn).SetLinger(0)
					return
				}
				if off == -1 {
					_ = binary.Write(c, binary.BigEndian, int64(len(f.data)))
					return
				}
				if off >= 4 {
					f.once.Do(func() { f.offline.Store(true) })
					if f.offline.Load() {
						_ = c.(*net.TCPConn).SetLinger(0)
						return
					}
				}
				end := min(int(off)+4, len(f.data))
				_, _ = c.Write(f.data[off:end])
			}()
		}
	}()
	t.Cleanup(func() { l.Close(); <-done })
	return f
}
func (f *tcpFixture) request(ctx context.Context, off int64, p []byte) (int, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", f.addr)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Second))
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if err = binary.Write(c, binary.BigEndian, off); err != nil {
		return 0, err
	}
	return io.ReadFull(c, p)
}
func (f *tcpFixture) Resolve(ctx context.Context, _ queue.Task) (downloader.Source, error) {
	var b [8]byte
	if _, err := f.request(ctx, -1, b[:]); err != nil {
		return nil, err
	}
	return tcpSource{f, ctx, int64(binary.BigEndian.Uint64(b[:]))}, nil
}

type tcpSource struct {
	f    *tcpFixture
	ctx  context.Context
	size int64
}

func (s tcpSource) Size() int64 { return s.size }
func (s tcpSource) ReadAt(p []byte, off int64) (int, error) {
	return s.f.request(s.ctx, off, p[:min(len(p), 4, int(s.size-off))])
}
func awaitTask(t *testing.T, q *queue.Store, id string, status queue.Status) queue.Task {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		v, e := q.Get(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
		if v.Status == status {
			return v
		}
		if v.Status == queue.StatusFailed && status != queue.StatusFailed {
			t.Fatalf("unexpected failed: %+v", v)
		}
		time.Sleep(5 * time.Millisecond)
	}
	v, _ := q.Get(context.Background(), id)
	t.Fatalf("wanted %s, got %+v", status, v)
	return queue.Task{}
}
func continuityTasks(t *testing.T, q *queue.Store, dir string, n int, size int64) {
	t.Helper()
	for i := 0; i < n; i++ {
		id := fmt.Sprint(i)
		if err := q.Add(context.Background(), queue.Task{ID: id, AccountID: "account", FileName: id, TargetPath: filepath.Join(dir, id), TempPath: filepath.Join(dir, id+".part"), ExpectedSize: size, Status: queue.StatusQueued}); err != nil {
			t.Fatal(err)
		}
	}
}
func runContinuity(q *queue.Store, r Resolver) (*Scheduler, func()) {
	s := New(q, r, Options{ChunkSize: 4, RetryLimit: 3, RetryBaseDelay: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	return s, func() { cancel(); <-done }
}

type lifecycleResolver struct {
	*tcpFixture
	invalidate func(context.Context, string) error
}

func (r *lifecycleResolver) SetDownloadInvalidator(fn func(context.Context, string) error) {
	r.invalidate = fn
}
func TestNetworkContinuityLifecycleInvalidatesWaiting(t *testing.T) {
	for _, account := range []string{"account", ""} {
		t.Run("scope="+account, func(t *testing.T) {
			dir := t.TempDir()
			q, err := queue.Open(filepath.Join(dir, "q.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer q.Close()
			f := newTCPFixture(t)
			r := &lifecycleResolver{tcpFixture: f}
			continuityTasks(t, q, dir, 2, int64(len(f.data)))
			_, stop := runContinuity(q, r)
			defer stop()
			awaitTask(t, q, "0", queue.StatusNetworkWait)
			if r.invalidate == nil {
				t.Fatal("scheduler not subscribed to lifecycle")
			}
			if err = r.invalidate(context.Background(), account); err != nil {
				t.Fatal(err)
			}
			f.offline.Store(false)
			time.Sleep(1200 * time.Millisecond)
			for _, id := range []string{"0", "1"} {
				v, _ := q.Get(context.Background(), id)
				if v.Status != queue.StatusPaused {
					t.Fatalf("lifecycle revived: %+v", v)
				}
			}
		})
	}
}

type fixedErrorResolver struct{ err error }

func (r fixedErrorResolver) Resolve(context.Context, queue.Task) (downloader.Source, error) {
	return nil, r.err
}
func TestNetworkContinuitySourceChangeNeverRetries(t *testing.T) {
	dir := t.TempDir()
	q, err := queue.Open(filepath.Join(dir, "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	continuityTasks(t, q, dir, 1, 2)
	_, stop := runContinuity(q, fixedErrorResolver{queue.ErrSourceChanged})
	defer stop()
	v := awaitTask(t, q, "0", queue.StatusBlockedSourceChanged)
	if v.RetryCount != 0 {
		t.Fatalf("source conflict retried: %+v", v)
	}
}

func TestNetworkContinuityTCPResetDoesNotExhaustBudget(t *testing.T) {
	dir := t.TempDir()
	q, err := queue.Open(filepath.Join(dir, "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	f := newTCPFixture(t)
	continuityTasks(t, q, dir, 6, int64(len(f.data)))
	_, stop := runContinuity(q, f)
	defer stop()
	v := awaitTask(t, q, "0", queue.Status("network_wait"))
	if v.RetryCount != 0 {
		t.Fatalf("network consumed retry budget: %d", v.RetryCount)
	}
	time.Sleep(2200 * time.Millisecond) // far beyond old 1+2+4 ms budget
	tasks, _ := q.List(context.Background())
	for _, v := range tasks {
		if v.Status != queue.Status("network_wait") || v.RetryCount != 0 {
			t.Fatalf("batch churned: %+v", v)
		}
	}
	if n := f.calls.Load(); n > 10 {
		t.Fatalf("unbounded claiming/probing: %d", n)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "0.part")); err != nil || !bytes.Equal(b, f.data[:4]) {
		t.Fatalf("partial lost: %q %v", b, err)
	}
	f.offline.Store(false)
	for i := 0; i < 6; i++ {
		id := fmt.Sprint(i)
		awaitTask(t, q, id, queue.StatusCompleted)
		b, err := os.ReadFile(filepath.Join(dir, id))
		if err != nil || !bytes.Equal(b, f.data) {
			t.Fatalf("resumed bytes mismatch %q %v", b, err)
		}
	}
}
func TestNetworkContinuityRestartPreservesManualStates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "queue.db")
	q, err := queue.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	f := newTCPFixture(t)
	continuityTasks(t, q, dir, 3, int64(len(f.data)))
	s, stop := runContinuity(q, f)
	awaitTask(t, q, "0", queue.Status("network_wait"))
	if err = s.Pause(context.Background(), "1"); err != nil {
		t.Fatal(err)
	}
	if err = s.Cancel(context.Background(), "2"); err != nil {
		t.Fatal(err)
	}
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
	v, _ := q.Get(context.Background(), "0")
	if v.Status != queue.Status("network_wait") {
		t.Fatalf("restart discarded wait: %+v", v)
	}
	f.offline.Store(false)
	_, stop = runContinuity(q, f)
	defer stop()
	awaitTask(t, q, "0", queue.StatusCompleted)
	for id, want := range map[string]queue.Status{"1": queue.StatusPaused, "2": queue.StatusCanceled} {
		v, _ := q.Get(context.Background(), id)
		if v.Status != want {
			t.Fatalf("revived: %+v", v)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "0"))
	if err != nil || !bytes.Equal(b, f.data) {
		t.Fatalf("restart bytes mismatch: %q %v", b, err)
	}
}
