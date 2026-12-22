package catalog

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestUpsertMediaReplacesFTSRowsInOneBoundedBatch(t *testing.T) {
	if raceDetectorEnabled {
		t.Skip("wall-clock FTS regression is distorted by the race detector")
	}
	s := openTestStore(t)
	if _, err := s.db.Exec(`WITH RECURSIVE numbers(value) AS (
		VALUES(1) UNION ALL SELECT value + 1 FROM numbers WHERE value < 20000
	) INSERT INTO media_fts(account_id,chat_id,message_id,file_name,caption)
		SELECT 'archive',99,value,'archive.bin','' FROM numbers`); err != nil {
		t.Fatal(err)
	}
	items := make([]Media, 100)
	for i := range items {
		items[i] = Media{AccountID: "a", ChatID: 7, MessageID: int64(i + 1), FileName: "clip.mp4", MIMEType: "video/mp4", MediaType: "video", Date: time.Now().UTC()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := s.UpsertMedia(ctx, items); err != nil {
		t.Fatalf("100-row media upsert exceeded bounded FTS update: %v", err)
	}
}

func TestUpsertMediaDeduplicatesDuplicateCompositeKeys(t *testing.T) {
	s := openTestStore(t)
	now := time.Now().UTC()
	items := []Media{
		{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "first.mp4", MediaType: "video", MIMEType: "video/mp4", Date: now},
		{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "second.mp4", MediaType: "video", MIMEType: "video/mp4", Date: now},
	}
	if err := s.UpsertMedia(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	var mediaRows, ftsRows int
	if err := s.db.QueryRow(`SELECT count(*) FROM media WHERE account_id='a' AND chat_id=7 AND message_id=1`).Scan(&mediaRows); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM media_fts WHERE account_id='a' AND chat_id=7 AND message_id=1`).Scan(&ftsRows); err != nil {
		t.Fatal(err)
	}
	if mediaRows != 1 || ftsRows != 1 {
		t.Fatalf("duplicate composite key produced media=%d fts=%d", mediaRows, ftsRows)
	}
	var name string
	if err := s.db.QueryRow(`SELECT file_name FROM media_fts WHERE account_id='a' AND chat_id=7 AND message_id=1`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "second.mp4" {
		t.Fatalf("expected last-wins file_name, got %q", name)
	}
}

func TestUpsertMediaReplacesExistingFTSRowWithSingleRow(t *testing.T) {
	s := openTestStore(t)
	now := time.Now().UTC()
	if err := s.UpsertMedia(context.Background(), []Media{{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "old.mp4", MediaType: "video", MIMEType: "video/mp4", Date: now}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMedia(context.Background(), []Media{{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "new.mp4", MediaType: "video", MIMEType: "video/mp4", Date: now}}); err != nil {
		t.Fatal(err)
	}
	var mediaRows, ftsRows int
	if err := s.db.QueryRow(`SELECT count(*) FROM media WHERE account_id='a' AND chat_id=7 AND message_id=1`).Scan(&mediaRows); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM media_fts WHERE account_id='a' AND chat_id=7 AND message_id=1`).Scan(&ftsRows); err != nil {
		t.Fatal(err)
	}
	if mediaRows != 1 || ftsRows != 1 {
		t.Fatalf("replacing existing row produced media=%d fts=%d", mediaRows, ftsRows)
	}
	var name string
	if err := s.db.QueryRow(`SELECT file_name FROM media_fts WHERE account_id='a' AND chat_id=7 AND message_id=1`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "new.mp4" {
		t.Fatalf("expected replaced file_name, got %q", name)
	}
}

func TestChatsCanBeFilteredByTitleKindAndArchive(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	chats := []Chat{
		{AccountID: "a", ID: 1, Kind: "channel", Title: "电影收藏", Username: "movies", Archived: false},
		{AccountID: "a", ID: 2, Kind: "group", Title: "项目讨论", Archived: true},
		{AccountID: "b", ID: 3, Kind: "channel", Title: "电影异账号", Archived: false},
	}
	if err := s.UpsertChats(ctx, chats); err != nil {
		t.Fatal(err)
	}
	archived := false
	got, err := s.ListChats(ctx, ChatQuery{AccountID: "a", Query: "电影", Kind: "channel", Archived: &archived})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != 1 {
		t.Fatalf("got %+v", got)
	}
}

func TestMediaSearchFiltersAndPersistsSelectionAcrossPages(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	now := time.Date(2026, 7, 26, 8, 0, 0, 0, time.UTC)
	items := []Media{
		{AccountID: "a", ChatID: 10, MessageID: 101, FileName: "summer.mp4", Caption: "海边旅行", MIMEType: "video/mp4", MediaType: "video", Size: 200, Date: now, LocationType: "document", FileID: 1001},
		{AccountID: "a", ChatID: 10, MessageID: 102, FileName: "notes.pdf", Caption: "项目说明", MIMEType: "application/pdf", MediaType: "document", Size: 50, Date: now.Add(-time.Hour), LocationType: "document", FileID: 1002},
		{AccountID: "a", ChatID: 11, MessageID: 103, FileName: "other.mp4", Caption: "海边", MIMEType: "video/mp4", MediaType: "video", Size: 300, Date: now, LocationType: "document", FileID: 1003},
	}
	if err := s.UpsertMedia(ctx, items); err != nil {
		t.Fatal(err)
	}
	got, total, err := s.SearchMedia(ctx, MediaQuery{AccountID: "a", ChatID: 10, Query: "海边", Types: []string{"video"}, MinSize: 100, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(got) != 1 || got[0].MessageID != 101 {
		t.Fatalf("total=%d got=%+v", total, got)
	}
	if err := s.SetSelected(ctx, "a", 10, 101, true); err != nil {
		t.Fatal(err)
	}
	selected, err := s.ListSelected(ctx, "a", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || selected[0].MessageID != 101 || !selected[0].Selected {
		t.Fatalf("selected=%+v", selected)
	}
}

func TestMediaSearchFiltersDownloadedState(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	now := time.Now().UTC()
	if err := s.UpsertMedia(ctx, []Media{{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "done.mp4", MediaType: "video", MIMEType: "video/mp4", Date: now}, {AccountID: "a", ChatID: 7, MessageID: 2, FileName: "pending.mp4", MediaType: "video", MIMEType: "video/mp4", Date: now}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE media SET downloaded=1 WHERE message_id=1`); err != nil {
		t.Fatal(err)
	}
	downloaded := true
	items, total, err := s.SearchMedia(ctx, MediaQuery{AccountID: "a", ChatID: 7, Downloaded: &downloaded})
	if err != nil || total != 1 || len(items) != 1 || items[0].MessageID != 1 || !items[0].Downloaded {
		t.Fatalf("items=%+v total=%d err=%v", items, total, err)
	}
}

func TestMediaSearchUsesLiteralSubstringForFileNameAndCaption(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	now := time.Now().UTC()
	items := []Media{
		{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "真人快打2021.mp4", Caption: "动作电影收藏", MediaType: "video", MIMEType: "video/mp4", Date: now},
		{AccountID: "a", ChatID: 7, MessageID: 2, FileName: "100%真实.mp4", Caption: "普通内容", MediaType: "video", MIMEType: "video/mp4", Date: now.Add(-time.Minute)},
		{AccountID: "a", ChatID: 7, MessageID: 3, FileName: "other.mp4", Caption: "美人猎色1994完整版", MediaType: "video", MIMEType: "video/mp4", Date: now.Add(-2 * time.Minute)},
		{AccountID: "a", ChatID: 7, MessageID: 4, FileName: "100XYZ真实.mp4", Caption: "通配符对照", MediaType: "video", MIMEType: "video/mp4", Date: now.Add(-3 * time.Minute)},
	}
	if err := s.UpsertMedia(ctx, items); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		want  int64
	}{{"快打202", 1}, {"100%真", 2}, {"猎色1994", 3}} {
		got, total, err := s.SearchMedia(ctx, MediaQuery{AccountID: "a", ChatID: 7, Query: tc.query})
		if err != nil {
			t.Fatalf("query %q: %v", tc.query, err)
		}
		if total != 1 || len(got) != 1 || got[0].MessageID != tc.want {
			t.Fatalf("query %q: total=%d got=%+v", tc.query, total, got)
		}
	}
}

func TestSelectMatchingSelectsEveryResultNotOnlyLoadedPage(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	for i := 1; i <= 5; i++ {
		if err := s.UpsertMedia(ctx, []Media{{AccountID: "a", ChatID: 7, MessageID: int64(i), FileName: "clip.mp4", MediaType: "video", MIMEType: "video/mp4", Size: int64(i), Date: time.Now().UTC(), LocationType: "document", FileID: int64(i)}}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.SelectMatching(ctx, MediaQuery{AccountID: "a", ChatID: 7, Types: []string{"video"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if n != 5 {
		t.Fatalf("selected %d", n)
	}
	selected, err := s.ListSelected(ctx, "a", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 5 {
		t.Fatalf("selected len=%d", len(selected))
	}
}

func TestScanCursorOnlyMovesForward(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if err := s.UpdateScanCursor(ctx, "a", 9, 120); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateScanCursor(ctx, "a", 9, 100); err != nil {
		t.Fatal(err)
	}
	got, err := s.ScanCursor(ctx, "a", 9)
	if err != nil {
		t.Fatal(err)
	}
	if got != 120 {
		t.Fatalf("cursor=%d", got)
	}
}

func TestConversationListsTextAndSelectableMediaChronologically(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	now := time.Date(2026, 7, 26, 9, 0, 0, 0, time.UTC)
	if err := s.UpsertMessages(ctx, []Message{
		{AccountID: "a", ChatID: 7, ID: 10, SenderID: 1, SenderName: "Alice", Text: "先发文字", Date: now.Add(-time.Minute)},
		{AccountID: "a", ChatID: 7, ID: 11, SenderID: 2, SenderName: "Bob", Text: "随后发视频", Date: now},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMedia(ctx, []Media{{AccountID: "a", ChatID: 7, MessageID: 11, FileName: "clip.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 100, Date: now, LocationType: "document", FileID: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSelected(ctx, "a", 7, 11, true); err != nil {
		t.Fatal(err)
	}
	items, total, err := s.ListMessages(ctx, MessageQuery{AccountID: "a", ChatID: 7, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(items) != 2 || items[0].ID != 10 || items[1].ID != 11 {
		t.Fatalf("total=%d items=%+v", total, items)
	}
	if items[1].Media == nil || items[1].Media.FileName != "clip.mp4" || !items[1].Media.Selected {
		t.Fatalf("media=%+v", items[1].Media)
	}
}

func TestForumTopicsArePersistedAndFilterConversation(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if err := s.UpsertTopics(ctx, []Topic{{AccountID: "a", ChatID: 7, ID: 20, Title: "电影", UnreadCount: 2}, {AccountID: "a", ChatID: 7, ID: 21, Title: "音乐"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMessages(ctx, []Message{{AccountID: "a", ChatID: 7, ID: 1, TopicID: 20, Text: "电影消息", Date: time.Now()}, {AccountID: "a", ChatID: 7, ID: 2, TopicID: 21, Text: "音乐消息", Date: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	topics, err := s.ListTopics(ctx, "a", 7)
	if err != nil || len(topics) != 2 || topics[0].ID != 20 || topics[0].UnreadCount != 2 {
		t.Fatalf("topics=%+v err=%v", topics, err)
	}
	messages, total, err := s.ListMessages(ctx, MessageQuery{AccountID: "a", ChatID: 7, TopicID: 20})
	if err != nil || total != 1 || len(messages) != 1 || messages[0].Text != "电影消息" {
		t.Fatalf("messages=%+v total=%d err=%v", messages, total, err)
	}
}

func TestPreviewContextTraversesOnlyVisualMediaInConversationOrder(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	items := []Media{
		{AccountID: "a", ChatID: 7, MessageID: 5, FileName: "new.mp4", MIMEType: "video/mp4", MediaType: "video", Date: now},
		{AccountID: "a", ChatID: 7, MessageID: 4, FileName: "skip.pdf", MIMEType: "application/pdf", MediaType: "document", Date: now},
		{AccountID: "a", ChatID: 7, MessageID: 3, FileName: "current.jpg", MIMEType: "image/jpeg", MediaType: "photo", Date: now},
		{AccountID: "a", ChatID: 7, MessageID: 2, FileName: "old.gif", MIMEType: "image/gif", MediaType: "gif", Date: now.Add(-time.Minute)},
		{AccountID: "a", ChatID: 8, MessageID: 9, FileName: "other.mp4", MIMEType: "video/mp4", MediaType: "video", Date: now.Add(time.Hour)},
	}
	if err := s.UpsertMedia(ctx, items); err != nil {
		t.Fatal(err)
	}
	got, err := s.PreviewContext(ctx, "a", 7, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got.Current == nil || got.Current.MessageID != 3 || got.Previous == nil || got.Previous.MessageID != 5 || got.Next == nil || got.Next.MessageID != 2 {
		t.Fatalf("context=%+v", got)
	}
	if _, err := s.PreviewContext(ctx, "a", 7, 4); err == nil {
		t.Fatal("non-visual media unexpectedly has preview context")
	}
}

func TestSearchMediaGlobalUsesLiteralSubstringAcrossChats(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	now := time.Now().UTC()
	if err := s.UpsertChats(ctx, []Chat{
		{AccountID: "a", ID: 7, Kind: "channel", Title: "电影频道", Username: "movies"},
		{AccountID: "a", ID: 8, Kind: "group", Title: "备份群"},
	}); err != nil {
		t.Fatal(err)
	}
	items := []Media{
		// % 与 _ 是 LIKE 通配符、也是 FTS5 查询语法字符，必须按字面量命中。
		{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "100%真实.mp4", Caption: "普通内容", MediaType: "video", MIMEType: "video/mp4", Date: now},
		{AccountID: "a", ChatID: 7, MessageID: 2, FileName: "100XYZ真实.mp4", Caption: "通配符对照", MediaType: "video", MIMEType: "video/mp4", Date: now.Add(-time.Minute)},
		{AccountID: "a", ChatID: 8, MessageID: 3, FileName: "other.mp4", Caption: "美人猎色1994", MediaType: "video", MIMEType: "video/mp4", Date: now.Add(-2 * time.Minute)},
		// 另一账号的同名文件，必须被账号边界挡住。
		{AccountID: "b", ChatID: 9, MessageID: 4, FileName: "100%真实.mp4", MediaType: "video", MIMEType: "video/mp4", Date: now},
	}
	if err := s.UpsertMedia(ctx, items); err != nil {
		t.Fatal(err)
	}

	// 字面量百分号：只命中真实带 % 的那一条，不把 % 当通配。
	hits, err := s.SearchMediaGlobal(ctx, "a", "100%真", 10)
	if err != nil {
		t.Fatalf("query with LIKE metacharacter failed: %v", err)
	}
	if len(hits) != 1 || hits[0].MessageID != 1 {
		t.Fatalf("literal percent query = %+v", hits)
	}
	if hits[0].ChatTitle != "电影频道" {
		t.Fatalf("global hit must join chat title, got %+v", hits[0])
	}
	if hits[0].AccountID != "a" || hits[0].ChatID != 7 {
		t.Fatalf("global hit lost its origin: %+v", hits[0])
	}
	// 字面量下划线：不应把 100XYZ 当成 100_ 通配命中。
	if hits, err = s.SearchMediaGlobal(ctx, "a", "100_真", 10); err != nil {
		t.Fatalf("query with underscore failed: %v", err)
	} else if len(hits) != 0 {
		t.Fatalf("underscore must stay literal, got %+v", hits)
	}
	// 跨会话：与会话内检索不同，全局搜索不受单个 chat_id 约束。
	if hits, err = s.SearchMediaGlobal(ctx, "a", "猎色", 10); err != nil {
		t.Fatal(err)
	} else if len(hits) != 1 || hits[0].ChatID != 8 || hits[0].ChatTitle != "备份群" {
		t.Fatalf("cross-chat query = %+v", hits)
	}
	// 账号隔离。
	if hits, err = s.SearchMediaGlobal(ctx, "b", "100%真", 10); err != nil {
		t.Fatal(err)
	} else if len(hits) != 1 || hits[0].AccountID != "b" {
		t.Fatalf("account scoping = %+v", hits)
	}
	// 空查询直接返回空切片，不发起 SQL。
	if hits, err = s.SearchMediaGlobal(ctx, "a", "   ", 10); err != nil {
		t.Fatal(err)
	} else if len(hits) != 0 {
		t.Fatalf("blank query = %+v", hits)
	}
	// limit 夹紧：超过上限回落默认值，避免出现全表扫描。
	if hits, err = s.SearchMediaGlobal(ctx, "a", "真实", 9999); err != nil {
		t.Fatal(err)
	} else if len(hits) != 2 {
		t.Fatalf("over-limit query should fall back to default cap, got %d", len(hits))
	}
	if hits, err = s.SearchMediaGlobal(ctx, "a", "真实", 1); err != nil {
		t.Fatal(err)
	} else if len(hits) != 1 {
		t.Fatalf("explicit limit not honored, got %d", len(hits))
	}
	// 结果按时间倒序，最新的一条排在最前。
	if hits, err = s.SearchMediaGlobal(ctx, "a", "真实", 10); err != nil {
		t.Fatal(err)
	} else if hits[0].MessageID != 1 {
		t.Fatalf("results must be ordered by date desc, got %+v", hits)
	}
	// 危险字符不得让语句报错：引号、星号、连字符都是 FTS5 的查询语法。
	for _, q := range []string{`"`, `'`, `*`, `-`, `--`, `(`} {
		if _, err := s.SearchMediaGlobal(ctx, "a", q, 10); err != nil {
			t.Fatalf("query %q must not raise a syntax error: %v", q, err)
		}
	}
}
