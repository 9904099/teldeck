package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/downloadguard"
	"github.com/9904099/teldeck/internal/queue"
)

func TestRepeatedEnqueueDoesNotWaitForActiveFile(t *testing.T) {
	h, cat, q, _, _ := testApp(t)
	ctx := context.Background()
	if err := cat.UpsertMedia(ctx, []catalog.Media{{AccountID: "a", ChatID: 1, MessageID: 1, FileName: "fixture.bin", Size: 10}}); err != nil {
		t.Fatal(err)
	}
	if err := cat.SetSelected(ctx, "a", 1, 1, true); err != nil {
		t.Fatal(err)
	}
	first := requestJSON(t, h, "POST", "/api/accounts/a/chats/1/downloads", nil)
	if first.Code != 201 {
		t.Fatal(first.Body.String())
	}
	task, err := q.Get(ctx, "a-1-1")
	if err != nil {
		t.Fatal(err)
	}
	if err = q.Update(ctx, task.ID, 1, queue.StatusRunning, ""); err != nil {
		t.Fatal(err)
	}
	release := downloadguard.Lock(task.TargetPath)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/accounts/a/chats/1/downloads", nil))
		done <- w
	}()
	var w *httptest.ResponseRecorder
	select {
	case w = <-done:
		release()
	case <-time.After(150 * time.Millisecond):
		release()
		<-done
		t.Fatal("duplicate enqueue blocked on active target lock")
	}
	var counts map[string]int
	if err = json.Unmarshal(w.Body.Bytes(), &counts); err != nil {
		t.Fatal(err)
	}
	if w.Code != 201 || counts["created"] != 0 || counts["existing"] != 1 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	after, err := q.Get(ctx, task.ID)
	if err != nil || after.Status != queue.StatusRunning || after.DownloadedBytes != 1 {
		t.Fatalf("changed active task: %+v %v", after, err)
	}
}

func TestNewEnqueueRejectsBusyTargetWithoutWaiting(t *testing.T) {
	h, cat, q, _, _ := testApp(t)
	ctx := context.Background()
	for _, id := range []int64{1, 2} {
		if err := cat.UpsertMedia(ctx, []catalog.Media{{AccountID: "a", ChatID: 1, MessageID: id, FileName: "same.bin", Size: 10}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := cat.SetSelected(ctx, "a", 1, 1, true); err != nil {
		t.Fatal(err)
	}
	first := requestJSON(t, h, "POST", "/api/accounts/a/chats/1/downloads", nil)
	if first.Code != 201 {
		t.Fatal(first.Body.String())
	}
	task, err := q.Get(ctx, "a-1-1")
	if err != nil {
		t.Fatal(err)
	}
	cat.SetSelected(ctx, "a", 1, 1, false)
	cat.SetSelected(ctx, "a", 1, 2, true)
	release := downloadguard.Lock(task.TargetPath)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/api/accounts/a/chats/1/downloads", nil))
		done <- w
	}()
	select {
	case w := <-done:
		release()
		if w.Code != 409 {
			t.Fatalf("busy target: %d %s", w.Code, w.Body.String())
		}
	case <-time.After(150 * time.Millisecond):
		release()
		<-done
		t.Fatal("new enqueue held global deletion lock while waiting on busy file")
	}
	if _, err := q.Get(ctx, "a-1-2"); err == nil {
		t.Fatal("busy new task was inserted")
	}
}
