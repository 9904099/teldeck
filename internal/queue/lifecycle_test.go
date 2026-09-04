package queue

import (
	"context"
	"path/filepath"
	"testing"
)

func TestClaimNextHonorsPriorityAndClaimsAtomically(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, task := range []Task{{ID: "low", FileName: "low", TargetPath: "low", TempPath: "low.part", ExpectedSize: 1, Status: StatusQueued, Priority: 1}, {ID: "high", FileName: "high", TargetPath: "high", TempPath: "high.part", ExpectedSize: 1, Status: StatusQueued, Priority: 10}} {
		if err := s.Add(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	got, ok, err := s.ClaimNext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || got.ID != "high" || got.Status != StatusRunning {
		t.Fatalf("got=%+v ok=%v", got, ok)
	}
	next, ok, err := s.ClaimNext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || next.ID != "low" {
		t.Fatalf("next=%+v", next)
	}
	_, ok, err = s.ClaimNext(ctx)
	if err != nil || ok {
		t.Fatalf("empty ok=%v err=%v", ok, err)
	}
}

func TestProgressCannotOverwritePausedState(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task := Task{ID: "x", FileName: "x", TargetPath: "x", TempPath: "x.part", ExpectedSize: 10, Status: StatusRunning}
	if err := s.Add(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus(ctx, "x", StatusPaused, ""); err != nil {
		t.Fatal(err)
	}
	updated, err := s.UpdateProgress(ctx, "x", 5)
	if err != nil {
		t.Fatal(err)
	}
	if updated {
		t.Fatal("paused task accepted running progress")
	}
	got, _ := s.Get(ctx, "x")
	if got.Status != StatusPaused || got.DownloadedBytes != 0 {
		t.Fatalf("got=%+v", got)
	}
}

func TestRetryFailedAndCanceledRequiresExplicitReset(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, st := range []Status{StatusFailed, StatusCanceled} {
		id := string(st)
		if err := s.Add(ctx, Task{ID: id, FileName: id, TargetPath: id, TempPath: id + ".part", ExpectedSize: 1, Status: st}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Resume(ctx, string(StatusFailed)); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, string(StatusFailed))
	if got.Status != StatusQueued {
		t.Fatalf("status=%s", got.Status)
	}
	if err := s.Resume(ctx, string(StatusCanceled)); err == nil {
		t.Fatal("cancelled task resumed without retry")
	}
	if err := s.Retry(ctx, string(StatusCanceled)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, string(StatusCanceled))
	if got.Status != StatusQueued {
		t.Fatalf("status=%s", got.Status)
	}
}

func TestCompleteRunningCannotOverwritePause(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Add(ctx, Task{ID: "final", FileName: "final", TargetPath: "final", TempPath: "final.part", ExpectedSize: 3, Status: StatusRunning}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus(ctx, "final", StatusPaused, ""); err != nil {
		t.Fatal(err)
	}
	completed, err := s.CompleteRunning(ctx, "final", 3)
	if err != nil {
		t.Fatal(err)
	}
	if completed {
		t.Fatal("paused task was completed")
	}
	got, _ := s.Get(ctx, "final")
	if got.Status != StatusPaused {
		t.Fatalf("status=%s", got.Status)
	}
}
