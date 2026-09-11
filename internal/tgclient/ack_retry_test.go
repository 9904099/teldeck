package tgclient

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/scheduler"
	faster "github.com/go-faster/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/rpc"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestDownloadACKRetryClassification(t *testing.T) {
	ack := faster.Wrap(faster.Wrap(&rpc.RetryLimitReachedErr{Retries: 5}, "retryUntilAck"), "rpcDoRequest")
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"typed wrapped ACK exhaustion", ack, true},
		{"closed engine", faster.Wrap(rpc.ErrEngineClosed, "rpcDoRequest"), true},
		{"unknown identical text", errors.New(ack.Error()), false},
		{"unknown retry", errors.New("retry limit reached"), false},
		{"permanent RPC", faster.Wrap(&tgerr.Error{Code: 403, Type: "CHAT_ADMIN_REQUIRED"}, "retryUntilAck"), false},
		{"RPC rejection wins", errors.Join(ack, &tgerr.Error{Code: 401, Type: "AUTH_KEY_UNREGISTERED"}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyDownloadError(context.Background(), nil, tc.err)
			if queue.IsNetworkError(got) != tc.want {
				t.Fatalf("network=%v want=%v error=%v", queue.IsNetworkError(got), tc.want, got)
			}
			if tc.want && !errors.Is(got, tc.err) {
				t.Fatal("lost underlying cause")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, cause := range []error{ack, rpc.ErrEngineClosed} {
		if got := classifyDownloadError(ctx, nil, cause); !errors.Is(got, context.Canceled) || queue.IsNetworkError(got) {
			t.Fatalf("caller lost priority: %v", got)
		}
		r := &runner{}
		r.suppressed.Store(true)
		if got := classifyDownloadError(context.Background(), r, cause); queue.IsNetworkError(got) || got.Error() != "connection_policy_changed" {
			t.Fatalf("suppression lost priority: %v", got)
		}
		r.suppressed.Store(false)
		r.terminalFailure.Store(1)
		if got := classifyDownloadError(context.Background(), r, cause); queue.IsNetworkError(got) || got.Error() != "connection_policy_changed" {
			t.Fatalf("terminal failure lost priority: %v", got)
		}
	}
}

func TestRealGotdClosedEngineDownloadClassification(t *testing.T) {
	f := newACKEngineFixture(t)
	f.engine.Close()
	source, err := f.Resolve(context.Background(), queue.Task{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = source.ReadAt(make([]byte, 1024), 0)
	if !errors.Is(err, rpc.ErrEngineClosed) || !queue.IsNetworkError(err) {
		t.Fatalf("closed real engine not recoverable: %v", err)
	}
	if f.sends.Load() != 0 {
		t.Fatal("closed engine unexpectedly sent a request")
	}
}

// The only substituted boundary is rpc.Send: it accepts requests but
// withholds ACK/result, exercising gotd's real timers, retries and Wrap chain.
// No Telegram credentials, Session or external network are used.
type ackEngineFixture struct {
	engine   *rpc.Engine
	restored atomic.Bool
	failed   atomic.Int32
	sends    atomic.Int32
	ids      atomic.Int64
	data     []byte
}

func newACKEngineFixture(t *testing.T) *ackEngineFixture {
	t.Helper()
	f := &ackEngineFixture{data: bytes.Repeat([]byte("ack-recovery-data"), 256)}
	f.engine = rpc.New(func(ctx context.Context, id int64, seq int32, input bin.Encoder) error {
		f.sends.Add(1)
		req := input.(*tg.UploadGetFileRequest)
		if req.Offset > 0 && !f.restored.Load() {
			return nil
		}
		end := min(int(req.Offset)+req.Limit, len(f.data))
		b := &bin.Buffer{}
		if err := (&tg.UploadFile{Type: &tg.StorageFileUnknown{}, Bytes: f.data[int(req.Offset):end]}).Encode(b); err != nil {
			return err
		}
		return f.engine.NotifyResult(id, b)
	}, rpc.Options{RetryInterval: time.Millisecond, MaxRetries: 5})
	t.Cleanup(f.engine.Close)
	return f
}
func (f *ackEngineFixture) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	err := f.engine.Do(ctx, rpc.Request{MsgID: f.ids.Add(1), Input: input, Output: output})
	var limit *rpc.RetryLimitReachedErr
	if errors.As(err, &limit) {
		if limit.Retries != 5 {
			panic("unexpected gotd retry count")
		}
		f.failed.Add(1)
	}
	if err != nil {
		return faster.Wrap(err, "rpcDoRequest")
	}
	return nil
}
func (f *ackEngineFixture) Resolve(ctx context.Context, _ queue.Task) (downloader.Source, error) {
	return &telegramSource{ctx: ctx, runner: &runner{raw: tg.NewClient(f)}, media: catalog.Media{FileID: 1, LocationType: "document", Size: int64(len(f.data))}}, nil
}
func awaitACKTask(t *testing.T, q *queue.Store, want queue.Status) queue.Task {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		v, err := q.Get(context.Background(), "ack")
		if err != nil {
			t.Fatal(err)
		}
		if v.Status == want {
			return v
		}
		if v.Status == queue.StatusFailed {
			t.Fatalf("ACK exhaustion consumed business retry budget: %+v", v)
		}
		time.Sleep(5 * time.Millisecond)
	}
	v, _ := q.Get(context.Background(), "ack")
	t.Fatalf("wanted %s: %+v", want, v)
	return v
}
func TestRealGotdACKExhaustionPersistsAndResumes(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "q.db")
	q, err := queue.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { q.Close() }()
	f := newACKEngineFixture(t)
	target := filepath.Join(dir, "media")
	if err := q.Add(context.Background(), queue.Task{ID: "ack", AccountID: "a", TargetPath: target, TempPath: target + ".part", ExpectedSize: int64(len(f.data)), Status: queue.StatusQueued}); err != nil {
		t.Fatal(err)
	}
	start := func() func() {
		s := scheduler.New(q, f, scheduler.Options{ChunkSize: 1024, RetryLimit: 3, RetryBaseDelay: time.Millisecond})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); s.Run(ctx) }()
		return func() { cancel(); <-done }
	}
	stop := start()
	defer func() { stop() }()
	v := awaitACKTask(t, q, queue.StatusNetworkWait)
	if v.RetryCount != 0 || v.DownloadedBytes != 1024 {
		t.Fatalf("lost progress/budget: %+v", v)
	}
	time.Sleep(2200 * time.Millisecond)
	v, err = q.Get(context.Background(), "ack")
	if err != nil || v.Status != queue.StatusNetworkWait || v.RetryCount != 0 {
		t.Fatalf("wait churn: %+v %v", v, err)
	}
	if f.failed.Load() < 2 {
		t.Fatal("real engine probe did not exhaust ACK retries")
	}
	b, err := os.ReadFile(target + ".part")
	if err != nil || !bytes.Equal(b, f.data[:1024]) {
		t.Fatalf("partial changed: %v", err)
	}
	stop()
	stop = func() {}
	if err = q.Close(); err != nil {
		t.Fatal(err)
	}
	q, err = queue.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = q.RecoverInterrupted(context.Background()); err != nil {
		t.Fatal(err)
	}
	v, err = q.Get(context.Background(), "ack")
	if err != nil || v.Status != queue.StatusNetworkWait || v.RetryCount != 0 || v.DownloadedBytes != 1024 {
		t.Fatalf("restart lost wait: %+v %v", v, err)
	}
	f.restored.Store(true)
	stop = start()
	v = awaitACKTask(t, q, queue.StatusCompleted)
	if v.RetryCount != 0 {
		t.Fatalf("recovery consumed budget: %+v", v)
	}
	b, err = os.ReadFile(target)
	if err != nil || !bytes.Equal(b, f.data) {
		t.Fatalf("completed byte mismatch: %v", err)
	}
	t.Logf("real gotd ACK exhaustion=%d sends=%d, persisted restart and %d-byte comparison passed", f.failed.Load(), f.sends.Load(), len(b))
}
