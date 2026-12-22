package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/scheduler"
)

func TestNetworkWaitBatchAPIUsesRealScheduler(t *testing.T) {
	_, cat, q, tg, _ := testApp(t)
	ctx := context.Background()
	sch := scheduler.New(q, nil, scheduler.Options{})
	h := NewApp(Dependencies{Catalog: cat, Queue: q, Telegram: tg, Scheduler: sch, DownloadDir: t.TempDir()})
	for _, id := range []string{"pause", "begin", "delete"} {
		if err := q.Add(ctx, queue.Task{ID: id, Status: queue.StatusNetworkWait}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		id, action string
		unchanged  int
		want       queue.Status
	}{{"begin", "start", 1, queue.StatusNetworkWait}, {"pause", "pause", 0, queue.StatusPaused}} {
		w := requestJSON(t, h, http.MethodPost, "/api/downloads/actions", map[string]any{"ids": []string{tc.id}, "action": tc.action})
		var got batchResult
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || got.Failed != 0 || got.Unchanged != tc.unchanged || got.Updated != 1-tc.unchanged {
			t.Fatalf("%s: %d %s", tc.action, w.Code, w.Body.String())
		}
		task, err := q.Get(ctx, tc.id)
		if err != nil || task.Status != tc.want {
			t.Fatalf("not persisted: %+v %v", task, err)
		}
	}
	w := requestJSON(t, h, http.MethodPost, "/api/downloads/actions", map[string]any{"ids": []string{"delete"}, "action": "delete"})
	if w.Code != http.StatusConflict {
		t.Fatalf("unsafe waiting delete: %d %s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodGet, "/api/downloads", nil)
	var tasks []queue.Task
	if json.Unmarshal(w.Body.Bytes(), &tasks) != nil || w.Code != 200 {
		t.Fatalf("list: %s", w.Body.String())
	}
	found := false
	for _, task := range tasks {
		if task.ID == "begin" && task.Status == queue.StatusNetworkWait {
			found = true
		}
	}
	if !found {
		t.Fatalf("API lost network_wait: %s", w.Body.String())
	}
}
func TestNetworkWaitRemoteControls(t *testing.T) {
	_, _, q, _, _ := testApp(t)
	ctx := context.Background()
	s := scheduler.New(q, nil, scheduler.Options{})
	task := queue.Task{ID: "remote-wait", AccountID: "a", Status: queue.StatusNetworkWait}
	if err := q.Add(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := validateRemoteDownloadAction("pause", []queue.Task{task}); err != nil {
		t.Fatal(err)
	}
	if err := applyRemoteDownloadAction(ctx, s, "start", task); err != nil {
		t.Fatal(err)
	}
	got, _ := q.Get(ctx, task.ID)
	if got.Status != queue.StatusNetworkWait {
		t.Fatal("remote start bypassed gate")
	}
	if err := validateRemoteDownloadAction("delete", []queue.Task{task}); err == nil {
		t.Fatal("waiting deletion must require pause")
	}
	if err := applyRemoteDownloadAction(ctx, s, "pause", task); err != nil {
		t.Fatal(err)
	}
	got, _ = q.Get(ctx, task.ID)
	if got.Status != queue.StatusPaused {
		t.Fatal("remote pause not persisted")
	}
}
