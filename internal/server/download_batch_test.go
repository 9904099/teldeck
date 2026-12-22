package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/scheduler"
)

func TestBatchStartExplainsBlockedAndPreservesProtection(t *testing.T) {
	_, cat, q, tg, _ := testApp(t)
	ctx := context.Background()
	sch := scheduler.New(q, nil, scheduler.Options{})
	h := NewApp(Dependencies{Catalog: cat, Queue: q, Telegram: tg, Scheduler: sch, DownloadDir: t.TempDir()})
	reasons := []struct{ raw, label string }{
		{"existing target size differs from expected source", "目标文件大小"},
		{"existing target is not owned by a fully downloaded task", "归属"},
		{"part file is larger than expected source", "临时文件"},
		{"", "历史原因未保留"},
	}
	ids := []string{}
	for i, r := range reasons {
		id := string(rune('a' + i))
		ids = append(ids, id)
		if err := q.Add(ctx, queue.Task{ID: id, Status: queue.StatusBlockedSourceChanged, LastError: r.raw, DownloadedBytes: 42, TargetPath: "/fixture/shared", TempPath: "/fixture/shared.part"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, status := range []queue.Status{queue.StatusFailed, queue.StatusCompleted, queue.StatusNetworkWait} {
		id := string(status)
		ids = append(ids, id)
		if err := q.Add(ctx, queue.Task{ID: id, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	ids = append(ids, ids[0]) // de-duplication remains compatible
	w := requestJSON(t, h, http.MethodPost, "/api/downloads/actions", map[string]any{"ids": ids, "action": "start"})
	var got batchResult
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || got.Updated != 1 || got.Unchanged != 2 || got.Failed != len(reasons) || len(got.Results) != 7 {
		t.Fatalf("unexpected accounting: %d %s", w.Code, w.Body.String())
	}
	for i, r := range reasons {
		item := got.Results[i]
		if !strings.Contains(item.Error, r.label) || !strings.Contains(item.Error, "检查") {
			t.Errorf("missing specific explanation: %+v", item)
		}
		task, err := q.Get(ctx, ids[i])
		if err != nil {
			t.Fatal(err)
		}
		if task.Status != queue.StatusBlockedSourceChanged || task.DownloadedBytes != 42 || task.TargetPath != "/fixture/shared" || task.TempPath != "/fixture/shared.part" || task.LastError != r.raw {
			t.Fatalf("blocked task mutated: %+v", task)
		}
	}
	failed, _ := q.Get(ctx, "failed")
	if failed.Status != queue.StatusQueued {
		t.Fatalf("failed must remain retryable: %+v", failed)
	}
	completed, _ := q.Get(ctx, "completed")
	if completed.Status != queue.StatusCompleted {
		t.Fatal("completed mutated")
	}
}
