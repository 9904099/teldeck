package catalog

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func explainCatalogPlan(t testing.TB, s *Store, query string, args ...any) string {
	t.Helper()
	rows, err := s.db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(plan, "; ")
}

func TestMessageTimelineUsesIndexBeforeLimit(t *testing.T) {
	s := openTestStore(t)
	for _, tc := range []struct {
		name, where, index string
		args               []any
	}{
		{"conversation", "account_id=? AND chat_id=?", "messages_chat_timeline_idx", []any{"a", 7}},
		{"topic", "account_id=? AND chat_id=? AND topic_id=?", "messages_timeline_idx", []any{"a", 7, 20}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := explainCatalogPlan(t, s, `SELECT account_id,chat_id,id,topic_id,sender_id,sender_name,text,date,outgoing FROM messages WHERE `+tc.where+` ORDER BY date DESC,id DESC LIMIT 100 OFFSET 100`, tc.args...)
			t.Log(plan)
			if strings.Contains(plan, "TEMP B-TREE") || !strings.Contains(plan, tc.index) {
				t.Fatalf("timeline must use ordered index before limiting page: %s", plan)
			}
		})
	}
}

func TestMessageTimelinePaginationKeepsDateIDOrdering(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	date := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := s.UpsertMessages(ctx, []Message{
		{AccountID: "a", ChatID: 7, ID: 1, TopicID: 20, Text: "old", Date: date},
		{AccountID: "a", ChatID: 7, ID: 2, TopicID: 21, Text: "newer", Date: date.Add(time.Second)},
		{AccountID: "a", ChatID: 7, ID: 3, TopicID: 20, Text: "newer tie", Date: date.Add(time.Second)},
		{AccountID: "a", ChatID: 7, ID: 4, TopicID: 20, Text: "newest", Date: date.Add(2 * time.Second)},
		{AccountID: "b", ChatID: 7, ID: 4, Text: "other account", Date: date.Add(time.Hour)},
		{AccountID: "a", ChatID: 8, ID: 4, Text: "other chat", Date: date.Add(time.Hour)},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		topic         int64
		offset, limit int
		ids           []int64
		total         int
	}{
		{"latest", 0, 0, 2, []int64{3, 4}, 4},
		{"older", 0, 2, 2, []int64{1, 2}, 4},
		{"date tie", 0, 1, 2, []int64{2, 3}, 4},
		{"topic", 20, 1, 2, []int64{1, 3}, 3},
		{"negative offset", 0, -1, 2, []int64{3, 4}, 4},
		{"default limit", 0, 0, 0, []int64{1, 2, 3, 4}, 4},
		{"oversize limit", 0, 0, 201, []int64{1, 2, 3, 4}, 4},
		{"empty page", 0, 9, 2, []int64{}, 4},
		{"empty topic", 99, 0, 2, []int64{}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items, total, err := s.ListMessages(ctx, MessageQuery{AccountID: "a", ChatID: 7, TopicID: tc.topic, Offset: tc.offset, Limit: tc.limit})
			if err != nil {
				t.Fatal(err)
			}
			ids := []int64{}
			for _, item := range items {
				ids = append(ids, item.ID)
				if item.AccountID != "a" || item.ChatID != 7 || item.Media != nil {
					t.Fatalf("unexpected message: %+v", item)
				}
			}
			if items == nil || total != tc.total || !reflect.DeepEqual(ids, tc.ids) {
				t.Fatalf("ids=%v total=%d; want ids=%v total=%d", ids, total, tc.ids, tc.total)
			}
		})
	}
}
