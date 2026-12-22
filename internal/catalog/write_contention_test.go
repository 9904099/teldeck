package catalog

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestUpsertMediaWaitsForWriterBeforeReadingSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.sqlite3")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	media := Media{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "fixture", Caption: "unchanged", FileID: 1}
	if err = s.UpsertMedia(context.Background(), []Media{media}); err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	writer, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err = writer.Exec("UPDATE media SET downloaded=1 WHERE account_id='a'"); err != nil {
		t.Fatal(err)
	}
	media.FileReference = []byte{2}
	done := make(chan error, 1)
	go func() { done <- s.UpsertMedia(context.Background(), []Media{media}) }()
	select {
	case err = <-done:
		writer.Rollback()
		t.Fatalf("upsert did not wait for writer before snapshot: %v", err)
	case <-time.After(75 * time.Millisecond):
	}
	if err = writer.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("upsert stayed blocked after writer committed")
	}
	got, err := s.GetMedia(context.Background(), "a", 7, 1)
	if err != nil || !got.Downloaded || len(got.FileReference) != 1 || got.FileReference[0] != 2 {
		t.Fatalf("concurrent state not preserved: %+v %v", got, err)
	}
}
