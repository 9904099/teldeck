package catalog

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modernc.org/sqlite"
)

// Instrument the real SQLite driver rather than replacing query results with mocks.
type catalogQueryRecorder struct {
	base    sqlite.Driver
	mu      sync.Mutex
	queries []string
}

type catalogRecordingConn struct {
	driver.Conn
	recorder *catalogQueryRecorder
}

func (d *catalogQueryRecorder) Open(name string) (driver.Conn, error) {
	conn, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return &catalogRecordingConn{Conn: conn, recorder: d}, nil
}

func (c *catalogRecordingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.recorder.mu.Lock()
	c.recorder.queries = append(c.recorder.queries, query)
	c.recorder.mu.Unlock()
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

var catalogRecorderID atomic.Uint64

func recordCatalogQueries(t testing.TB, s *Store) *catalogQueryRecorder {
	t.Helper()
	var seq int
	var name, path string
	if err := s.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	recorder := &catalogQueryRecorder{}
	driverName := fmt.Sprintf("catalog-recording-%d", catalogRecorderID.Add(1))
	sql.Register(driverName, recorder)
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s.db = db
	return recorder
}

func TestListMessagesLoadsMediaInBoundedQueries(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	date := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	messages := make([]Message, 220)
	media := []Media{}
	expected := make(map[int64]Media)
	for i := range messages {
		id := int64(i + 1)
		messages[i] = Message{AccountID: "a", ChatID: 7, ID: id, TopicID: id % 2, SenderID: 9, SenderName: "fixture", Text: fmt.Sprintf("text %d", id), Date: date.Add(time.Duration(i/2) * time.Second), Outgoing: id%2 == 0}
		m := Media{AccountID: "a", ChatID: 7, MessageID: id, TopicID: 99, SenderID: 8, FileName: fmt.Sprintf("clip-%d.mp4", id), Caption: "fixture caption", MIMEType: "video/mp4", MediaType: "video", Size: 4096, Date: date, LocationType: "document", FileID: id, AccessHash: 123, FileReference: []byte{1, 2, 3}, ThumbSize: "m", DCID: 2}
		if id%3 != 0 {
			media = append(media, m)
			m.Selected, m.Downloaded = true, true
			expected[id] = m
		}
		// Repeated IDs must not leak media from another account or chat.
		m.AccountID, m.FileName = "b", "other-account.mp4"
		media = append(media, m)
		m.AccountID, m.ChatID, m.FileName = "a", 8, "other-chat.mp4"
		media = append(media, m)
	}
	if err := s.UpsertMessages(ctx, messages); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMedia(ctx, media); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE media SET selected=1,downloaded=1 WHERE account_id='a' AND chat_id=7`); err != nil {
		t.Fatal(err)
	}
	recorder := recordCatalogQueries(t, s)
	items, total, err := s.ListMessages(ctx, MessageQuery{AccountID: "a", ChatID: 7, Offset: 5, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 200 || total != len(messages) {
		t.Fatalf("len=%d total=%d", len(items), total)
	}
	for i, item := range items {
		want := messages[len(messages)-5-len(items)+i]
		if m, ok := expected[want.ID]; ok {
			want.Media = &m
		}
		if !reflect.DeepEqual(item, want) {
			t.Fatalf("message %d: got=%+v media=%+v want=%+v media=%+v", i, item, item.Media, want, want.Media)
		}
	}
	recorder.mu.Lock()
	queries := append([]string(nil), recorder.queries...)
	recorder.mu.Unlock()
	mediaQueries := 0
	for _, query := range queries {
		if strings.Contains(query, "FROM media") {
			mediaQueries++
		}
	}
	if len(queries) > 3 || mediaQueries != 1 {
		t.Fatalf("200-message page used %d SQL reads (%d media reads); want at most 3 reads and 1 bulk media read", len(queries), mediaQueries)
	}
}
