package queue

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// This is a disposable SQLite fixture, NOT an automatic production migration.
// Rollback requires stopped processes and a cold backup. Retain auxiliary tables
// and triggers; dropping a table while its triggers remain breaks legacy writes.
func TestNetworkRollbackToLegacyPausedPreservesPartial(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	q, err := Open(filepath.Join(dir, "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	part := filepath.Join(dir, "file.part")
	if err = os.WriteFile(part, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = q.Add(ctx, Task{ID: "legacy", AccountID: "a", Status: StatusRunning, ExpectedSize: 7, DownloadedBytes: 3, TempPath: part}); err != nil {
		t.Fatal(err)
	}
	if err = q.BindSource(ctx, "legacy", "original"); err != nil {
		t.Fatal(err)
	}
	if err = q.WaitNetwork(ctx, "legacy", 3, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = q.db.ExecContext(ctx, `BEGIN; UPDATE downloads SET status='paused',last_error='rollback_to_1_2_8' WHERE status='network_wait'; DELETE FROM download_network_circuits; COMMIT;`); err != nil {
		t.Fatal(err)
	}
	v, err := q.Get(ctx, "legacy")
	if err != nil || v.Status != StatusPaused || v.DownloadedBytes != 3 {
		t.Fatalf("rollback lost intent/progress: %+v %v", v, err)
	}
	// 1.2.8's explicit Resume SQL is compatible once the circuit records are gone.
	if err = q.Resume(ctx, "legacy"); err != nil {
		t.Fatal(err)
	}
	v, err = q.Get(ctx, "legacy")
	if err != nil || v.Status != StatusQueued {
		t.Fatalf("legacy resume blocked by retained trigger: %+v %v", v, err)
	}
	b, err := os.ReadFile(part)
	if err != nil || string(b) != "abc" {
		t.Fatalf("partial lost %q %v", b, err)
	}
	if err = q.SetStatus(ctx, "legacy", StatusPaused, ""); err != nil {
		t.Fatal(err)
	}
	if err = q.DeleteInactive(ctx, []string{"legacy"}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_source_identity WHERE task_id='legacy'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphan source identity count=%d %v", count, err)
	}
}
