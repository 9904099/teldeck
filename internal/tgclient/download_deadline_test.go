package tgclient

import (
	"context"
	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"path/filepath"
	"testing"
	"time"
)

type deadlineInvoker struct{ bounded bool }

func (i *deadlineInvoker) Invoke(ctx context.Context, _ bin.Encoder, _ bin.Decoder) error {
	d, ok := ctx.Deadline()
	i.bounded = ok && time.Until(d) <= 45*time.Second
	return context.DeadlineExceeded
}
func TestDownloadReadRPCIsBoundedEvenWithLiveRunner(t *testing.T) {
	i := &deadlineInvoker{}
	r := &runner{raw: tg.NewClient(i)}
	source := &telegramSource{ctx: context.Background(), runner: r, media: catalog.Media{Size: 1}}
	_, err := source.ReadAt(make([]byte, 1), 0)
	if !i.bounded {
		t.Fatal("live Run download read has no bounded RPC deadline")
	}
	if !queue.IsNetworkError(err) {
		t.Fatalf("timeout not classified: %v", err)
	}
}
func TestDownloadResolveRPCIsBoundedEvenWithLiveRunner(t *testing.T) {
	ctx := context.Background()
	cat, err := catalog.Open(filepath.Join(t.TempDir(), "cat.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()
	if err = cat.UpsertChats(ctx, []catalog.Chat{{AccountID: "a", ID: 1, Kind: "user"}}); err != nil {
		t.Fatal(err)
	}
	if err = cat.UpsertMedia(ctx, []catalog.Media{{AccountID: "a", ChatID: 1, MessageID: 1, Size: 1}}); err != nil {
		t.Fatal(err)
	}
	i := &deadlineInvoker{}
	r := &runner{raw: tg.NewClient(i), done: make(chan struct{}), state: State{Status: "authorized"}}
	s := &Service{ctx: ctx, catalog: cat, runners: map[string]*runner{"a": r}}
	_, err = s.Resolve(ctx, queue.Task{AccountID: "a", ChatID: 1, MessageID: 1})
	if !i.bounded {
		t.Fatal("live Run source refresh has no bounded RPC deadline")
	}
	if !queue.IsNetworkError(err) {
		t.Fatalf("timeout not classified: %v", err)
	}
}
