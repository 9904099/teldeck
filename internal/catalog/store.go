package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Chat struct {
	AccountID  string    `json:"account_id"`
	ID         int64     `json:"id"`
	AccessHash int64     `json:"access_hash,omitempty"`
	Kind       string    `json:"kind"`
	Title      string    `json:"title"`
	Username   string    `json:"username,omitempty"`
	Archived   bool      `json:"archived"`
	Forum      bool      `json:"forum"`
	UpdatedAt  time.Time `json:"updated_at"`
}
type ChatQuery struct {
	AccountID, Query, Kind string
	Archived               *bool
}

type Media struct {
	AccountID     string    `json:"account_id"`
	ChatID        int64     `json:"chat_id"`
	ChatTitle     string    `json:"chat_title,omitempty"`
	MessageID     int64     `json:"message_id"`
	TopicID       int64     `json:"topic_id,omitempty"`
	SenderID      int64     `json:"sender_id,omitempty"`
	FileName      string    `json:"file_name"`
	Caption       string    `json:"caption,omitempty"`
	MIMEType      string    `json:"mime_type"`
	MediaType     string    `json:"media_type"`
	Size          int64     `json:"size"`
	Date          time.Time `json:"date"`
	LocationType  string    `json:"-"`
	FileID        int64     `json:"-"`
	AccessHash    int64     `json:"-"`
	FileReference []byte    `json:"-"`
	ThumbSize     string    `json:"-"`
	DCID          int       `json:"-"`
	Selected      bool      `json:"selected"`
	Downloaded    bool      `json:"downloaded"`
}
type MediaRef struct {
	ChatID    int64 `json:"chat_id"`
	MessageID int64 `json:"message_id"`
}
type MediaQuery struct {
	AccountID        string
	ChatID           int64
	ChatIDs          []int64
	TopicID          int64
	Query            string
	Types            []string
	MinSize, MaxSize int64
	DateFrom, DateTo time.Time
	Selected         *bool
	Downloaded       *bool
	Sort, SortDir    string
	Offset, Limit    int
}

type MediaPreviewContext struct {
	Current  *Media `json:"current"`
	Previous *Media `json:"previous"`
	Next     *Media `json:"next"`
}

var ErrMediaPreviewNotFound = errors.New("media preview not found")

type Message struct {
	AccountID  string    `json:"account_id"`
	ChatID     int64     `json:"chat_id"`
	ID         int64     `json:"id"`
	TopicID    int64     `json:"topic_id,omitempty"`
	SenderID   int64     `json:"sender_id,omitempty"`
	SenderName string    `json:"sender_name,omitempty"`
	Text       string    `json:"text,omitempty"`
	Date       time.Time `json:"date"`
	Outgoing   bool      `json:"outgoing"`
	Media      *Media    `json:"media,omitempty"`
}

type MessageQuery struct {
	AccountID  string
	ChatID     int64
	TopicID    int64
	Query      string
	MediaOnly  bool
	Downloaded *bool
	Offset     int
	Limit      int
}

type Topic struct {
	AccountID   string `json:"account_id"`
	ChatID      int64  `json:"chat_id"`
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Closed      bool   `json:"closed"`
	Pinned      bool   `json:"pinned"`
	UnreadCount int    `json:"unread_count"`
}

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;
CREATE TABLE IF NOT EXISTS chats(account_id TEXT NOT NULL,id INTEGER NOT NULL,access_hash INTEGER NOT NULL DEFAULT 0,kind TEXT NOT NULL,title TEXT NOT NULL,username TEXT NOT NULL DEFAULT '',archived INTEGER NOT NULL DEFAULT 0,updated_at TEXT NOT NULL,PRIMARY KEY(account_id,id));
CREATE TABLE IF NOT EXISTS media(account_id TEXT NOT NULL,chat_id INTEGER NOT NULL,message_id INTEGER NOT NULL,topic_id INTEGER NOT NULL DEFAULT 0,sender_id INTEGER NOT NULL DEFAULT 0,file_name TEXT NOT NULL,caption TEXT NOT NULL DEFAULT '',mime_type TEXT NOT NULL,media_type TEXT NOT NULL,size INTEGER NOT NULL,date TEXT NOT NULL,location_type TEXT NOT NULL,file_id INTEGER NOT NULL,access_hash INTEGER NOT NULL DEFAULT 0,file_reference BLOB,thumb_size TEXT NOT NULL DEFAULT '',dc_id INTEGER NOT NULL DEFAULT 0,selected INTEGER NOT NULL DEFAULT 0,downloaded INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(account_id,chat_id,message_id));
CREATE TABLE IF NOT EXISTS messages(account_id TEXT NOT NULL,chat_id INTEGER NOT NULL,id INTEGER NOT NULL,topic_id INTEGER NOT NULL DEFAULT 0,sender_id INTEGER NOT NULL DEFAULT 0,sender_name TEXT NOT NULL DEFAULT '',text TEXT NOT NULL DEFAULT '',date TEXT NOT NULL,outgoing INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(account_id,chat_id,id));
CREATE TABLE IF NOT EXISTS topics(account_id TEXT NOT NULL,chat_id INTEGER NOT NULL,id INTEGER NOT NULL,title TEXT NOT NULL,closed INTEGER NOT NULL DEFAULT 0,pinned INTEGER NOT NULL DEFAULT 0,unread_count INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(account_id,chat_id,id));
CREATE INDEX IF NOT EXISTS messages_timeline_idx ON messages(account_id,chat_id,topic_id,date,id);
CREATE INDEX IF NOT EXISTS messages_chat_timeline_idx ON messages(account_id,chat_id,date,id);
CREATE INDEX IF NOT EXISTS media_filter_idx ON media(account_id,chat_id,media_type,date,size);
CREATE INDEX IF NOT EXISTS media_preview_idx ON media(account_id,chat_id,date,message_id);
CREATE VIRTUAL TABLE IF NOT EXISTS media_fts USING fts5(account_id UNINDEXED, chat_id UNINDEXED, message_id UNINDEXED, file_name, caption, tokenize='unicode61');
CREATE TABLE IF NOT EXISTS scan_cursors(account_id TEXT NOT NULL,chat_id INTEGER NOT NULL,message_id INTEGER NOT NULL DEFAULT 0,updated_at TEXT NOT NULL,PRIMARY KEY(account_id,chat_id));`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`ALTER TABLE chats ADD COLUMN forum INTEGER NOT NULL DEFAULT 0`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}
func (s *Store) Close() error { return s.db.Close() }
func (s *Store) UpsertChats(ctx context.Context, chats []Chat) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO chats(account_id,id,access_hash,kind,title,username,archived,forum,updated_at) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(account_id,id) DO UPDATE SET access_hash=excluded.access_hash,kind=excluded.kind,title=excluded.title,username=excluded.username,archived=excluded.archived,forum=excluded.forum,updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range chats {
		if c.UpdatedAt.IsZero() {
			c.UpdatedAt = time.Now().UTC()
		}
		if _, err = stmt.ExecContext(ctx, c.AccountID, c.ID, c.AccessHash, c.Kind, c.Title, c.Username, c.Archived, c.Forum, c.UpdatedAt.Format(time.RFC3339Nano)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *Store) ListChats(ctx context.Context, q ChatQuery) ([]Chat, error) {
	where := []string{"account_id = ?"}
	args := []any{q.AccountID}
	if q.Query != "" {
		where = append(where, "(title LIKE ? OR username LIKE ?)")
		v := "%" + q.Query + "%"
		args = append(args, v, v)
	}
	if q.Kind != "" {
		where = append(where, "kind = ?")
		args = append(args, q.Kind)
	}
	if q.Archived != nil {
		where = append(where, "archived = ?")
		args = append(args, *q.Archived)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT account_id,id,access_hash,kind,title,username,archived,forum,updated_at FROM chats WHERE `+strings.Join(where, " AND ")+` ORDER BY archived,title COLLATE NOCASE`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Chat{}
	for rows.Next() {
		var c Chat
		var updated string
		if err := rows.Scan(&c.AccountID, &c.ID, &c.AccessHash, &c.Kind, &c.Title, &c.Username, &c.Archived, &c.Forum, &updated); err != nil {
			return nil, err
		}
		c.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
		out = append(out, c)
	}
	return out, rows.Err()
}
func (s *Store) GetChat(ctx context.Context, accountID string, id int64) (Chat, error) {
	var c Chat
	var updated string
	err := s.db.QueryRowContext(ctx, `SELECT account_id,id,access_hash,kind,title,username,archived,forum,updated_at FROM chats WHERE account_id=? AND id=?`, accountID, id).Scan(&c.AccountID, &c.ID, &c.AccessHash, &c.Kind, &c.Title, &c.Username, &c.Archived, &c.Forum, &updated)
	if err == nil {
		c.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	}
	return c, err
}
func (s *Store) UpsertMedia(ctx context.Context, items []Media) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO media(account_id,chat_id,message_id,topic_id,sender_id,file_name,caption,mime_type,media_type,size,date,location_type,file_id,access_hash,file_reference,thumb_size,dc_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(account_id,chat_id,message_id) DO UPDATE SET topic_id=excluded.topic_id,sender_id=excluded.sender_id,file_name=excluded.file_name,caption=excluded.caption,mime_type=excluded.mime_type,media_type=excluded.media_type,size=excluded.size,date=excluded.date,location_type=excluded.location_type,file_id=excluded.file_id,access_hash=excluded.access_hash,file_reference=excluded.file_reference,thumb_size=excluded.thumb_size,dc_id=excluded.dc_id`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	type mediaKey struct {
		accountID string
		chatID    int64
		messageID int64
	}
	lastIndex := make(map[mediaKey]int, len(items))
	for i, m := range items {
		lastIndex[mediaKey{m.AccountID, m.ChatID, m.MessageID}] = i
	}
	deduped := make([]Media, 0, len(items))
	for i, m := range items {
		if lastIndex[mediaKey{m.AccountID, m.ChatID, m.MessageID}] == i {
			deduped = append(deduped, m)
		}
	}
	items = deduped
	// Reserve the WAL writer before reading old text. A deferred read snapshot
	// cannot upgrade after another Store commits (SQLITE_BUSY_SNAPSHOT), even
	// with busy_timeout. This zero-row write acquires the reservation without
	// modifying data or FTS, and lets busy_timeout handle competing writers.
	if len(items) > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE media SET message_id=message_id WHERE 0`); err != nil {
			return err
		}
	}
	currentText, err := tx.PrepareContext(ctx, `SELECT file_name,caption FROM media WHERE account_id=? AND chat_id=? AND message_id=?`)
	if err != nil {
		return err
	}
	defer currentText.Close()
	changedText := make([]bool, len(items))
	placeholders := make([]string, 0, len(items))
	deleteArgs := make([]any, 0, len(items)*3)
	for i, m := range items {
		var fileName, caption string
		err := currentText.QueryRowContext(ctx, m.AccountID, m.ChatID, m.MessageID).Scan(&fileName, &caption)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		changedText[i] = err == sql.ErrNoRows || fileName != m.FileName || caption != m.Caption
		if changedText[i] {
			placeholders = append(placeholders, "(?,?,?)")
			deleteArgs = append(deleteArgs, m.AccountID, m.ChatID, m.MessageID)
		}
	}
	// Keep one FTS scan for the changed subset; source refreshes need no FTS writes.
	if len(placeholders) > 0 {
		if _, err = tx.ExecContext(ctx, `DELETE FROM media_fts WHERE (account_id,chat_id,message_id) IN (`+strings.Join(placeholders, ",")+`)`, deleteArgs...); err != nil {
			return err
		}
	}
	for i, m := range items {
		if _, err = stmt.ExecContext(ctx, m.AccountID, m.ChatID, m.MessageID, m.TopicID, m.SenderID, m.FileName, m.Caption, m.MIMEType, m.MediaType, m.Size, m.Date.UTC().Format(time.RFC3339Nano), m.LocationType, m.FileID, m.AccessHash, m.FileReference, m.ThumbSize, m.DCID); err != nil {
			return err
		}
		if changedText[i] {
			if _, err = tx.ExecContext(ctx, `INSERT INTO media_fts(account_id,chat_id,message_id,file_name,caption) VALUES(?,?,?,?,?)`, m.AccountID, m.ChatID, m.MessageID, m.FileName, m.Caption); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) UpsertMessages(ctx context.Context, items []Message) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO messages(account_id,chat_id,id,topic_id,sender_id,sender_name,text,date,outgoing) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(account_id,chat_id,id) DO UPDATE SET topic_id=excluded.topic_id,sender_id=excluded.sender_id,sender_name=excluded.sender_name,text=excluded.text,date=excluded.date,outgoing=excluded.outgoing`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, m := range items {
		if _, err = stmt.ExecContext(ctx, m.AccountID, m.ChatID, m.ID, m.TopicID, m.SenderID, m.SenderName, m.Text, m.Date.UTC().Format(time.RFC3339Nano), m.Outgoing); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) UpsertTopics(ctx context.Context, topics []Topic) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO topics(account_id,chat_id,id,title,closed,pinned,unread_count) VALUES(?,?,?,?,?,?,?) ON CONFLICT(account_id,chat_id,id) DO UPDATE SET title=excluded.title,closed=excluded.closed,pinned=excluded.pinned,unread_count=excluded.unread_count`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, topic := range topics {
		if _, err := stmt.ExecContext(ctx, topic.AccountID, topic.ChatID, topic.ID, topic.Title, topic.Closed, topic.Pinned, topic.UnreadCount); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListTopics(ctx context.Context, accountID string, chatID int64) ([]Topic, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT account_id,chat_id,id,title,closed,pinned,unread_count FROM topics WHERE account_id=? AND chat_id=? ORDER BY pinned DESC,id`, accountID, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Topic{}
	for rows.Next() {
		var topic Topic
		if err := rows.Scan(&topic.AccountID, &topic.ChatID, &topic.ID, &topic.Title, &topic.Closed, &topic.Pinned, &topic.UnreadCount); err != nil {
			return nil, err
		}
		items = append(items, topic)
	}
	return items, rows.Err()
}

func (s *Store) ListMessages(ctx context.Context, q MessageQuery) ([]Message, int, error) {
	where := `account_id=? AND chat_id=?`
	args := []any{q.AccountID, q.ChatID}
	if q.TopicID != 0 {
		where += ` AND topic_id=?`
		args = append(args, q.TopicID)
	}
	if kw := strings.TrimSpace(q.Query); kw != "" {
		v := "%" + escapeLike(kw) + "%"
		where += ` AND (text LIKE ? ESCAPE '\' OR EXISTS (SELECT 1 FROM media md WHERE md.account_id=messages.account_id AND md.chat_id=messages.chat_id AND md.message_id=messages.id AND (md.file_name LIKE ? ESCAPE '\' OR md.caption LIKE ? ESCAPE '\')))`
		args = append(args, v, v, v)
	}
	if q.MediaOnly && q.Downloaded != nil {
		where += ` AND EXISTS (SELECT 1 FROM media md WHERE md.account_id=messages.account_id AND md.chat_id=messages.chat_id AND md.message_id=messages.id AND md.downloaded=?)`
		args = append(args, *q.Downloaded)
	} else if q.MediaOnly {
		where += ` AND EXISTS (SELECT 1 FROM media md WHERE md.account_id=messages.account_id AND md.chat_id=messages.chat_id AND md.message_id=messages.id)`
	} else if q.Downloaded != nil {
		if !*q.Downloaded {
			where += ` AND NOT EXISTS (SELECT 1 FROM media md WHERE md.account_id=messages.account_id AND md.chat_id=messages.chat_id AND md.message_id=messages.id AND md.downloaded=1)`
		} else {
			where += ` AND EXISTS (SELECT 1 FROM media md WHERE md.account_id=messages.account_id AND md.chat_id=messages.chat_id AND md.message_id=messages.id AND md.downloaded=1)`
		}
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM messages WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := q.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.QueryContext(ctx, `SELECT account_id,chat_id,id,topic_id,sender_id,sender_name,text,date,outgoing FROM (SELECT account_id,chat_id,id,topic_id,sender_id,sender_name,text,date,outgoing FROM messages WHERE `+where+` ORDER BY date DESC,id DESC LIMIT ? OFFSET ?) ORDER BY date,id`, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	items := []Message{}
	for rows.Next() {
		var m Message
		var date string
		if err := rows.Scan(&m.AccountID, &m.ChatID, &m.ID, &m.TopicID, &m.SenderID, &m.SenderName, &m.Text, &date, &m.Outgoing); err != nil {
			rows.Close()
			return nil, 0, err
		}
		m.Date, _ = time.Parse(time.RFC3339Nano, date)
		items = append(items, m)
	}
	if err := rows.Close(); err != nil {
		return nil, 0, err
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(items) == 0 {
		return items, total, nil
	}
	placeholders := make([]string, len(items))
	mediaArgs := make([]any, 0, len(items)+2)
	mediaArgs = append(mediaArgs, q.AccountID, q.ChatID)
	messageIndex := make(map[int64]int, len(items))
	for i, item := range items {
		placeholders[i] = "?"
		mediaArgs = append(mediaArgs, item.ID)
		messageIndex[item.ID] = i
	}
	mediaRows, err := s.db.QueryContext(ctx, "SELECT "+mediaColumns+" FROM media WHERE account_id=? AND chat_id=? AND message_id IN ("+strings.Join(placeholders, ",")+")", mediaArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer mediaRows.Close()
	for mediaRows.Next() {
		media, err := scanMedia(mediaRows)
		if err != nil {
			return nil, 0, err
		}
		items[messageIndex[media.MessageID]].Media = &media
	}
	return items, total, mediaRows.Err()
}

func buildMediaWhere(q MediaQuery) (string, []any) {
	w := []string{"account_id = ?"}
	a := []any{q.AccountID}
	if len(q.ChatIDs) > 0 {
		p := make([]string, len(q.ChatIDs))
		for i, cid := range q.ChatIDs {
			p[i] = "?"
			a = append(a, cid)
		}
		w = append(w, "chat_id IN ("+strings.Join(p, ",")+")")
	} else if q.ChatID != 0 {
		w = append(w, "chat_id = ?")
		a = append(a, q.ChatID)
	}
	if q.TopicID != 0 {
		w = append(w, "topic_id = ?")
		a = append(a, q.TopicID)
	}
	if query := strings.TrimSpace(q.Query); query != "" {
		w = append(w, `(file_name LIKE ? ESCAPE '\' OR caption LIKE ? ESCAPE '\')`)
		v := "%" + escapeLike(query) + "%"
		a = append(a, v, v)
	}
	if len(q.Types) > 0 {
		p := make([]string, len(q.Types))
		for i, v := range q.Types {
			p[i] = "?"
			a = append(a, v)
		}
		w = append(w, "media_type IN ("+strings.Join(p, ",")+")")
	}
	if q.MinSize > 0 {
		w = append(w, "size >= ?")
		a = append(a, q.MinSize)
	}
	if q.MaxSize > 0 {
		w = append(w, "size <= ?")
		a = append(a, q.MaxSize)
	}
	if !q.DateFrom.IsZero() {
		w = append(w, "date >= ?")
		a = append(a, q.DateFrom.UTC().Format(time.RFC3339Nano))
	}
	if !q.DateTo.IsZero() {
		w = append(w, "date <= ?")
		a = append(a, q.DateTo.UTC().Format(time.RFC3339Nano))
	}
	if q.Selected != nil {
		w = append(w, "selected = ?")
		a = append(a, *q.Selected)
	}
	if q.Downloaded != nil {
		w = append(w, "downloaded = ?")
		a = append(a, *q.Downloaded)
	}
	return strings.Join(w, " AND "), a
}

// mediaSortColumns 是排序键到数据库列的白名单映射。
// 只允许映射内出现的键参与 ORDER BY，任何未登记的键回退到 date，
// 避免把用户输入直接拼进 SQL。
var mediaSortColumns = map[string]string{
	"name": "file_name",
	"type": "media_type",
	"size": "size",
	"date": "date",
}

// buildMediaOrder 生成 ORDER BY 子句正文（不含 "ORDER BY" 前缀）。
// 未知或空排序键回退为 date；方向仅接受 asc，其余一律 desc。
// 末尾附加 message_id 作为稳定次序，避免同值行在分页之间跳动。
func buildMediaOrder(q MediaQuery) string {
	column, ok := mediaSortColumns[strings.ToLower(strings.TrimSpace(q.Sort))]
	if !ok {
		column = "date"
	}
	descending := !strings.EqualFold(strings.TrimSpace(q.SortDir), "asc")
	direction := "DESC"
	tieBreak := "DESC"
	if !descending {
		direction = "ASC"
		tieBreak = "ASC"
	}
	return column + " " + direction + ", message_id " + tieBreak
}

func escapeLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

const mediaColumns = `account_id,chat_id,message_id,topic_id,sender_id,file_name,caption,mime_type,media_type,size,date,location_type,file_id,access_hash,file_reference,thumb_size,dc_id,selected,downloaded`

func scanMedia(row interface{ Scan(...any) error }) (Media, error) {
	var m Media
	var date string
	err := row.Scan(&m.AccountID, &m.ChatID, &m.MessageID, &m.TopicID, &m.SenderID, &m.FileName, &m.Caption, &m.MIMEType, &m.MediaType, &m.Size, &date, &m.LocationType, &m.FileID, &m.AccessHash, &m.FileReference, &m.ThumbSize, &m.DCID, &m.Selected, &m.Downloaded)
	if err == nil {
		m.Date, _ = time.Parse(time.RFC3339Nano, date)
	}
	return m, err
}
func (s *Store) SearchMedia(ctx context.Context, q MediaQuery) ([]Media, int, error) {
	where, args := buildMediaWhere(q)
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM media WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := q.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	queryArgs := append(append([]any{}, args...), limit, q.Offset)
	rows, err := s.db.QueryContext(ctx, "SELECT "+mediaColumns+" FROM media WHERE "+where+" ORDER BY "+buildMediaOrder(q)+" LIMIT ? OFFSET ?", queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Media{}
	for rows.Next() {
		m, err := scanMedia(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	s.fillMediaChatTitles(ctx, q.AccountID, out)
	return out, total, nil
}

func (s *Store) fillMediaChatTitles(ctx context.Context, accountID string, items []Media) {
	if len(items) == 0 {
		return
	}
	seen := make(map[int64]struct{}, len(items))
	placeholders := make([]string, 0, len(items))
	args := make([]any, 0, len(items)+1)
	args = append(args, accountID)
	for _, item := range items {
		if _, ok := seen[item.ChatID]; !ok {
			seen[item.ChatID] = struct{}{}
			placeholders = append(placeholders, "?")
			args = append(args, item.ChatID)
		}
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id, title FROM chats WHERE account_id=? AND id IN ("+strings.Join(placeholders, ",")+")", args...)
	if err != nil {
		return
	}
	defer rows.Close()
	titles := make(map[int64]string, len(seen))
	for rows.Next() {
		var id int64
		var title string
		if rows.Scan(&id, &title) == nil {
			titles[id] = title
		}
	}
	for i := range items {
		items[i].ChatTitle = titles[items[i].ChatID]
	}
}

// GlobalMediaHit 是全局搜索返回的一条媒体命中，附带所属会话标题，便于前端直接展示。
type GlobalMediaHit struct {
	AccountID string    `json:"account_id"`
	ChatID    int64     `json:"chat_id"`
	ChatTitle string    `json:"chat_title"`
	MessageID int64     `json:"message_id"`
	FileName  string    `json:"file_name"`
	MediaType string    `json:"media_type"`
	Size      int64     `json:"size"`
	Date      time.Time `json:"date"`
}

// SearchMediaGlobal 跨该账号的全部会话检索媒体，供顶栏全局搜索使用。
//
// 这里刻意不使用 media_fts：FTS5 会把用户输入里的引号、星号、连字符当成查询语法，
// 输入过程中会直接抛语法错误；而顶栏搜索是逐字符即时触发的，必须容错。
// 因此沿用与 SearchMedia 一致的 LIKE + escapeLike 语义，代价是全表扫描，
// 但结果集被 LIMIT 收紧，且 media_filter_idx 已覆盖 account_id 前缀。
func (s *Store) SearchMediaGlobal(ctx context.Context, accountID, query string, limit int) ([]GlobalMediaHit, error) {
	if strings.TrimSpace(query) == "" {
		return []GlobalMediaHit{}, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 8
	}
	v := "%" + escapeLike(query) + "%"
	rows, err := s.db.QueryContext(ctx,
		`SELECT m.account_id, m.chat_id, m.message_id, m.file_name, m.media_type, m.size, m.date, COALESCE(c.title, '')
		   FROM media m
		   LEFT JOIN chats c ON c.account_id = m.account_id AND c.id = m.chat_id
		  WHERE m.account_id = ? AND (m.file_name LIKE ? ESCAPE '\' OR m.caption LIKE ? ESCAPE '\')
		  ORDER BY m.date DESC
		  LIMIT ?`, accountID, v, v, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GlobalMediaHit{}
	for rows.Next() {
		var h GlobalMediaHit
		var date string
		if err := rows.Scan(&h.AccountID, &h.ChatID, &h.MessageID, &h.FileName, &h.MediaType, &h.Size, &date, &h.ChatTitle); err != nil {
			return nil, err
		}
		h.Date, _ = time.Parse(time.RFC3339Nano, date)
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) GetMedia(ctx context.Context, accountID string, chatID, messageID int64) (Media, error) {
	return scanMedia(s.db.QueryRowContext(ctx, "SELECT "+mediaColumns+" FROM media WHERE account_id=? AND chat_id=? AND message_id=?", accountID, chatID, messageID))
}
func (s *Store) SetSelected(ctx context.Context, accountID string, chatID, messageID int64, selected bool) error {
	r, err := s.db.ExecContext(ctx, `UPDATE media SET selected=? WHERE account_id=? AND chat_id=? AND message_id=?`, selected, accountID, chatID, messageID)
	if err != nil {
		return err
	}
	n, _ := r.RowsAffected()
	if n != 1 {
		return fmt.Errorf("media not found")
	}
	return nil
}

func (s *Store) SetDownloaded(ctx context.Context, accountID string, chatID, messageID int64, downloaded bool) error {
	r, err := s.db.ExecContext(ctx, `UPDATE media SET downloaded=? WHERE account_id=? AND chat_id=? AND message_id=?`, downloaded, accountID, chatID, messageID)
	if err != nil {
		return err
	}
	n, _ := r.RowsAffected()
	if n != 1 {
		return fmt.Errorf("media not found")
	}
	return nil
}

func (s *Store) SetSelectedMany(ctx context.Context, accountID string, chatID int64, messageIDs []int64, selected bool) (int64, error) {
	if len(messageIDs) == 0 || len(messageIDs) > 500 {
		return 0, fmt.Errorf("message_ids must contain 1 to 500 items")
	}
	placeholders := make([]string, len(messageIDs))
	args := make([]any, 0, len(messageIDs)+3)
	args = append(args, selected, accountID, chatID)
	seen := make(map[int64]struct{}, len(messageIDs))
	for i, messageID := range messageIDs {
		if messageID <= 0 {
			return 0, fmt.Errorf("message_ids must be positive")
		}
		if _, exists := seen[messageID]; exists {
			return 0, fmt.Errorf("message_ids must be unique")
		}
		seen[messageID] = struct{}{}
		placeholders[i] = "?"
		args = append(args, messageID)
	}
	r, err := s.db.ExecContext(ctx, `UPDATE media SET selected=? WHERE account_id=? AND chat_id=? AND message_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// SelectedSummary returns how many media are selected in a chat (across all
// pages and filters) and their combined size.
func (s *Store) SelectedSummary(ctx context.Context, accountID string, chatID int64) (int64, int64, error) {
	var count, size int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(size),0) FROM media WHERE account_id=? AND chat_id=? AND selected=1`, accountID, chatID).Scan(&count, &size)
	return count, size, err
}

func (s *Store) ListSelected(ctx context.Context, accountID string, chatID int64) ([]Media, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+mediaColumns+" FROM media WHERE account_id=? AND chat_id=? AND selected=1 ORDER BY date DESC,message_id DESC", accountID, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Media{}
	for rows.Next() {
		item, err := scanMedia(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.fillMediaChatTitles(ctx, accountID, items)
	return items, nil
}

func (s *Store) SetSelectedRefs(ctx context.Context, accountID string, refs []MediaRef, selected bool) (int64, error) {
	if len(refs) == 0 || len(refs) > 500 {
		return 0, fmt.Errorf("items must contain 1 to 500 media references")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `UPDATE media SET selected=? WHERE account_id=? AND chat_id=? AND message_id=?`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	seen := make(map[MediaRef]struct{}, len(refs))
	var updated int64
	for _, ref := range refs {
		if ref.ChatID == 0 || ref.MessageID <= 0 {
			return 0, fmt.Errorf("invalid media reference")
		}
		if _, dup := seen[ref]; dup {
			continue
		}
		seen[ref] = struct{}{}
		res, execErr := stmt.ExecContext(ctx, selected, accountID, ref.ChatID, ref.MessageID)
		if execErr != nil {
			return 0, execErr
		}
		n, _ := res.RowsAffected()
		updated += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return updated, nil
}

func (s *Store) SelectedSummaryChats(ctx context.Context, accountID string, chatIDs []int64) (int64, int64, error) {
	where := "account_id=? AND selected=1"
	args := []any{accountID}
	if len(chatIDs) > 0 {
		p := make([]string, len(chatIDs))
		for i, cid := range chatIDs {
			p[i] = "?"
			args = append(args, cid)
		}
		where += " AND chat_id IN (" + strings.Join(p, ",") + ")"
	}
	var count, size int64
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(size),0) FROM media WHERE "+where, args...).Scan(&count, &size)
	return count, size, err
}

func (s *Store) ListSelectedChats(ctx context.Context, accountID string, chatIDs []int64) ([]Media, error) {
	where := "account_id=? AND selected=1"
	args := []any{accountID}
	if len(chatIDs) > 0 {
		p := make([]string, len(chatIDs))
		for i, cid := range chatIDs {
			p[i] = "?"
			args = append(args, cid)
		}
		where += " AND chat_id IN (" + strings.Join(p, ",") + ")"
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+mediaColumns+" FROM media WHERE "+where+" ORDER BY date DESC,message_id DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Media{}
	for rows.Next() {
		item, scanErr := scanMedia(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.fillMediaChatTitles(ctx, accountID, items)
	return items, nil
}
func (s *Store) SelectMatching(ctx context.Context, q MediaQuery, selected bool) (int64, error) {
	where, args := buildMediaWhere(q)
	args = append([]any{selected}, args...)
	r, err := s.db.ExecContext(ctx, "UPDATE media SET selected=? WHERE "+where, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

const previewableMediaWhere = `(mime_type LIKE 'image/%' OR mime_type LIKE 'video/%' OR media_type IN ('photo','sticker','video','round_video','gif'))`

func (s *Store) PreviewContext(ctx context.Context, accountID string, chatID, messageID int64) (MediaPreviewContext, error) {
	current, err := s.GetMedia(ctx, accountID, chatID, messageID)
	if err != nil {
		if err == sql.ErrNoRows {
			return MediaPreviewContext{}, ErrMediaPreviewNotFound
		}
		return MediaPreviewContext{}, err
	}
	visual := strings.HasPrefix(current.MIMEType, "image/") || strings.HasPrefix(current.MIMEType, "video/") || current.MediaType == "photo" || current.MediaType == "sticker" || current.MediaType == "video" || current.MediaType == "round_video" || current.MediaType == "gif"
	if !visual {
		return MediaPreviewContext{}, ErrMediaPreviewNotFound
	}
	result := MediaPreviewContext{Current: &current}
	date := current.Date.Format(time.RFC3339Nano)
	previousQuery := "SELECT " + mediaColumns + " FROM media WHERE account_id=? AND chat_id=? AND " + previewableMediaWhere + " AND (date>? OR (date=? AND message_id>?)) ORDER BY date ASC,message_id ASC LIMIT 1"
	if previous, scanErr := scanMedia(s.db.QueryRowContext(ctx, previousQuery, accountID, chatID, date, date, current.MessageID)); scanErr == nil {
		result.Previous = &previous
	} else if scanErr != sql.ErrNoRows {
		return MediaPreviewContext{}, scanErr
	}
	nextQuery := "SELECT " + mediaColumns + " FROM media WHERE account_id=? AND chat_id=? AND " + previewableMediaWhere + " AND (date<? OR (date=? AND message_id<?)) ORDER BY date DESC,message_id DESC LIMIT 1"
	if next, scanErr := scanMedia(s.db.QueryRowContext(ctx, nextQuery, accountID, chatID, date, date, current.MessageID)); scanErr == nil {
		result.Next = &next
	} else if scanErr != sql.ErrNoRows {
		return MediaPreviewContext{}, scanErr
	}
	return result, nil
}
func (s *Store) UpdateScanCursor(ctx context.Context, accountID string, chatID, messageID int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO scan_cursors(account_id,chat_id,message_id,updated_at) VALUES(?,?,?,?) ON CONFLICT(account_id,chat_id) DO UPDATE SET message_id=MAX(scan_cursors.message_id,excluded.message_id),updated_at=excluded.updated_at`, accountID, chatID, messageID, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}
func (s *Store) ScanCursor(ctx context.Context, accountID string, chatID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT message_id FROM scan_cursors WHERE account_id=? AND chat_id=?`, accountID, chatID).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}
