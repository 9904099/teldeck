package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/queue"
)

func TestDesktopSingleAndBatchDownloadConfigAndRecordOnlyDelete(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "downloads")
	extra := filepath.Join(dir, "media_library")
	if err := os.MkdirAll(filepath.Join(extra, "movie"), 0o750); err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()
	q, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	ctx := context.Background()
	if err := cat.UpsertMedia(ctx, []catalog.Media{
		{AccountID: "a", ChatID: 7, MessageID: 101, MediaType: "video", FileName: "clip.mp4", MIMEType: "video/mp4", Size: 1000, Date: time.Now().UTC()},
		{AccountID: "a", ChatID: 7, MessageID: 102, MediaType: "video", FileName: "ep2.mp4", MIMEType: "video/mp4", Size: 2000, Date: time.Now().UTC()},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.SetSelectedMany(ctx, "a", 7, []int64{101, 102}, true); err != nil {
		t.Fatal(err)
	}
	sched := &fakeScheduler{}
	app := NewApp(Dependencies{
		Queue:         q,
		Catalog:       cat,
		Telegram:      &fakeTelegram{},
		Scheduler:     sched,
		DownloadDir:   primary,
		DownloadRoots: staticRootsProvider{extra},
		Info:          Info{Version: "2.0.5"},
	})

	// 1. Preview summary returns selected files list.
	w := requestJSON(t, app, http.MethodGet, "/api/accounts/a/chats/7/selection/summary?preview=1", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("selection preview: %d %s", w.Code, w.Body.String())
	}
	var preview struct {
		Count int   `json:"count"`
		Bytes int64 `json:"bytes"`
		Items []struct {
			MessageID int64  `json:"message_id"`
			FileName  string `json:"file_name"`
		} `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || preview.Count != 2 || preview.Bytes != 3000 || len(preview.Items) != 2 {
		t.Fatalf("unexpected preview: %+v err=%v", preview, err)
	}

	// 2. Single-file download config: custom filename, custom root/subdir, flat, start_paused, prioritize.
	sub := "movie"
	w = requestJSON(t, app, http.MethodPost, "/api/accounts/a/chats/7/downloads", map[string]any{
		"message_ids":  []int64{101},
		"root":         extra,
		"directory":    sub,
		"file_name":    "renamed_clip.mp4",
		"flat":         true,
		"start_paused": true,
		"prioritize":   true,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("single enqueue: %d %s", w.Code, w.Body.String())
	}
	task101, err := q.Get(ctx, "a-7-101")
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(extra, "movie", "renamed_clip.mp4")
	if task101.TargetPath != wantPath || task101.Status != queue.StatusPaused || task101.Priority <= 0 || task101.FileName != "renamed_clip.mp4" {
		t.Fatalf("unexpected task101: %+v (want path %s)", task101, wantPath)
	}

	// 3. Batch enqueue with clear_selection clears catalog selection.
	w = requestJSON(t, app, http.MethodPost, "/api/accounts/a/chats/7/downloads", map[string]any{
		"root":            extra,
		"directory":       sub,
		"clear_selection": true,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("batch enqueue: %d %s", w.Code, w.Body.String())
	}
	leftCount, _, _ := cat.SelectedSummary(ctx, "a", 7)
	if leftCount != 0 {
		t.Fatalf("expected selection cleared, got %d", leftCount)
	}

	// 4. Completed task content streaming works across authorized roots.
	if err := os.WriteFile(wantPath, []byte("hello-video"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := q.Update(ctx, "a-7-101", 11, queue.StatusCompleted, ""); err != nil {
		t.Fatal(err)
	}
	w = requestJSON(t, app, http.MethodGet, "/api/downloads/a-7-101/content", nil)
	if w.Code != http.StatusOK || w.Body.String() != "hello-video" {
		t.Fatalf("content stream: %d %q", w.Code, w.Body.String())
	}
	w = requestJSON(t, app, http.MethodGet, "/api/downloads/a-7-101/content?download=1", nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Disposition") == "" || w.Header().Get("Content-Disposition")[:10] != "attachment" {
		t.Fatalf("download attachment: code=%d cd=%q", w.Code, w.Header().Get("Content-Disposition"))
	}

	// 5. Record-only delete (delete_files=false) removes DB task while preserving local file!
	w = requestJSON(t, app, http.MethodPost, "/api/downloads/actions", map[string]any{
		"ids":          []string{"a-7-101"},
		"action":       "delete",
		"delete_files": false,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("record-only delete: %d %s", w.Code, w.Body.String())
	}
	if _, err := q.Get(ctx, "a-7-101"); err == nil {
		t.Fatal("expected DB row removed")
	}
	if data, err := os.ReadFile(wantPath); err != nil || string(data) != "hello-video" {
		t.Fatalf("record-only delete must preserve local file: err=%v data=%q", err, string(data))
	}

	// 6. Cross-authorized-root delete with delete_files=true removes the file safely.
	task102, err := q.Get(ctx, "a-7-102")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(task102.TargetPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(task102.TargetPath, []byte("ep2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := q.Update(ctx, "a-7-102", 3, queue.StatusCompleted, ""); err != nil {
		t.Fatal(err)
	}
	w = requestJSON(t, app, http.MethodPost, "/api/downloads/actions", map[string]any{
		"ids":          []string{"a-7-102"},
		"action":       "delete",
		"delete_files": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("cross-root delete with files: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(task102.TargetPath); !os.IsNotExist(err) {
		t.Fatalf("expected file deleted, stat err=%v", err)
	}
}
