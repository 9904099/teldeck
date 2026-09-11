package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/queue"
	"net/http"
	"testing"
)

func TestSelectedBatchReportsEveryOutcome(t *testing.T) {
	h, _, q, _, sch := testApp(t)
	for _, task := range []queue.Task{{ID: "one", Status: queue.StatusPaused}, {ID: "two", Status: queue.StatusFailed}, {ID: "outside", Status: queue.StatusPaused}} {
		if err := q.Add(context.Background(), task); err != nil {
			t.Fatal(err)
		}
	}
	w := requestJSON(t, h, http.MethodPost, "/api/downloads/actions", map[string]any{"ids": []string{"one", "two", "missing", "one"}, "action": "start"})
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var result struct {
		Updated, Failed int
		Results         []any
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Updated != 2 || result.Failed != 1 || len(result.Results) != 3 || sch.count != 2 || sch.action != "retry" {
		t.Fatalf("%+v scheduler=%+v", result, sch)
	}
}
func TestEnqueueActualAndExistingCounts(t *testing.T) {
	h, cat, q, _, _ := testApp(t)
	ctx := context.Background()
	for _, id := range []int64{1, 2} {
		if err := cat.UpsertMedia(ctx, []catalog.Media{{AccountID: "a", ChatID: 1, MessageID: id, FileName: "file", Size: 1, Selected: true}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []int64{1, 2} {
		w := requestJSON(t, h, http.MethodPut, fmt.Sprintf("/api/accounts/a/chats/1/media/%d/selection", id), map[string]bool{"selected": true})
		if w.Code != http.StatusNoContent {
			t.Fatalf("selection: %d", w.Code)
		}
	}
	for i := 0; i < 2; i++ {
		w := requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/1/downloads", nil)
		var got map[string]int
		json.Unmarshal(w.Body.Bytes(), &got)
		if w.Code != 201 || got["selected"] != 2 || got["created"] != 2*(1-i) || got["existing"] != 2*i {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	tasks, err := q.List(ctx)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("tasks=%v err=%v", tasks, err)
	}
}

// A scheduler failure must be visible, not turned into a successful skip.
type failingBatchScheduler struct{ fakeScheduler }

func (f *failingBatchScheduler) Pause(context.Context, string) error {
	return errors.New("pause rejected")
}
func TestBatchSchedulerFailure(t *testing.T) {
	_, cat, q, tg, _ := testApp(t)
	q.Add(context.Background(), queue.Task{ID: "one", Status: queue.StatusQueued})
	h := NewApp(Dependencies{Catalog: cat, Queue: q, Telegram: tg, Scheduler: &failingBatchScheduler{}, DownloadDir: t.TempDir()})
	w := requestJSON(t, h, "POST", "/api/downloads/actions", map[string]any{"ids": []string{"one"}, "action": "pause"})
	var got struct{ Updated, Failed int }
	json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != 200 || got.Failed != 1 || got.Updated != 0 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}
