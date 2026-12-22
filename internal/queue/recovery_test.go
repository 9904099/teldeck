package queue

import (
	"context"
	"path/filepath"
	"testing"
)

func TestRecoveryFailurePreservesManualState(t *testing.T) {
	for _, status := range []Status{StatusPaused, StatusCanceled, StatusRunning} {
		t.Run(string(status), func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			s, err := Open(filepath.Join(dir, "state.sqlite3"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			task := Task{ID: "failure", FileName: "file", TargetPath: filepath.Join(dir, "file"), TempPath: filepath.Join(dir, "file.part"), ExpectedSize: 1, Status: status}
			if err = s.Add(ctx, task); err != nil {
				t.Fatal(err)
			}
			// This is the final write after a worker's stale running-state snapshot.
			changed, err := s.FailRunning(ctx, task.ID, "transport error")
			if err != nil || changed != (status == StatusRunning) {
				t.Fatal(changed, err)
			}
			got, err := s.Get(ctx, task.ID)
			want := status
			if status == StatusRunning {
				want = StatusFailed
			}
			if err != nil || got.Status != want {
				t.Fatalf("status=%s want=%s err=%v", got.Status, want, err)
			}
		})
	}
}

func TestRecoveryReleaseMatchesExactRetryAttempt(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task := Task{ID: "retry", FileName: "file", TargetPath: filepath.Join(dir, "file"), TempPath: filepath.Join(dir, "file.part"), ExpectedSize: 1, Status: StatusRunning}
	if err = s.Add(ctx, task); err != nil {
		t.Fatal(err)
	}
	first, ok, err := s.ScheduleRetry(ctx, task.ID, "first", 3)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err = s.Resume(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err = s.ClaimNext(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
	second, ok, err := s.ScheduleRetry(ctx, task.ID, "second", 3)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if released, err := s.ReleaseRetry(ctx, first); err != nil || released {
		t.Fatal("stale timer released new attempt", released, err)
	}
	// Even an equal retry count cannot match an older updated_at generation.
	forged := first
	forged.RetryCount = second.RetryCount
	if released, err := s.ReleaseRetry(ctx, forged); err != nil || released {
		t.Fatal("stale timestamp released new attempt", released, err)
	}
	if released, err := s.ReleaseRetry(ctx, second); err != nil || !released {
		t.Fatal("current attempt not released", released, err)
	}
	if released, err := s.ReleaseRetry(ctx, second); err != nil || released {
		t.Fatal("attempt released twice", released, err)
	}
	got, err := s.Get(ctx, task.ID)
	if err != nil || got.Status != StatusQueued || got.RetryCount != 2 {
		t.Fatalf("result=%+v err=%v", got, err)
	}
}
