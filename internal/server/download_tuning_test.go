package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/scheduler"
)

type unusedResolver struct{}

func (unusedResolver) Resolve(context.Context, queue.Task) (downloader.Source, error) {
	return nil, errors.New("not used")
}

func tuningApp(t *testing.T) (http.Handler, *catalog.Store, *queue.Store, *scheduler.Scheduler) {
	t.Helper()
	dir := t.TempDir()
	cat, err := catalog.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	q, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close(); cat.Close() })
	sch := scheduler.New(q, unusedResolver{}, scheduler.Options{MaxConcurrent: 2, MaxWorkers: MaxDownloadWorkers, Parallel: DefaultParallelChunks})
	app := NewApp(Dependencies{Queue: q, Catalog: cat, Telegram: &fakeTelegram{}, Scheduler: sch, DownloadDir: filepath.Join(dir, "downloads"), Info: Info{Version: "test"}})
	return app, cat, q, sch
}

func TestDownloadSettingsAreAppliedAndPersisted(t *testing.T) {
	app, _, q, sch := tuningApp(t)
	w := requestJSON(t, app, http.MethodPut, "/api/settings/download", map[string]any{"max_concurrent": 3, "parallel_chunks": 6, "speed_limit": 5 << 20})
	if w.Code != http.StatusOK {
		t.Fatalf("put settings: %d %s", w.Code, w.Body.String())
	}
	if got := sch.DownloadSettings(); got.MaxConcurrent != 3 || got.Parallel != 6 || got.GlobalSpeedLimit != 5<<20 {
		t.Fatalf("scheduler settings=%+v", got)
	}
	loaded := LoadDownloadSettings(context.Background(), q, scheduler.Settings{MaxConcurrent: 2, Parallel: 4})
	if loaded.MaxConcurrent != 3 || loaded.Parallel != 6 || loaded.GlobalSpeedLimit != 5<<20 {
		t.Fatalf("persisted settings=%+v", loaded)
	}
	if w := requestJSON(t, app, http.MethodPut, "/api/settings/download", map[string]any{"max_concurrent": 99, "parallel_chunks": 4}); w.Code != http.StatusBadRequest {
		t.Fatalf("out-of-range settings accepted: %d", w.Code)
	}
	if got := requestJSON(t, app, http.MethodGet, "/api/settings/download", nil); got.Code != http.StatusOK {
		t.Fatalf("get settings: %d", got.Code)
	}
}

func TestDownloadOverviewSelectionSummaryAndPrioritize(t *testing.T) {
	app, cat, q, _ := tuningApp(t)
	ctx := context.Background()
	dir := t.TempDir()
	for _, id := range []string{"a", "b"} {
		if err := q.Add(ctx, queue.Task{ID: id, FileName: id, TargetPath: filepath.Join(dir, id), TempPath: filepath.Join(dir, id+".part"), ExpectedSize: 10, Status: queue.StatusQueued}); err != nil {
			t.Fatal(err)
		}
	}
	w := requestJSON(t, app, http.MethodGet, "/api/downloads/overview", nil)
	var overview struct {
		Counts map[string]int `json:"counts"`
		Free   uint64         `json:"disk_free_bytes"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &overview) != nil || overview.Counts["queued"] != 2 {
		t.Fatalf("overview: %d %s", w.Code, w.Body.String())
	}
	w = requestJSON(t, app, http.MethodPost, "/api/downloads/actions", map[string]any{"ids": []string{"b"}, "action": "prioritize"})
	if w.Code != http.StatusOK {
		t.Fatalf("prioritize: %d %s", w.Code, w.Body.String())
	}
	if next, ok, err := q.ClaimNext(ctx); err != nil || !ok || next.ID != "b" {
		t.Fatalf("prioritized task not first: %s %v %v", next.ID, ok, err)
	}
	w = requestJSON(t, app, http.MethodGet, "/api/downloads", nil)
	var items []map[string]any
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &items) != nil || len(items) != 2 || items[0]["id"] == nil {
		t.Fatalf("downloads list shape changed: %s", w.Body.String())
	}
	media := []catalog.Media{
		{AccountID: "acc", ChatID: 7, MessageID: 1, FileName: "a.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 100, Date: time.Now(), LocationType: "document", FileID: 1},
		{AccountID: "acc", ChatID: 7, MessageID: 2, FileName: "b.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 250, Date: time.Now(), LocationType: "document", FileID: 2},
	}
	if err := cat.UpsertMedia(ctx, media); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.SetSelectedMany(ctx, "acc", 7, []int64{1, 2}, true); err != nil {
		t.Fatal(err)
	}
	w = requestJSON(t, app, http.MethodGet, "/api/accounts/acc/chats/7/selection/summary", nil)
	var summary struct{ Count, Bytes int64 }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &summary) != nil || summary.Count != 2 || summary.Bytes != 350 {
		t.Fatalf("summary: %d %s", w.Code, w.Body.String())
	}
}

func TestWithSpeedsAddsEtaOnlyForRunningTasks(t *testing.T) {
	items := withSpeeds([]queue.Task{
		{ID: "run", Status: queue.StatusRunning, ExpectedSize: 1000, DownloadedBytes: 400},
		{ID: "wait", Status: queue.StatusQueued, ExpectedSize: 1000},
	}, map[string]float64{"run": 100, "wait": 50})
	if items[0].SpeedBPS != 100 || items[0].ETASeconds != 6 || items[1].SpeedBPS != 0 {
		t.Fatalf("items=%+v", items)
	}
}
