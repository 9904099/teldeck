package catalog

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func catalogTotalChanges(t *testing.T, s *Store) int64 {
	t.Helper()
	var n int64
	if err := s.db.QueryRow(`SELECT total_changes()`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func assertCatalogFTSConsistent(t *testing.T, s *Store) {
	t.Helper()
	var mediaCount, ftsCount, bad int
	if err := s.db.QueryRow(`SELECT count(*) FROM media`).Scan(&mediaCount); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM media_fts`).Scan(&ftsCount); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM media m WHERE
		(SELECT count(*) FROM media_fts f WHERE f.account_id=m.account_id AND f.chat_id=m.chat_id AND f.message_id=m.message_id) != 1 OR
		NOT EXISTS (SELECT 1 FROM media_fts f WHERE f.account_id=m.account_id AND f.chat_id=m.chat_id AND f.message_id=m.message_id AND f.file_name=m.file_name AND f.caption=m.caption)`).Scan(&bad); err != nil {
		t.Fatal(err)
	}
	if mediaCount != ftsCount || bad != 0 {
		t.Fatalf("media=%d fts=%d inconsistent=%d", mediaCount, ftsCount, bad)
	}
	if _, err := s.db.Exec(`INSERT INTO media_fts(media_fts) VALUES('integrity-check')`); err != nil {
		t.Fatal(err)
	}
}

func TestUpsertMediaSkipsUnchangedFTSText(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	date := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m := Media{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "original.mp4", Caption: "unchangedtoken", MIMEType: "video/mp4", MediaType: "video", Date: date, FileReference: []byte{1}}
	if err := s.UpsertMedia(ctx, []Media{m}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE media SET selected=1,downloaded=1`); err != nil {
		t.Fatal(err)
	}
	m.TopicID, m.SenderID, m.FileID, m.AccessHash, m.DCID = 20, 30, 40, 50, 6
	m.LocationType, m.ThumbSize, m.FileReference = "document", "m", []byte{2, 3}
	m.MIMEType, m.MediaType, m.Size, m.Date = "application/octet-stream", "document", 1234, date.Add(time.Hour)
	before := catalogTotalChanges(t, s)
	if err := s.UpsertMedia(ctx, []Media{m}); err != nil {
		t.Fatal(err)
	}
	if changed := catalogTotalChanges(t, s) - before; changed != 1 {
		t.Errorf("metadata refresh changed %d SQLite rows; want only 1 media row, no FTS/shadow writes", changed)
	}
	got, err := s.GetMedia(ctx, "a", 7, 1)
	if err != nil {
		t.Fatal(err)
	}
	m.Selected, m.Downloaded = true, true
	if !reflect.DeepEqual(got, m) {
		t.Fatalf("metadata/flags not preserved: got=%+v want=%+v", got, m)
	}
	assertCatalogFTSConsistent(t, s)
}

func TestUpsertMediaUnchangedFinalDuplicateSkipsFTS(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	m := Media{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "original.mp4", Caption: "originalcaption", Date: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	if err := s.UpsertMedia(ctx, []Media{m}); err != nil {
		t.Fatal(err)
	}
	intermediate := m
	intermediate.FileName, intermediate.Caption = "discarded.mp4", "discardedcaption"
	m.FileReference = []byte{9}
	before := catalogTotalChanges(t, s)
	if err := s.UpsertMedia(ctx, []Media{intermediate, m, m}); err != nil {
		t.Fatal(err)
	}
	if changed := catalogTotalChanges(t, s) - before; changed != 1 {
		t.Errorf("last-wins unchanged text changed %d rows; want one metadata write", changed)
	}
	assertCatalogFTSConsistent(t, s)
}

func TestUpsertMediaMixedBatchKeepsRealFTSInSync(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	date := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	items := []Media{
		{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "oldfilename.mp4", Caption: "oldcaption", Date: date},
		{AccountID: "a", ChatID: 7, MessageID: 2, FileName: "keepfilename.mp4", Caption: "keepcaption", Date: date},
		{AccountID: "b", ChatID: 7, MessageID: 1, FileName: "oldfilename.mp4", Caption: "oldcaption", Date: date},
		{AccountID: "a", ChatID: 8, MessageID: 1, FileName: "oldfilename.mp4", Caption: "oldcaption", Date: date},
	}
	if err := s.UpsertMedia(ctx, items); err != nil {
		t.Fatal(err)
	}
	changedName := items[0]
	changedName.FileName = "newfilename.mp4"
	changedCaption := items[3]
	changedCaption.Caption = "newcaption"
	inserted := Media{AccountID: "c", ChatID: 7, MessageID: 1, FileName: "inserted.mp4", Caption: "insertedcaption", Date: date}
	discarded := changedName
	discarded.Caption = "discardedcaption"
	if err := s.UpsertMedia(ctx, []Media{discarded, items[1], inserted, changedName, changedCaption, inserted}); err != nil {
		t.Fatal(err)
	}
	assertCatalogFTSConsistent(t, s)
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"oldfilename", []string{"a/8/1", "b/7/1"}},
		{"newfilename", []string{"a/7/1"}},
		{"oldcaption", []string{"a/7/1", "b/7/1"}},
		{"newcaption", []string{"a/8/1"}},
		{"insertedcaption", []string{"c/7/1"}},
		{"keepcaption", []string{"a/7/2"}},
		{"discardedcaption", []string{}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			rows, err := s.db.Query(`SELECT account_id||'/'||chat_id||'/'||message_id FROM media_fts WHERE media_fts MATCH ? ORDER BY account_id,chat_id,message_id`, tc.query)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			got := []string{}
			for rows.Next() {
				var key string
				if err := rows.Scan(&key); err != nil {
					t.Fatal(err)
				}
				got = append(got, key)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("MATCH results=%v want=%v", got, tc.want)
			}
		})
	}
}

func TestUpsertMediaRollsBackMediaAndFTSOnBatchFailure(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	items := []Media{
		{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "original.mp4", Caption: "originalcaption", Date: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		{AccountID: "a", ChatID: 7, MessageID: 2, FileName: "second.mp4", Caption: "secondcaption", Date: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	if err := s.UpsertMedia(ctx, items); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER fail_catalog_batch BEFORE UPDATE ON media WHEN NEW.message_id=2 BEGIN SELECT RAISE(ABORT, 'fixture batch failure'); END`); err != nil {
		t.Fatal(err)
	}
	updates := append([]Media(nil), items...)
	updates[0].Caption, updates[1].Caption = "mustrollback", "mustrollback"
	updates[0].FileReference = []byte{9}
	if err := s.UpsertMedia(ctx, updates); err == nil || !strings.Contains(err.Error(), "fixture batch failure") {
		t.Fatalf("expected injected failure, got %v", err)
	}
	for _, want := range items {
		got, err := s.GetMedia(ctx, want.AccountID, want.ChatID, want.MessageID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("partial media update survived rollback: got=%+v want=%+v", got, want)
		}
	}
	assertCatalogFTSConsistent(t, s)
	var stale int
	if err := s.db.QueryRow(`SELECT count(*) FROM media_fts WHERE media_fts MATCH 'mustrollback'`).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	if stale != 0 {
		t.Fatalf("rolled-back FTS token survived: %d", stale)
	}
}
