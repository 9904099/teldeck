package tgclient

import (
	"context"
	"github.com/9904099/teldeck/internal/account"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/scheduler"
	"path/filepath"
	"testing"
	"time"
)

func TestDownloadStartupPendingDoesNotFailPersistentWait(t *testing.T) {
	dir := t.TempDir()
	accounts := account.NewStore(filepath.Join(dir, "accounts"))
	if e := accounts.Save(account.Credentials{ID: "a", APIID: 1, APIHash: "fixture"}); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := NewService(ctx, accounts, nil, dir)
	q, e := queue.Open(filepath.Join(dir, "q.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	if e = q.Add(ctx, queue.Task{ID: "task", AccountID: "a", Status: queue.StatusRunning, ExpectedSize: 2}); e != nil {
		t.Fatal(e)
	}
	if e = q.WaitNetwork(ctx, "task", 0, time.Now().Add(-time.Second)); e != nil {
		t.Fatal(e)
	}
	sc := scheduler.New(q, s, scheduler.Options{})
	done := make(chan struct{})
	go func() { sc.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	// Deliberately run scheduler before Start registers the persisted account.
	time.Sleep(350 * time.Millisecond)
	v, _ := q.Get(ctx, "task")
	if v.Status != queue.StatusNetworkWait || v.RetryCount != 0 {
		t.Fatalf("cold startup destroyed wait: %+v", v)
	}
	_, err := s.Resolve(ctx, queue.Task{AccountID: "missing"})
	if queue.IsNetworkError(err) {
		t.Fatal("missing account became infinite network wait")
	}
	s.appMu.Lock()
	s.mu.Lock()
	s.runners["a"] = &runner{done: make(chan struct{}), state: State{Status: "need_phone"}}
	s.mu.Unlock()
	s.appMu.Unlock()
	_, err = s.Resolve(ctx, queue.Task{AccountID: "a"})
	if queue.IsNetworkError(err) {
		t.Fatal("permanent unauthorized account became startup/network wait")
	}
}
