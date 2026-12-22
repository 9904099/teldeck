package queue

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRecoverInterruptedUsesPartFileAsResumeAuthority(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	part := filepath.Join(dir, "movie.bin.part")
	if err := os.WriteFile(part, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "task-1", ChatID: 42, MessageID: 7, FileName: "movie.bin", TargetPath: filepath.Join(dir, "movie.bin"), TempPath: part, ExpectedSize: 11, DownloadedBytes: 9, Status: StatusRunning}
	if err := store.Add(ctx, task); err != nil {
		t.Fatal(err)
	}

	if err := store.RecoverInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusQueued || got.DownloadedBytes != 5 {
		t.Fatalf("recovered task = %+v", got)
	}
}

func TestRecoverInterruptedPreservesCompleteProgressAfterRename(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	target := filepath.Join(dir, "complete.bin")
	if err := os.WriteFile(target, []byte("complete"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "renamed", FileName: "complete.bin", TargetPath: target, TempPath: target + ".part", ExpectedSize: 8, DownloadedBytes: 8, Status: StatusRunning}
	if err := store.Add(ctx, task); err != nil {
		t.Fatal(err)
	}

	if err := store.RecoverInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusQueued || got.DownloadedBytes != task.ExpectedSize {
		t.Fatalf("recovered task=%+v", got)
	}
}

func TestListReturnsTasksInCreationOrder(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, id := range []string{"first", "second"} {
		if err := store.Add(ctx, Task{ID: id, FileName: id, TargetPath: id, TempPath: id + ".part", ExpectedSize: 1, Status: StatusQueued}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "first" || got[1].ID != "second" {
		t.Fatalf("unexpected list: %+v", got)
	}
}

func TestSettingsPersistAcrossStoreReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite3")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetSetting(ctx, "download_directory", "影视/纪录片"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	value, err := store.GetSetting(ctx, "download_directory")
	if err != nil || value != "影视/纪录片" {
		t.Fatalf("setting=%q err=%v", value, err)
	}
}

func TestDownloadLocationSettingsAllowHistoricalTasksAndRejectActiveOnes(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetDownloadLocationUnlessActive(ctx, "download_root", "/vol1/music", "download_directory", "albums"); err != nil {
		t.Fatal(err)
	}
	if root, _ := store.GetSetting(ctx, "download_root"); root != "/vol1/music" {
		t.Fatalf("root=%q", root)
	}
	if directory, _ := store.GetSetting(ctx, "download_directory"); directory != "albums" {
		t.Fatalf("directory=%q", directory)
	}
	// Historical (non-active) tasks never block a location switch: their
	// absolute targets stay where they are and only new tasks use the new spot.
	if err := store.Add(ctx, Task{ID: "paused", FileName: "x", TargetPath: "/vol1/music/x", TempPath: "/vol1/music/x.part", Status: StatusPaused}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetDownloadLocationUnlessActive(ctx, "download_root", "/vol2/paused-root", "download_directory", ""); err != nil {
		t.Fatalf("paused history blocked location switch: %v", err)
	}
	if root, _ := store.GetSetting(ctx, "download_root"); root != "/vol2/paused-root" {
		t.Fatalf("root after paused switch=%q", root)
	}
	// Failed and canceled historical tasks also stay non-blocking.
	for _, tc := range []struct {
		id     string
		status Status
	}{
		{id: "failed", status: StatusFailed},
		{id: "canceled", status: StatusCanceled},
	} {
		if err := store.Add(ctx, Task{ID: tc.id, FileName: tc.id + ".bin", TargetPath: "/vol1/music/" + tc.id + ".bin", TempPath: "/vol1/music/" + tc.id + ".bin.part", Status: tc.status}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetDownloadLocationUnlessActive(ctx, "download_root", "/vol6/history-final", "download_directory", "done"); err != nil {
		t.Fatalf("failed/canceled history blocked location switch: %v", err)
	}
	if root, _ := store.GetSetting(ctx, "download_root"); root != "/vol6/history-final" {
		t.Fatalf("root after history-final switch=%q", root)
	}
	if directory, _ := store.GetSetting(ctx, "download_directory"); directory != "done" {
		t.Fatalf("directory after history-final switch=%q", directory)
	}
	// Each active state (running/queued/retry_wait) must block the switch and
	// leave the persisted settings untouched.
	for _, tc := range []struct {
		id     string
		status Status
		root   string
	}{
		{id: "running", status: StatusRunning, root: "/vol3/running"},
		{id: "queued", status: StatusQueued, root: "/vol4/queued"},
		{id: "waiting", status: StatusRetryWait, root: "/vol5/waiting"},
	} {
		if err := store.Add(ctx, Task{ID: tc.id, FileName: tc.id + ".bin", TargetPath: tc.root + "/" + tc.id + ".bin", TempPath: tc.root + "/" + tc.id + ".bin.part", Status: tc.status}); err != nil {
			t.Fatal(err)
		}
		if err := store.SetDownloadLocationUnlessActive(ctx, "download_root", tc.root, "download_directory", tc.id); err == nil {
			t.Fatalf("%s task allowed location switch", tc.status)
		}
		if root, _ := store.GetSetting(ctx, "download_root"); root != "/vol6/history-final" {
			t.Fatalf("root changed after rejected %s transaction: %q", tc.status, root)
		}
		if directory, _ := store.GetSetting(ctx, "download_directory"); directory != "done" {
			t.Fatalf("directory changed after rejected %s transaction: %q", tc.status, directory)
		}
	}
}
