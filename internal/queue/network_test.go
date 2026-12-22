package queue

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestNetworkCircuitIsolationPersistenceAndOwnership(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "q.db")
	q, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range []Task{{ID: "a", AccountID: "a", Status: StatusRunning, RetryCount: 3}, {ID: "peer", AccountID: "a", Status: StatusQueued}, {ID: "other", AccountID: "b", Status: StatusQueued}} {
		if err = q.Add(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	if err = q.WaitNetwork(ctx, "a", 7, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if err = q.Add(ctx, Task{ID: "new", AccountID: "a", Status: StatusQueued}); err != nil {
		t.Fatal(err)
	}
	if _, err = q.AddBatch(ctx, []Task{{ID: "new-batch", AccountID: "a", Status: StatusQueued}}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := q.ClaimNext(ctx)
	if err != nil || !ok || got.ID != "other" {
		t.Fatalf("account isolation: %+v %t %v", got, ok, err)
	}
	_, ok, err = q.ClaimNext(ctx)
	if err != nil || ok {
		t.Fatalf("claimed affected path: %t %v", ok, err)
	}
	if err = q.SetDownloadLocationUnlessActive(ctx, "root", "new", "dir", ""); err == nil {
		t.Fatal("wait must block directory switch")
	}
	if err = q.DeleteInactive(ctx, []string{"a"}); err == nil {
		t.Fatal("wait deleted without pause")
	}
	if err = q.DeleteInactiveForAccount(ctx, "a", []string{"a"}); err == nil {
		t.Fatal("account wait deleted without pause")
	}
	q.Close()
	q, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if err = q.RecoverInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	circuits, err := q.DueNetwork(ctx, time.Now())
	if err != nil || len(circuits) != 1 {
		t.Fatalf("circuit lost: %+v %v", circuits, err)
	}
	c := circuits[0]
	if c.Task.Status != StatusNetworkWait || c.Task.RetryCount != 3 || c.Task.DownloadedBytes != 7 {
		t.Fatalf("wait lost: %+v", c.Task)
	}
	if err = q.SetStatus(ctx, "a", StatusPaused, ""); err != nil {
		t.Fatal(err)
	}
	released, err := q.ReleaseNetwork(ctx, c)
	if err != nil || released {
		t.Fatalf("stale probe released after pause %t %v", released, err)
	}
	circuits, err = q.DueNetwork(ctx, time.Now())
	if err != nil || len(circuits) != 1 {
		t.Fatal(err)
	}
	if err = q.SuspendNetworkAccount(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	released, err = q.ReleaseNetwork(ctx, circuits[0])
	if err != nil || released {
		t.Fatal("lifecycle generation released")
	}
	for _, id := range []string{"a", "peer", "new", "new-batch"} {
		v, _ := q.Get(ctx, id)
		if v.Status != StatusPaused {
			t.Fatal(v)
		}
	}
}
