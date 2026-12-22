package catalog

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// All rows are generated here. Never open an application/production database.
func syntheticCatalog100K(t testing.TB) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "synthetic-catalog.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.db.Exec(`
		BEGIN;
		WITH RECURSIVE numbers(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM numbers WHERE n<100000)
		INSERT INTO messages(account_id,chat_id,id,topic_id,sender_id,sender_name,text,date,outgoing)
		SELECT 'fixture', CASE WHEN n<=40000 THEN 7 WHEN n<=70000 THEN 8 ELSE 9 END,
			n, n%10, 42, 'generated sender', printf('generated message %d',n),
			strftime('%Y-%m-%dT%H:%M:%SZ', '2026-01-01', printf('+%d seconds', (n-1)/2)), n%2
		FROM numbers;
		INSERT INTO media(account_id,chat_id,message_id,topic_id,sender_id,file_name,caption,mime_type,media_type,size,date,location_type,file_id,access_hash,file_reference,thumb_size,dc_id,selected,downloaded)
		SELECT account_id,chat_id,id,topic_id,sender_id,printf('generated-%06d.mp4',id),
			'generated literal 100%_sample 中文检索 caption', 'video/mp4', 'video', 4096+id, date, 'document', id, 12, x'010203', 'm', 2, id%2, id%3=0
		FROM messages WHERE id%100!=0;
		INSERT INTO media_fts(account_id,chat_id,message_id,file_name,caption)
		SELECT account_id,chat_id,message_id,file_name,caption FROM media;
		INSERT INTO chats(account_id,id,kind,title,updated_at) VALUES
			('fixture',7,'group','generated large chat','2026-01-01T00:00:00Z'),
			('fixture',8,'channel','generated chat eight','2026-01-01T00:00:00Z'),
			('fixture',9,'channel','generated chat nine','2026-01-01T00:00:00Z');
		COMMIT;`); err != nil {
		t.Fatal(err)
	}
	var messages, media, fts, largest int
	if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM messages),(SELECT count(*) FROM media),(SELECT count(*) FROM media_fts),(SELECT max(n) FROM (SELECT count(*) n FROM messages GROUP BY account_id,chat_id))`).Scan(&messages, &media, &fts, &largest); err != nil {
		t.Fatal(err)
	}
	if messages != 100000 || media != 99000 || fts != 99000 || largest != 40000 {
		t.Fatalf("fixture counts: messages=%d media=%d fts=%d largest=%d", messages, media, fts, largest)
	}
	return s
}

const syntheticTimelineQuery = `SELECT account_id,chat_id,id,topic_id,sender_id,sender_name,text,date,outgoing FROM messages WHERE account_id=? AND chat_id=? ORDER BY date DESC,id DESC LIMIT ? OFFSET ?`

func TestCatalog100KRegressionAndPlans(t *testing.T) {
	s := syntheticCatalog100K(t)
	ctx := context.Background()
	t.Log("generated fixture: 100000 messages / 99000 media / 99000 FTS; largest chat=40000")
	t.Log("timeline:", explainCatalogPlan(t, s, syntheticTimelineQuery, "fixture", 7, 100, 0))
	t.Log("topic:", explainCatalogPlan(t, s, `SELECT id FROM messages WHERE account_id=? AND chat_id=? AND topic_id=? ORDER BY date DESC,id DESC LIMIT ? OFFSET ?`, "fixture", 7, 3, 100, 0))
	t.Log("media batch:", explainCatalogPlan(t, s, "SELECT "+mediaColumns+" FROM media WHERE account_id=? AND chat_id=? AND message_id IN (?,?,?)", "fixture", 7, 39999, 39998, 39997))
	t.Log("FTS text lookup:", explainCatalogPlan(t, s, `SELECT file_name,caption FROM media WHERE account_id=? AND chat_id=? AND message_id=?`, "fixture", 7, 1))
	t.Log("FTS changed batch delete:", explainCatalogPlan(t, s, `DELETE FROM media_fts WHERE (account_id,chat_id,message_id) IN ((?,?,?),(?,?,?))`, "fixture", 7, 1, "fixture", 7, 2))
	t.Log("global literal:", explainCatalogPlan(t, s, `SELECT m.account_id,m.chat_id,m.message_id,m.file_name,m.media_type,m.size,m.date,COALESCE(c.title,'') FROM media m LEFT JOIN chats c ON c.account_id=m.account_id AND c.id=m.chat_id WHERE m.account_id=? AND (m.file_name LIKE ? ESCAPE '\' OR m.caption LIKE ? ESCAPE '\') ORDER BY m.date DESC LIMIT ?`, "fixture", "%100\\%\\_sample%", "%100\\%\\_sample%", 8))
	for _, offset := range []int{0, 100, 20000, 39999, 40000} {
		items, total, err := s.ListMessages(ctx, MessageQuery{AccountID: "fixture", ChatID: 7, Offset: offset, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		wantLen := min(100, 40000-offset)
		if total != 40000 || len(items) != wantLen {
			t.Fatalf("offset=%d len=%d total=%d", offset, len(items), total)
		}
		for i, m := range items {
			wantID := int64(40000 - offset - wantLen + i + 1)
			if m.ID != wantID {
				t.Fatalf("offset=%d position=%d id=%d want=%d", offset, i, m.ID, wantID)
			}
			if m.ID%100 == 0 {
				if m.Media != nil {
					t.Fatalf("non-media message %d has media", m.ID)
				}
				continue
			}
			want, err := s.GetMedia(ctx, "fixture", 7, m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if m.Media == nil || m.Media.MessageID != want.MessageID || m.Media.Selected != want.Selected || m.Media.Downloaded != want.Downloaded || m.Media.FileName != want.FileName {
				t.Fatalf("media flags/identity mismatch at %d", m.ID)
			}
		}
	}
	items, total, err := s.ListMessages(ctx, MessageQuery{AccountID: "fixture", ChatID: 7, TopicID: 3, Limit: 100})
	if err != nil || total != 4000 || len(items) != 100 {
		t.Fatalf("topic len=%d total=%d err=%v", len(items), total, err)
	}
	for _, m := range items {
		if m.TopicID != 3 || m.Media == nil {
			t.Fatalf("topic message=%+v", m)
		}
	}
	for _, q := range []string{"100%_sam", "文检", "-000001.", "not-generated-anywhere"} {
		hits, err := s.SearchMediaGlobal(ctx, "fixture", q, 8)
		if err != nil {
			t.Fatal(err)
		}
		want := 8
		if q == "-000001." {
			want = 1
		}
		if q == "not-generated-anywhere" {
			want = 0
		}
		if len(hits) != want {
			t.Fatalf("literal query=%q len=%d want=%d", q, len(hits), want)
		}
	}
}

func BenchmarkCatalog100K(b *testing.B) {
	s := syntheticCatalog100K(b)
	ctx := context.Background()
	b.Run("TimelineSQL100", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rows, err := s.db.QueryContext(ctx, syntheticTimelineQuery, "fixture", 7, 100, 0)
			if err != nil {
				b.Fatal(err)
			}
			n := 0
			for rows.Next() {
				n++
			}
			if err := rows.Err(); err != nil {
				b.Fatal(err)
			}
			if err := rows.Close(); err != nil {
				b.Fatal(err)
			}
			if n != 100 {
				b.Fatalf("rows=%d", n)
			}
		}
	})
	for _, tc := range []struct {
		name   string
		offset int
		topic  int64
		total  int
	}{
		{"ListMessages100", 0, 0, 40000}, {"ListMessages100Deep", 20000, 0, 40000}, {"ListMessages100Topic", 0, 3, 4000},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				items, total, err := s.ListMessages(ctx, MessageQuery{AccountID: "fixture", ChatID: 7, TopicID: tc.topic, Offset: tc.offset, Limit: 100})
				if err != nil {
					b.Fatal(err)
				}
				if len(items) != 100 || total != tc.total {
					b.Fatalf("len=%d total=%d", len(items), total)
				}
			}
		})
	}
	for _, changed := range []bool{false, true} {
		for _, count := range []int{1, 100} {
			name := "UpsertMetadata"
			if changed {
				name = "UpsertChangedText"
			}
			b.Run(fmt.Sprintf("%s%d", name, count), func(b *testing.B) {
				items := make([]Media, 0, count)
				for id := int64(1); len(items) < count; id++ {
					if id%100 == 0 {
						continue
					}
					m, err := s.GetMedia(ctx, "fixture", 7, id)
					if err != nil {
						b.Fatal(err)
					}
					items = append(items, m)
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					for j := range items {
						items[j].FileReference = []byte{byte(i), byte(i >> 8)}
						if changed {
							if items[j].Caption == "benchmarkchanged0" {
								items[j].Caption = "benchmarkchanged1"
							} else {
								items[j].Caption = "benchmarkchanged0"
							}
						}
					}
					if err := s.UpsertMedia(ctx, items); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
	for _, tc := range []struct {
		name, query string
		want        int
	}{
		{"GlobalLiteralHit", "文检", 8}, {"GlobalLiteralMiss", "not-generated-anywhere", 0},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				hits, err := s.SearchMediaGlobal(ctx, "fixture", tc.query, 8)
				if err != nil {
					b.Fatal(err)
				}
				if len(hits) != tc.want {
					b.Fatalf("hits=%d want=%d", len(hits), tc.want)
				}
			}
		})
	}
}

func TestTimelineIndexUpgradePreservesGeneratedData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-fixture.sqlite3")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	m := Message{AccountID: "fixture", ChatID: 7, ID: 1, Text: "generated legacy row", Date: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	if err := s.UpsertMessages(ctx, []Message{m}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP INDEX IF EXISTS messages_chat_timeline_idx`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		s, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		items, total, err := s.ListMessages(ctx, MessageQuery{AccountID: "fixture", ChatID: 7})
		if err != nil || total != 1 || len(items) != 1 || items[0] != m {
			t.Fatalf("reopen %d: items=%+v total=%d err=%v", i, items, total, err)
		}
		var indexes int
		if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='index' AND name IN ('messages_timeline_idx','messages_chat_timeline_idx')`).Scan(&indexes); err != nil {
			t.Fatal(err)
		}
		if indexes != 2 {
			t.Fatalf("want both timeline indexes, got %d", indexes)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
