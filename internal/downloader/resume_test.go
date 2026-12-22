package downloader

import (
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/downloadguard"
	"github.com/9904099/teldeck/internal/queue"
)

type memorySource []byte
type noReadSource int64

func (s memorySource) Size() int64 { return int64(len(s)) }
func (s memorySource) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(s)) {
		return 0, io.EOF
	}
	n := copy(p, s[off:])
	if int(off)+n == len(s) {
		return n, io.EOF
	}
	return n, nil
}

func (s noReadSource) Size() int64                     { return int64(s) }
func (noReadSource) ReadAt([]byte, int64) (int, error) { return 0, io.ErrClosedPipe }

func TestRunCoalescesProgressWrites(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.sqlite3")
	store, err := queue.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	task := queue.Task{ID: "coalesced", FileName: "coalesced", TargetPath: filepath.Join(dir, "coalesced"), TempPath: filepath.Join(dir, "coalesced.part"), ExpectedSize: 10, Status: queue.StatusRunning}
	if err := store.Add(ctx, task); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE progress_write_count(value INTEGER NOT NULL); INSERT INTO progress_write_count VALUES(0); CREATE TRIGGER count_progress_writes AFTER UPDATE OF downloaded_bytes ON downloads BEGIN UPDATE progress_write_count SET value=value+1; END;`); err != nil {
		t.Fatal(err)
	}
	if err := New(store, 1).Run(ctx, task.ID, memorySource([]byte("0123456789"))); err != nil {
		t.Fatal(err)
	}
	var writes int
	if err := db.QueryRow(`SELECT value FROM progress_write_count`).Scan(&writes); err != nil {
		t.Fatal(err)
	}
	if writes > 3 {
		t.Fatalf("download persisted %d progress updates for 10 chunks", writes)
	}
}

func TestRunWaitsForTargetLockBeforeCompletingExistingFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	target := filepath.Join(dir, "existing.bin")
	if err := os.WriteFile(target, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := queue.Task{ID: "locked", FileName: "existing.bin", TargetPath: target, TempPath: target + ".part", ExpectedSize: 3, DownloadedBytes: 3, Status: queue.StatusRunning}
	if err := store.Add(ctx, task); err != nil {
		t.Fatal(err)
	}

	unlock := downloadguard.Lock(target)
	done := make(chan error, 1)
	go func() { done <- New(store, 1).Run(ctx, task.ID, noReadSource(3)) }()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("worker bypassed target lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	stored, err := store.Get(ctx, task.ID)
	if err != nil || stored.Status != queue.StatusRunning {
		unlock()
		t.Fatalf("task changed before lock release: %+v err=%v", stored, err)
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	stored, err = store.Get(ctx, task.ID)
	if err != nil || stored.Status != queue.StatusCompleted {
		t.Fatalf("task did not complete after lock release: %+v err=%v", stored, err)
	}
}

func TestRunRejectsExistingTargetWithoutCompleteProgress(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	target := filepath.Join(dir, "same.bin")
	if err := os.WriteFile(target, []byte("OLD"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := queue.Task{ID: "new-owner", FileName: "same.bin", TargetPath: target, TempPath: target + ".part", ExpectedSize: 3, Status: queue.StatusRunning}
	if err := store.Add(ctx, task); err != nil {
		t.Fatal(err)
	}

	if err := New(store, 1).Run(ctx, task.ID, memorySource([]byte("NEW"))); err == nil {
		t.Fatal("expected existing-target ownership error")
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "OLD" {
		t.Fatalf("existing target changed: data=%q err=%v", got, err)
	}
	stored, err := store.Get(ctx, task.ID)
	if err != nil || stored.Status != queue.StatusBlockedSourceChanged {
		t.Fatalf("task=%+v err=%v", stored, err)
	}
}

func TestRunContinuesFromExistingPartFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	payload := []byte("hello resumable world")
	target := filepath.Join(dir, "video.bin")
	part := target + ".part"
	if err := os.WriteFile(part, payload[:6], 0o600); err != nil {
		t.Fatal(err)
	}
	task := queue.Task{ID: "download-1", ChatID: 99, MessageID: 123, FileName: "video.bin", TargetPath: target, TempPath: part, ExpectedSize: int64(len(payload)), Status: queue.StatusRunning}
	if err := store.Add(ctx, task); err != nil {
		t.Fatal(err)
	}

	worker := New(store, 4)
	if err := worker.Run(ctx, task.ID, memorySource(payload)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("downloaded %q", got)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf("part file still exists: %v", err)
	}
	persisted, err := store.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Status != queue.StatusCompleted || persisted.DownloadedBytes != int64(len(payload)) {
		t.Fatalf("persisted task = %+v", persisted)
	}
}

func TestRunBlocksWhenSourceSizeChanged(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	task := queue.Task{ID: "changed", FileName: "x", TargetPath: filepath.Join(dir, "x"), TempPath: filepath.Join(dir, "x.part"), ExpectedSize: 10, Status: queue.StatusRunning}
	if err := store.Add(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := New(store, 4).Run(ctx, task.ID, memorySource([]byte("short"))); err == nil {
		t.Fatal("expected source-size error")
	}
	got, _ := store.Get(ctx, task.ID)
	if got.Status != queue.StatusBlockedSourceChanged {
		t.Fatalf("status = %q", got.Status)
	}
}

func TestRunHonorsPerFileSpeedLimit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	payload := []byte("01234567890123456789")
	task := queue.Task{ID: "limited", FileName: "limited", TargetPath: filepath.Join(dir, "limited"), TempPath: filepath.Join(dir, "limited.part"), ExpectedSize: int64(len(payload)), Status: queue.StatusRunning}
	if err := store.Add(ctx, task); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if err := NewWithRate(store, 5, 1000).Run(ctx, task.ID, memorySource(payload)); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed < 15*time.Millisecond {
		t.Fatalf("rate limit not applied: %s", elapsed)
	}
}

func TestRunDoesNotRestartPausedTask(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	task := queue.Task{ID: "paused", FileName: "paused", TargetPath: filepath.Join(dir, "paused"), TempPath: filepath.Join(dir, "paused.part"), ExpectedSize: 1, Status: queue.StatusPaused}
	if err := store.Add(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := New(store, 1).Run(ctx, task.ID, memorySource([]byte("x"))); err == nil {
		t.Fatal("expected paused task rejection")
	}
	got, _ := store.Get(ctx, task.ID)
	if got.Status != queue.StatusPaused {
		t.Fatalf("status=%s", got.Status)
	}
}

func TestRunRecoversCompletedTargetAfterDatabaseInterruption(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	payload := []byte("already complete")
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	task := queue.Task{ID: "recover-target", FileName: "target", TargetPath: target, TempPath: target + ".part", ExpectedSize: int64(len(payload)), DownloadedBytes: int64(len(payload)), Status: queue.StatusRunning}
	if err := store.Add(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := store.RecoverInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := store.ClaimNext(ctx)
	if err != nil || !ok || claimed.ID != task.ID {
		t.Fatalf("claimed=%+v ok=%v err=%v", claimed, ok, err)
	}
	if err := New(store, 4).Run(ctx, task.ID, noReadSource(len(payload))); err != nil {
		t.Fatal(err)
	}
	got, _ := store.Get(ctx, task.ID)
	if got.Status != queue.StatusCompleted || got.DownloadedBytes != int64(len(payload)) {
		t.Fatalf("got=%+v", got)
	}
}
