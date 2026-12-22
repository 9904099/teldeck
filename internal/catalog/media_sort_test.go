package catalog

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// seedSortMedia 写入三组媒体：名称、类型、大小、日期互不同序，
// 便于同一份数据上区分各排序键是否真的生效。
func seedSortMedia(t *testing.T, s *Store, chatID int64) {
	t.Helper()
	base := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	items := []Media{
		{AccountID: "a", ChatID: chatID, MessageID: 1, FileName: "charlie.mkv", MIMEType: "video/x-matroska", MediaType: "video", Size: 300, Date: base},
		{AccountID: "a", ChatID: chatID, MessageID: 2, FileName: "alpha.png", MIMEType: "image/png", MediaType: "photo", Size: 100, Date: base.Add(time.Hour)},
		{AccountID: "a", ChatID: chatID, MessageID: 3, FileName: "bravo.mp3", MIMEType: "audio/mpeg", MediaType: "audio", Size: 200, Date: base.Add(2 * time.Hour)},
	}
	if err := s.UpsertMedia(context.Background(), items); err != nil {
		t.Fatalf("seed media: %v", err)
	}
}

func sortFileNames(t *testing.T, items []Media) []string {
	t.Helper()
	out := make([]string, 0, len(items))
	for _, m := range items {
		out = append(out, m.FileName)
	}
	return out
}

func TestMediaSearchSortsBySizeInBothDirections(t *testing.T) {
	s := openTestStore(t)
	seedSortMedia(t, s, 11)
	ctx := context.Background()

	desc, _, err := s.SearchMedia(ctx, MediaQuery{AccountID: "a", ChatID: 11, Sort: "size", SortDir: "desc"})
	if err != nil {
		t.Fatalf("size desc search: %v", err)
	}
	if got, want := sortFileNames(t, desc), []string{"charlie.mkv", "bravo.mp3", "alpha.png"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("size desc = %v, want %v", got, want)
	}

	asc, _, err := s.SearchMedia(ctx, MediaQuery{AccountID: "a", ChatID: 11, Sort: "size", SortDir: "asc"})
	if err != nil {
		t.Fatalf("size asc search: %v", err)
	}
	if got, want := sortFileNames(t, asc), []string{"alpha.png", "bravo.mp3", "charlie.mkv"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("size asc = %v, want %v", got, want)
	}
}

func TestMediaSearchSortsByNameAndType(t *testing.T) {
	s := openTestStore(t)
	seedSortMedia(t, s, 12)
	ctx := context.Background()

	byName, _, err := s.SearchMedia(ctx, MediaQuery{AccountID: "a", ChatID: 12, Sort: "name", SortDir: "asc"})
	if err != nil {
		t.Fatalf("name asc search: %v", err)
	}
	if got, want := sortFileNames(t, byName), []string{"alpha.png", "bravo.mp3", "charlie.mkv"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("name asc = %v, want %v", got, want)
	}

	// 类型按列值排序：audio < photo < video
	byType, _, err := s.SearchMedia(ctx, MediaQuery{AccountID: "a", ChatID: 12, Sort: "type", SortDir: "asc"})
	if err != nil {
		t.Fatalf("type asc search: %v", err)
	}
	if got, want := sortFileNames(t, byType), []string{"bravo.mp3", "alpha.png", "charlie.mkv"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("type asc = %v, want %v", got, want)
	}
}

func TestMediaSearchDefaultsToNewestFirstWithoutSort(t *testing.T) {
	s := openTestStore(t)
	seedSortMedia(t, s, 13)

	got, _, err := s.SearchMedia(context.Background(), MediaQuery{AccountID: "a", ChatID: 13})
	if err != nil {
		t.Fatalf("default search: %v", err)
	}
	want := []string{"bravo.mp3", "alpha.png", "charlie.mkv"}
	if got := sortFileNames(t, got); !reflect.DeepEqual(got, want) {
		t.Fatalf("default order = %v, want %v", got, want)
	}
}

func TestMediaSearchFallsBackToDateForUnknownSortKey(t *testing.T) {
	s := openTestStore(t)
	seedSortMedia(t, s, 14)
	ctx := context.Background()

	cases := map[string]string{
		"unknown key":  "duration",
		"empty key":    "",
		"uppercase ok": "SIZE",
	}
	for name, sortKey := range cases {
		got, _, err := s.SearchMedia(ctx, MediaQuery{AccountID: "a", ChatID: 14, Sort: sortKey})
		if err != nil {
			t.Fatalf("%s: search: %v", name, err)
		}
		if sortKey == "SIZE" {
			// 大小写不敏感：等价于 size，降序应为 300/200/100
			if want := []string{"charlie.mkv", "bravo.mp3", "alpha.png"}; !reflect.DeepEqual(sortFileNames(t, got), want) {
				t.Fatalf("%s: got %v, want %v", name, sortFileNames(t, got), want)
			}
			continue
		}
		// 未知与空键回退到日期倒序
		if want := []string{"bravo.mp3", "alpha.png", "charlie.mkv"}; !reflect.DeepEqual(sortFileNames(t, got), want) {
			t.Fatalf("%s: got %v, want %v", name, sortFileNames(t, got), want)
		}
	}
}

// TestMediaSearchRejectsInjectionPayloadInSortKey 保证排序键只经由白名单映射，
// 任何注入片段都不会进入 SQL，而是安全回退到默认日期倒序。
func TestMediaSearchRejectsInjectionPayloadInSortKey(t *testing.T) {
	s := openTestStore(t)
	seedSortMedia(t, s, 15)
	ctx := context.Background()

	payloads := []string{
		"size; DROP TABLE media",
		"size DESC; DELETE FROM media",
		"(SELECT 1)",
		"size--",
		"size UNION SELECT 1",
	}
	for _, payload := range payloads {
		got, _, err := s.SearchMedia(ctx, MediaQuery{AccountID: "a", ChatID: 15, Sort: payload})
		if err != nil {
			t.Fatalf("sort payload %q: search: %v", payload, err)
		}
		if want := []string{"bravo.mp3", "alpha.png", "charlie.mkv"}; !reflect.DeepEqual(sortFileNames(t, got), want) {
			t.Fatalf("sort payload %q: got %v, want %v", payload, sortFileNames(t, got), want)
		}
	}

	// 数据表必须仍然存在且完整，证明注入未生效
	if _, total, err := s.SearchMedia(ctx, MediaQuery{AccountID: "a", ChatID: 15}); err != nil {
		t.Fatalf("media table survived injection check: %v", err)
	} else if total != 3 {
		t.Fatalf("media rows = %d, want 3 after injection payloads", total)
	}
}

func TestBuildMediaOrderNormalizesDirection(t *testing.T) {
	cases := []struct {
		name string
		sort string
		dir  string
		want string
	}{
		{"default", "", "", "date DESC, message_id DESC"},
		{"size asc", "size", "asc", "size ASC, message_id ASC"},
		{"size desc", "size", "desc", "size DESC, message_id DESC"},
		{"dir garbage", "size", "sideways", "size DESC, message_id DESC"},
		{"name mixed case", "Name", "ASC", "file_name ASC, message_id ASC"},
		{"injection", "size; DROP TABLE media", "", "date DESC, message_id DESC"},
	}
	for _, tc := range cases {
		got := buildMediaOrder(MediaQuery{Sort: tc.sort, SortDir: tc.dir})
		if got != tc.want {
			t.Fatalf("%s: buildMediaOrder = %q, want %q", tc.name, got, tc.want)
		}
	}
}
