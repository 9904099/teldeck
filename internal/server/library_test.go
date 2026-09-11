package server

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/downloadguard"
	"github.com/9904099/teldeck/internal/queue"
)

type previewTelegram struct {
	*fakeTelegram
	content []byte
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	writeDeadlineCleared bool
}

func (r *deadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	r.writeDeadlineCleared = deadline.IsZero()
	return nil
}

func (f *previewTelegram) OpenMedia(_ context.Context, _ string, _, _ int64, thumbnail bool) (io.ReadSeeker, string, string, error) {
	if len(f.content) == 0 {
		return nil, "", "", errors.New("media unavailable")
	}
	if thumbnail {
		return bytes.NewReader(f.content), "preview.jpg", "image/jpeg", nil
	}
	return bytes.NewReader(f.content), "clip.mp4", "video/mp4", nil
}

func newLibraryTestApp(t *testing.T, telegram Telegram) (http.Handler, *catalog.Store, *queue.Store, string) {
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
	root := filepath.Join(dir, "downloads")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	return NewApp(Dependencies{Queue: q, Catalog: cat, Telegram: telegram, Scheduler: &fakeScheduler{}, DownloadDir: root, Info: Info{Version: "test"}}), cat, q, root
}

func TestListDownloadDirectoriesSkipsUnreadableSubtree(t *testing.T) {
	root := t.TempDir()
	visible := filepath.Join(root, "visible", "nested")
	blocked := filepath.Join(root, ".ops-audit", "private")
	if err := os.MkdirAll(visible, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(blocked, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(blocked), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(blocked), 0o750) })
	if _, err := os.ReadDir(filepath.Dir(blocked)); err == nil {
		t.Skip("current user can bypass directory permissions")
	}

	directories, err := listDownloadDirectories(root)
	if err != nil {
		t.Fatalf("unreadable child must not fail the authorized root: %v", err)
	}
	want := []string{"", "visible", "visible/nested"}
	if fmt.Sprint(directories) != fmt.Sprint(want) {
		t.Fatalf("directories = %v, want %v", directories, want)
	}
}

func TestListDownloadDirectoriesRejectsUnreadableRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o750) })
	if _, err := os.ReadDir(root); err == nil {
		t.Skip("current user can bypass directory permissions")
	}
	if _, err := listDownloadDirectories(root); err == nil {
		t.Fatal("unreadable root must remain an error")
	}
}

func TestDownloadDirectoryCanBeCreatedSelectedAndUsedByQueue(t *testing.T) {
	h, cat, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	media := catalog.Media{AccountID: "a", ChatID: 7, MessageID: 9, FileName: "clip.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 100, Date: time.Now().UTC(), LocationType: "document", FileID: 1}
	if err := cat.UpsertMedia(ctx, []catalog.Media{media}); err != nil {
		t.Fatal(err)
	}
	if err := cat.SetSelected(ctx, "a", 7, 9, true); err != nil {
		t.Fatal(err)
	}

	w := requestJSON(t, h, http.MethodPost, "/api/download-directories", map[string]string{"path": "影视/纪录片"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create directory status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodPut, "/api/download-directories/selection", map[string]string{"path": "影视/纪录片"})
	if w.Code != http.StatusNoContent {
		t.Fatalf("select directory status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodGet, "/api/download-directories", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"selected":"影视/纪录片"`) {
		t.Fatalf("directories status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/downloads", nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("queue status=%d body=%s", w.Code, w.Body.String())
	}
	tasks, err := q.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "影视", "纪录片", "a", "7", "clip.mp4")
	if len(tasks) != 1 || tasks[0].TargetPath != want {
		t.Fatalf("selected directory was not used: %+v want=%s", tasks, want)
	}

	w = requestJSON(t, h, http.MethodPost, "/api/download-directories", map[string]string{"path": "../escape"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("path traversal status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodPost, "/api/download-directories", map[string]string{"path": downloadTrashDirectory})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("reserved directory status=%d body=%s", w.Code, w.Body.String())
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	w = requestJSON(t, h, http.MethodPost, "/api/download-directories", map[string]string{"path": "linked/escape"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("symlink escape status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodDelete, "/api/download-directories", map[string]string{"path": "影视/纪录片"})
	if w.Code != http.StatusConflict {
		t.Fatalf("queued directory status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodPost, "/api/download-directories", map[string]string{"path": "空目录"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create empty directory status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodPut, "/api/download-directories/selection", map[string]string{"path": "空目录"})
	if w.Code != http.StatusNoContent {
		t.Fatalf("select empty directory status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodDelete, "/api/download-directories", map[string]string{"path": "空目录"})
	if w.Code != http.StatusNoContent {
		t.Fatalf("selected empty directory status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodGet, "/api/download-directories", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"selected":""`) {
		t.Fatalf("deleted selection was not reset: status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestQueueCreationRejectsHeldTargetDeletionLockAndCanRetry(t *testing.T) {
	h, cat, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	media := catalog.Media{AccountID: "a", ChatID: 7, MessageID: 9, FileName: "clip.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 100, Date: time.Now().UTC(), LocationType: "document", FileID: 1}
	if err := cat.UpsertMedia(ctx, []catalog.Media{media}); err != nil {
		t.Fatal(err)
	}
	if err := cat.SetSelected(ctx, "a", 7, 9, true); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(root, "a", "7", "clip.mp4")
	unlock := downloadguard.Lock(target)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/downloads", nil)
	}()
	select {
	case response := <-done:
		if response.Code != http.StatusConflict {
			unlock()
			t.Fatalf("queue creation bypassed target lock: status=%d body=%s", response.Code, response.Body.String())
		}
	case <-time.After(time.Second):
		unlock()
		<-done
		t.Fatal("busy target blocked instead of rejecting")
	}
	unlock()
	if tasks, err := q.List(ctx); err != nil || len(tasks) != 0 {
		t.Fatalf("busy target inserted task: %+v %v", tasks, err)
	}
	response := requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/downloads", nil)
	if response.Code != http.StatusCreated {
		t.Fatalf("queue status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestDownloadedFilesSupportBatchDeletionWithoutTouchingPartFiles(t *testing.T) {
	h, cat, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	when := time.Now().UTC()
	media := []catalog.Media{
		{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "one.jpg", MIMEType: "image/jpeg", MediaType: "photo", Size: 3, Date: when, LocationType: "photo", FileID: 1},
		{AccountID: "a", ChatID: 7, MessageID: 2, FileName: "two.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 3, Date: when, LocationType: "document", FileID: 2},
	}
	if err := cat.UpsertMedia(ctx, media); err != nil {
		t.Fatal(err)
	}
	for i, item := range media {
		target := filepath.Join(root, item.FileName)
		if err := os.WriteFile(target, []byte("abc"), 0o640); err != nil {
			t.Fatal(err)
		}
		id := item.FileName
		if err := q.Add(ctx, queue.Task{ID: id, AccountID: "a", ChatID: 7, MessageID: item.MessageID, FileName: item.FileName, TargetPath: target, TempPath: target + ".part", ExpectedSize: 3, Status: queue.StatusRunning}); err != nil {
			t.Fatal(err)
		}
		if ok, err := q.CompleteRunning(ctx, id, 3); err != nil || !ok {
			t.Fatalf("complete %d ok=%v err=%v", i, ok, err)
		}
	}
	part := filepath.Join(root, "keep.part")
	if err := os.WriteFile(part, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	unmanaged := filepath.Join(root, "unmanaged.txt")
	if err := os.WriteFile(unmanaged, []byte("not a completed download"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := requestJSON(t, h, http.MethodGet, "/api/download-files", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "one.jpg") || !strings.Contains(w.Body.String(), "two.mp4") || strings.Contains(w.Body.String(), "keep.part") || strings.Contains(w.Body.String(), "unmanaged.txt") {
		t.Fatalf("list files status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodDelete, "/api/download-files", map[string][]string{"paths": {"unmanaged.txt"}})
	if w.Code != http.StatusConflict {
		t.Fatalf("unmanaged file deletion status=%d body=%s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(unmanaged); err != nil {
		t.Fatalf("unmanaged file was touched: %v", err)
	}
	w = requestJSON(t, h, http.MethodDelete, "/api/download-files", map[string][]string{"paths": {"one.jpg", "unmanaged.txt"}})
	if w.Code != http.StatusConflict {
		t.Fatalf("mixed managed/unmanaged deletion status=%d body=%s", w.Code, w.Body.String())
	}
	for _, path := range []string{filepath.Join(root, "one.jpg"), unmanaged} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("mixed deletion touched %s: %v", path, err)
		}
	}
	w = requestJSON(t, h, http.MethodDelete, "/api/download-files", map[string][]string{"paths": {"one.jpg", "two.mp4"}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deleted":2`) {
		t.Fatalf("delete files status=%d body=%s", w.Code, w.Body.String())
	}
	for _, item := range media {
		if _, err := os.Stat(filepath.Join(root, item.FileName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("download still exists: %s err=%v", item.FileName, err)
		}
		stored, err := cat.GetMedia(ctx, "a", 7, item.MessageID)
		if err != nil || stored.Downloaded {
			t.Fatalf("downloaded state not cleared: %+v err=%v", stored, err)
		}
	}
	if _, err := os.Stat(part); err != nil {
		t.Fatalf("part file was touched: %v", err)
	}
	if tasks, err := q.List(ctx); err != nil || len(tasks) != 0 {
		t.Fatalf("completed tasks not removed: %+v err=%v", tasks, err)
	}
	active := filepath.Join(root, "active.bin")
	if err := os.WriteFile(active, []byte("active"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := q.Add(ctx, queue.Task{ID: "active", FileName: "active.bin", TargetPath: active, TempPath: active + ".part", ExpectedSize: 6, Status: queue.StatusQueued}); err != nil {
		t.Fatal(err)
	}
	w = requestJSON(t, h, http.MethodGet, "/api/download-files", nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "active.bin") {
		t.Fatalf("active task file was exposed as downloaded: status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodDelete, "/api/download-files", map[string][]string{"paths": {"active.bin"}})
	if w.Code != http.StatusConflict {
		t.Fatalf("active download deletion status=%d body=%s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(active); err != nil {
		t.Fatalf("active download file was removed: %v", err)
	}

	w = requestJSON(t, h, http.MethodDelete, "/api/download-files", map[string][]string{"paths": {"../outside"}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("delete traversal status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestDownloadedFileDeletionPreparationFailurePreservesFileAndMetadata(t *testing.T) {
	h, cat, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	media := catalog.Media{AccountID: "a", ChatID: 7, MessageID: 3, FileName: "kept.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 3, Date: time.Now().UTC(), LocationType: "document", FileID: 3}
	if err := cat.UpsertMedia(ctx, []catalog.Media{media}); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, media.FileName)
	if err := os.WriteFile(target, []byte("abc"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := q.Add(ctx, queue.Task{ID: "kept", AccountID: "a", ChatID: 7, MessageID: 3, FileName: media.FileName, TargetPath: target, TempPath: target + ".part", ExpectedSize: 3, Status: queue.StatusRunning}); err != nil {
		t.Fatal(err)
	}
	if ok, err := q.CompleteRunning(ctx, "kept", 3); err != nil || !ok {
		t.Fatalf("complete ok=%v err=%v", ok, err)
	}
	if err := os.WriteFile(filepath.Join(root, downloadTrashDirectory), []byte("block staging"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := requestJSON(t, h, http.MethodDelete, "/api/download-files", map[string][]string{"paths": {media.FileName}})
	if w.Code != http.StatusConflict {
		t.Fatalf("delete status=%d body=%s", w.Code, w.Body.String())
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "abc" {
		t.Fatalf("downloaded file was changed: data=%q err=%v", data, err)
	}
	if task, err := q.Get(ctx, "kept"); err != nil || task.Status != queue.StatusCompleted {
		t.Fatalf("completed task was lost: %+v err=%v", task, err)
	}
	if stored, err := cat.GetMedia(ctx, "a", 7, 3); err != nil || !stored.Downloaded {
		t.Fatalf("media downloaded state was cleared: %+v err=%v", stored, err)
	}
}

func TestInterruptedDownloadedFileDeletionRestoresFromJournal(t *testing.T) {
	_, cat, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	media := catalog.Media{AccountID: "a", ChatID: 7, MessageID: 3, FileName: "kept.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 3, Date: time.Now().UTC(), LocationType: "document", FileID: 3}
	if err := cat.UpsertMedia(ctx, []catalog.Media{media}); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, media.FileName)
	if err := os.WriteFile(target, []byte("abc"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := q.Add(ctx, queue.Task{ID: "kept", AccountID: "a", ChatID: 7, MessageID: 3, FileName: media.FileName, TargetPath: target, TempPath: target + ".part", ExpectedSize: 3, Status: queue.StatusRunning}); err != nil {
		t.Fatal(err)
	}
	if ok, err := q.CompleteRunning(ctx, "kept", 3); err != nil || !ok {
		t.Fatalf("complete ok=%v err=%v", ok, err)
	}
	staged, err := stageDownloadFiles(root, []string{target})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target was not staged: %v", err)
	}
	if err := recoverDownloadTrash(ctx, root, q); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "abc" {
		t.Fatalf("interrupted deletion was not restored: data=%q err=%v", data, err)
	}
	if _, err := os.Stat(staged[0].staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged file remains after recovery: %v", err)
	}
	if task, err := q.Get(ctx, "kept"); err != nil || task.Status != queue.StatusCompleted {
		t.Fatalf("completed metadata changed during recovery: %+v err=%v", task, err)
	}
}

func TestDownloadAdmissionRecoversCommittedDeletionBeforeAddingSamePath(t *testing.T) {
	h, cat, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	oldMedia := catalog.Media{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "same.bin", MIMEType: "application/octet-stream", MediaType: "document", Size: 3, Date: time.Now().UTC(), LocationType: "document", FileID: 1}
	newMedia := oldMedia
	newMedia.MessageID = 2
	newMedia.FileID = 2
	if err := cat.UpsertMedia(ctx, []catalog.Media{oldMedia, newMedia}); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "a", "7", "same.bin")
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("OLD"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := q.Add(ctx, queue.Task{ID: "a-7-1", AccountID: "a", ChatID: 7, MessageID: 1, FileName: oldMedia.FileName, TargetPath: target, TempPath: target + ".part", ExpectedSize: 3, Status: queue.StatusRunning}); err != nil {
		t.Fatal(err)
	}
	if ok, err := q.CompleteRunning(ctx, "a-7-1", 3); err != nil || !ok {
		t.Fatalf("complete ok=%v err=%v", ok, err)
	}
	staged, err := stageDownloadFiles(root, []string{target})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteCompleted(ctx, []string{"a-7-1"}); err != nil {
		t.Fatal(err)
	}
	if err := cat.SetSelected(ctx, "a", 7, 2, true); err != nil {
		t.Fatal(err)
	}

	w := requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/downloads", nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("queue status=%d body=%s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(staged[0].staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("committed deletion staging remains after admission recovery: %v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted bytes were restored for the new task: %v", err)
	}
}

func TestMediaContentSupportsThumbnailAndHTTPRange(t *testing.T) {
	tg := &previewTelegram{fakeTelegram: &fakeTelegram{}, content: []byte("0123456789")}
	h, _, _, _ := newLibraryTestApp(t, tg)

	w := requestJSON(t, h, http.MethodGet, "/api/accounts/a/chats/7/media/9/content?thumbnail=true", nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.String() != "0123456789" {
		t.Fatalf("thumbnail status=%d content-type=%q body=%q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	r := httptest.NewRequest(http.MethodGet, "/api/accounts/a/chats/7/media/9/content", nil)
	r.Header.Set("Range", "bytes=2-5")
	deadlineWriter := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(deadlineWriter, r)
	if deadlineWriter.Code != http.StatusPartialContent || deadlineWriter.Header().Get("Content-Range") != "bytes 2-5/10" || deadlineWriter.Body.String() != "2345" {
		t.Fatalf("range status=%d content-range=%q body=%q", deadlineWriter.Code, deadlineWriter.Header().Get("Content-Range"), deadlineWriter.Body.String())
	}
	if !deadlineWriter.writeDeadlineCleared {
		t.Fatal("media stream did not clear the server write deadline")
	}
}

func TestConversationContentPrefersCompletedLocalFile(t *testing.T) {
	tg := &previewTelegram{fakeTelegram: &fakeTelegram{}}
	h, cat, q, root := newLibraryTestApp(t, tg)
	ctx := context.Background()
	media := catalog.Media{AccountID: "a", ChatID: 7, MessageID: 4, FileName: "local.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 10, Date: time.Now().UTC(), LocationType: "document", FileID: 4}
	if err := cat.UpsertMedia(ctx, []catalog.Media{media}); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, media.FileName)
	if err := os.WriteFile(target, []byte("0123456789"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := q.Add(ctx, queue.Task{ID: "local", AccountID: "a", ChatID: 7, MessageID: 4, FileName: media.FileName, TargetPath: target, TempPath: target + ".part", ExpectedSize: 10, Status: queue.StatusRunning}); err != nil {
		t.Fatal(err)
	}
	if ok, err := q.CompleteRunning(ctx, "local", 10); err != nil || !ok {
		t.Fatalf("complete ok=%v err=%v", ok, err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/accounts/a/chats/7/media/4/content", nil)
	r.Header.Set("Range", "bytes=6-9")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusPartialContent || w.Body.String() != "6789" {
		t.Fatalf("local range status=%d body=%q", w.Code, w.Body.String())
	}
}

func TestDeletingOneFileClearsEveryCompletedTaskForThatPath(t *testing.T) {
	h, cat, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	when := time.Now().UTC()
	items := []catalog.Media{
		{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "same.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 3, Date: when, LocationType: "document", FileID: 1},
		{AccountID: "a", ChatID: 7, MessageID: 2, FileName: "same.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 3, Date: when, LocationType: "document", FileID: 2},
	}
	if err := cat.UpsertMedia(ctx, items); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "same.mp4")
	if err := os.WriteFile(target, []byte("abc"), 0o640); err != nil {
		t.Fatal(err)
	}
	for i, item := range items {
		id := fmt.Sprintf("same-%d", i)
		if err := q.Add(ctx, queue.Task{ID: id, AccountID: item.AccountID, ChatID: item.ChatID, MessageID: item.MessageID, FileName: item.FileName, TargetPath: target, TempPath: target + ".part", ExpectedSize: 3, Status: queue.StatusRunning}); err != nil {
			t.Fatal(err)
		}
		if ok, err := q.CompleteRunning(ctx, id, 3); err != nil || !ok {
			t.Fatalf("complete task %s ok=%v err=%v", id, ok, err)
		}
	}
	w := requestJSON(t, h, http.MethodDelete, "/api/download-files", map[string][]string{"paths": {"same.mp4"}})
	if w.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", w.Code, w.Body.String())
	}
	if tasks, err := q.List(ctx); err != nil || len(tasks) != 0 {
		t.Fatalf("completed owners remain: %+v err=%v", tasks, err)
	}
	for _, item := range items {
		stored, err := cat.GetMedia(ctx, item.AccountID, item.ChatID, item.MessageID)
		if err != nil || stored.Downloaded {
			t.Fatalf("media state not cleared: %+v err=%v", stored, err)
		}
	}
}

func TestMetadataFailureLeavesDownloadedFileAndQueueRecoverable(t *testing.T) {
	h, cat, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	item := catalog.Media{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "kept.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 3, Date: time.Now().UTC(), LocationType: "document", FileID: 1}
	if err := cat.UpsertMedia(ctx, []catalog.Media{item}); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, item.FileName)
	if err := os.WriteFile(target, []byte("abc"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := q.Add(ctx, queue.Task{ID: "kept", AccountID: "a", ChatID: 7, MessageID: 1, FileName: item.FileName, TargetPath: target, TempPath: target + ".part", ExpectedSize: 3, Status: queue.StatusRunning}); err != nil {
		t.Fatal(err)
	}
	if ok, err := q.CompleteRunning(ctx, "kept", 3); err != nil || !ok {
		t.Fatalf("complete ok=%v err=%v", ok, err)
	}
	db, err := sql.Open("sqlite", filepath.Join(filepath.Dir(root), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_completed_delete BEFORE DELETE ON downloads BEGIN SELECT RAISE(FAIL,'blocked'); END;`); err != nil {
		t.Fatal(err)
	}
	w := requestJSON(t, h, http.MethodDelete, "/api/download-files", map[string][]string{"paths": {item.FileName}})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("delete status=%d body=%s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("file was deleted before metadata commit: %v", err)
	}
	if tasks, err := q.List(ctx); err != nil || len(tasks) != 1 || tasks[0].Status != queue.StatusCompleted {
		t.Fatalf("queue metadata was not rolled back: %+v err=%v", tasks, err)
	}
	stored, err := cat.GetMedia(ctx, "a", 7, 1)
	if err != nil || !stored.Downloaded {
		t.Fatalf("media metadata was not rolled back: %+v err=%v", stored, err)
	}
}

func TestRelativeActiveTaskTargetIsHiddenAndProtected(t *testing.T) {
	h, _, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	target := filepath.Join(root, "active-relative.bin")
	if err := os.WriteFile(target, []byte("active"), 0o640); err != nil {
		t.Fatal(err)
	}
	workingDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(workingDirectory, target)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Add(ctx, queue.Task{ID: "active-relative", FileName: filepath.Base(target), TargetPath: relative, TempPath: relative + ".part", ExpectedSize: 6, Status: queue.StatusRunning}); err != nil {
		t.Fatal(err)
	}
	w := requestJSON(t, h, http.MethodGet, "/api/download-files", nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), filepath.Base(target)) {
		t.Fatalf("relative active target was listed: status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodDelete, "/api/download-files", map[string][]string{"paths": {filepath.Base(target)}})
	if w.Code != http.StatusConflict {
		t.Fatalf("relative active target deletion status=%d body=%s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("relative active target was deleted: %v", err)
	}
}

type fakeDownloadRoots struct{ paths []string }

func (f fakeDownloadRoots) SharedAccessibleFolders(context.Context) ([]string, error) {
	return append([]string(nil), f.paths...), nil
}

func TestNewTasksLandUnderSelectedAuthorizedRootWhileHistoricalStay(t *testing.T) {
	_, cat, q, primary := newLibraryTestApp(t, &fakeTelegram{})
	authorized := t.TempDir()
	app := NewApp(Dependencies{Queue: q, Catalog: cat, Telegram: &fakeTelegram{}, Scheduler: &fakeScheduler{}, DownloadDir: primary, DownloadRoots: fakeDownloadRoots{paths: []string{authorized}}, Info: Info{Version: "test"}})
	ctx := context.Background()
	// Historical tasks already exist on the primary root (production shape).
	if err := q.Add(ctx, queue.Task{ID: "old-completed", AccountID: "a", FileName: "old.bin", TargetPath: filepath.Join(primary, "old.bin"), TempPath: filepath.Join(primary, "old.bin.part"), Status: queue.StatusCompleted}); err != nil {
		t.Fatal(err)
	}
	if err := q.Add(ctx, queue.Task{ID: "old-failed", AccountID: "a", FileName: "old-2.bin", TargetPath: filepath.Join(primary, "old-2.bin"), TempPath: filepath.Join(primary, "old-2.bin.part"), Status: queue.StatusFailed}); err != nil {
		t.Fatal(err)
	}
	media := catalog.Media{AccountID: "a", ChatID: 7, MessageID: 9, FileName: "clip.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 100, Date: time.Now().UTC(), LocationType: "document", FileID: 1}
	if err := cat.UpsertMedia(ctx, []catalog.Media{media}); err != nil {
		t.Fatal(err)
	}
	if err := cat.SetSelected(ctx, "a", 7, 9, true); err != nil {
		t.Fatal(err)
	}
	// Switch to the fnOS authorized root: historical tasks must NOT block.
	w := requestJSON(t, app, http.MethodPut, "/api/download-directories/selection", map[string]string{"root": authorized, "path": ""})
	if w.Code != http.StatusNoContent {
		t.Fatalf("switch to authorized root status=%d body=%s", w.Code, w.Body.String())
	}
	// Create and select a subdirectory inside the new root.
	w = requestJSON(t, app, http.MethodPost, "/api/download-directories", map[string]string{"path": "movie"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create subdir in authorized root status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, app, http.MethodPut, "/api/download-directories/selection", map[string]string{"path": "movie"})
	if w.Code != http.StatusNoContent {
		t.Fatalf("select subdir status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, app, http.MethodPost, "/api/accounts/a/chats/7/downloads", nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("queue new task status=%d body=%s", w.Code, w.Body.String())
	}
	tasks, err := q.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var landed string
	for _, task := range tasks {
		if task.ID == "clip-9" || task.FileName == "clip.mp4" && !strings.Contains(task.ID, "old") {
			landed = task.TargetPath
		}
	}
	want := filepath.Join(authorized, "movie", "a", "7", "clip.mp4")
	if landed != want {
		t.Fatalf("new task landed outside selected authorized root: %q want %q (tasks=%+v)", landed, want, tasks)
	}
	for _, id := range []string{"old-completed", "old-failed"} {
		task, err := q.Get(ctx, id)
		if err != nil {
			t.Fatalf("historical task %s lost: %v", id, err)
		}
		if !strings.HasPrefix(task.TargetPath, primary) {
			t.Fatalf("historical task %s changed target: %q", id, task.TargetPath)
		}
	}
	root, _ := q.GetSetting(ctx, downloadRootSetting)
	directory, _ := q.GetSetting(ctx, downloadDirectorySetting)
	if root != authorized || directory != "movie" {
		t.Fatalf("persisted selection mismatch: root=%q directory=%q", root, directory)
	}
}

func TestFnosAuthorizedDownloadRootSwitchAllowsHistoricalTasks(t *testing.T) {
	_, cat, q, primary := newLibraryTestApp(t, &fakeTelegram{})
	authorized := t.TempDir()
	app := NewApp(Dependencies{Queue: q, Catalog: cat, Telegram: &fakeTelegram{}, Scheduler: &fakeScheduler{}, DownloadDir: primary, DownloadRoots: fakeDownloadRoots{paths: []string{authorized}}, Info: Info{Version: "test"}})
	w := requestJSON(t, app, http.MethodGet, "/api/download-directories", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), authorized) {
		t.Fatalf("authorized roots status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, app, http.MethodPut, "/api/download-directories/selection", map[string]string{"root": authorized, "path": ""})
	if w.Code != http.StatusNoContent {
		t.Fatalf("select fnOS root status=%d body=%s", w.Code, w.Body.String())
	}
	// Historical tasks (paused/failed/completed) keep their own absolute
	// targets, so switching the location for NEW tasks must succeed.
	for _, task := range []queue.Task{
		{ID: "paused-old", AccountID: "a", FileName: "old-1.bin", TargetPath: filepath.Join(authorized, "old-1.bin"), TempPath: filepath.Join(authorized, "old-1.bin.part"), Status: queue.StatusPaused},
		{ID: "failed-old", AccountID: "a", FileName: "old-2.bin", TargetPath: filepath.Join(authorized, "old-2.bin"), TempPath: filepath.Join(authorized, "old-2.bin.part"), Status: queue.StatusFailed},
	} {
		if err := q.Add(context.Background(), task); err != nil {
			t.Fatal(err)
		}
	}
	w = requestJSON(t, app, http.MethodPut, "/api/download-directories/selection", map[string]string{"root": primary, "path": ""})
	if w.Code != http.StatusNoContent {
		t.Fatalf("historical tasks blocked root switch status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, app, http.MethodGet, "/api/download-directories", nil)
	if !strings.Contains(w.Body.String(), primary) {
		t.Fatalf("active root did not move back to primary body=%s", w.Body.String())
	}
	for _, id := range []string{"paused-old", "failed-old"} {
		if _, err := q.Get(context.Background(), id); err != nil {
			t.Fatalf("historical task %s disappeared after switch: %v", id, err)
		}
	}
}

func TestFnosAuthorizedDownloadRootSwitchRejectsActiveTasks(t *testing.T) {
	_, cat, q, primary := newLibraryTestApp(t, &fakeTelegram{})
	authorized := t.TempDir()
	app := NewApp(Dependencies{Queue: q, Catalog: cat, Telegram: &fakeTelegram{}, Scheduler: &fakeScheduler{}, DownloadDir: primary, DownloadRoots: fakeDownloadRoots{paths: []string{authorized}}, Info: Info{Version: "test"}})
	w := requestJSON(t, app, http.MethodPut, "/api/download-directories/selection", map[string]string{"root": authorized, "path": ""})
	if w.Code != http.StatusNoContent {
		t.Fatalf("select fnOS root status=%d body=%s", w.Code, w.Body.String())
	}
	if err := q.Add(context.Background(), queue.Task{ID: "queued-new", AccountID: "a", FileName: "live.bin", TargetPath: filepath.Join(authorized, "live.bin"), TempPath: filepath.Join(authorized, "live.bin.part"), Status: queue.StatusQueued}); err != nil {
		t.Fatal(err)
	}
	w = requestJSON(t, app, http.MethodPut, "/api/download-directories/selection", map[string]string{"root": primary, "path": ""})
	if w.Code != http.StatusConflict {
		t.Fatalf("active queue root switch status=%d body=%s", w.Code, w.Body.String())
	}
	if _, err := q.Get(context.Background(), "queued-new"); err != nil {
		t.Fatalf("active task removed by rejected switch: %v", err)
	}
	root, _ := q.GetSetting(context.Background(), downloadRootSetting)
	if root != authorized {
		t.Fatalf("settings changed after rejected switch: root=%q", root)
	}
}

func TestDownloadTaskDeletionRemovesInactiveTaskFilesAndRejectsRunningTask(t *testing.T) {
	h, _, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	for _, task := range []queue.Task{
		{ID: "canceled", AccountID: "a", FileName: "old.bin", TargetPath: filepath.Join(root, "old.bin"), TempPath: filepath.Join(root, "old.bin.part"), Status: queue.StatusCanceled},
		{ID: "canceled-2", AccountID: "b", FileName: "old-2.bin", TargetPath: filepath.Join(root, "old-2.bin"), TempPath: filepath.Join(root, "old-2.bin.part"), Status: queue.StatusCanceled},
		{ID: "running", AccountID: "a", FileName: "live.bin", TargetPath: filepath.Join(root, "live.bin"), TempPath: filepath.Join(root, "live.bin.part"), Status: queue.StatusRunning},
	} {
		if err := q.Add(ctx, task); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(task.TempPath, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := requestJSON(t, h, http.MethodPost, "/api/downloads/actions", map[string]any{"ids": []string{"canceled", "canceled-2"}, "action": "delete"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"updated":2`) {
		t.Fatalf("delete inactive task status=%d body=%s", w.Code, w.Body.String())
	}
	for _, id := range []string{"canceled", "canceled-2"} {
		if _, err := q.Get(ctx, id); err == nil {
			t.Fatalf("inactive task metadata still exists: %s", id)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "old.bin.part")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("inactive partial file still exists: %v", err)
	}
	w = requestJSON(t, h, http.MethodPost, "/api/downloads/actions", map[string]any{"ids": []string{"running"}, "action": "delete"})
	if w.Code != http.StatusConflict {
		t.Fatalf("delete running task status=%d body=%s", w.Code, w.Body.String())
	}
	if _, err := q.Get(ctx, "running"); err != nil {
		t.Fatalf("running task was removed: %v", err)
	}
	blocked := queue.Task{ID: "blocked-batch", AccountID: "b", FileName: "blocked.bin", TargetPath: filepath.Join(root, "blocked.bin"), TempPath: filepath.Join(root, "blocked.bin.part"), Status: queue.StatusCanceled}
	if err := q.Add(ctx, blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blocked.TempPath, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	w = requestJSON(t, h, http.MethodPost, "/api/downloads/actions", map[string]any{"ids": []string{"blocked-batch", "running"}, "action": "delete"})
	if w.Code != http.StatusConflict {
		t.Fatalf("mixed active batch status=%d body=%s", w.Code, w.Body.String())
	}
	if _, err := q.Get(ctx, "blocked-batch"); err != nil {
		t.Fatalf("preflight failure partially deleted metadata: %v", err)
	}
	if _, err := os.Stat(blocked.TempPath); err != nil {
		t.Fatalf("preflight failure partially deleted file: %v", err)
	}
}

func TestDownloadTaskDeletionDeduplicatesSharedFilePaths(t *testing.T) {
	h, _, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	target := filepath.Join(root, "shared.bin")
	temp := target + ".part"
	for _, id := range []string{"duplicate-a", "duplicate-b"} {
		if err := q.Add(ctx, queue.Task{ID: id, AccountID: "a", FileName: "shared.bin", TargetPath: target, TempPath: temp, Status: queue.StatusFailed}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(target, []byte("complete"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(temp, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := requestJSON(t, h, http.MethodPost, "/api/downloads/actions", map[string]any{"ids": []string{"duplicate-a", "duplicate-b"}, "action": "delete"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"updated":2`) {
		t.Fatalf("delete duplicate paths status=%d body=%s", w.Code, w.Body.String())
	}
	for _, id := range []string{"duplicate-a", "duplicate-b"} {
		if _, err := q.Get(ctx, id); err == nil {
			t.Fatalf("duplicate task metadata still exists: %s", id)
		}
	}
	for _, path := range []string{target, temp, filepath.Join(root, downloadTrashDirectory, downloadDeletionJournal)} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("duplicate deletion artifact still exists at %s: %v", path, err)
		}
	}
}

func TestDownloadTaskDeletionPreservesFilesOwnedByUnselectedTask(t *testing.T) {
	h, _, q, root := newLibraryTestApp(t, &fakeTelegram{})
	ctx := context.Background()
	target := filepath.Join(root, "shared.bin")
	temp := target + ".part"
	for _, task := range []queue.Task{
		{ID: "selected", AccountID: "a", FileName: "shared.bin", TargetPath: target, TempPath: temp, Status: queue.StatusFailed},
		{ID: "unselected", AccountID: "a", FileName: "shared.bin", TargetPath: target, TempPath: temp, Status: queue.StatusRunning},
	} {
		if err := q.Add(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{target, temp} {
		if err := os.WriteFile(path, []byte("shared"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := requestJSON(t, h, http.MethodPost, "/api/downloads/actions", map[string]any{"ids": []string{"selected"}, "action": "delete"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"updated":1`) {
		t.Fatalf("delete selected shared path status=%d body=%s", w.Code, w.Body.String())
	}
	if _, err := q.Get(ctx, "selected"); err == nil {
		t.Fatal("selected task metadata still exists")
	}
	if _, err := q.Get(ctx, "unselected"); err != nil {
		t.Fatalf("unselected task metadata was removed: %v", err)
	}
	for _, path := range []string{target, temp} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("shared file owned by unselected task was removed at %s: %v", path, err)
		}
	}
}

type blockingDownloadRoots struct {
	paths   []string
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (p *blockingDownloadRoots) SharedAccessibleFolders(context.Context) ([]string, error) {
	p.once.Do(func() {
		close(p.entered)
		<-p.release
	})
	return append([]string(nil), p.paths...), nil
}

func TestRelativeSelectionAndRootSwitchAreSerialized(t *testing.T) {
	_, cat, q, primary := newLibraryTestApp(t, &fakeTelegram{})
	oldRoot, newRoot := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(oldRoot, "old-only"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := q.SetDownloadLocationUnlessActive(context.Background(), downloadRootSetting, oldRoot, downloadDirectorySetting, ""); err != nil {
		t.Fatal(err)
	}
	provider := &blockingDownloadRoots{paths: []string{oldRoot, newRoot}, entered: make(chan struct{}), release: make(chan struct{})}
	deps := Dependencies{Queue: q, Catalog: cat, Telegram: &fakeTelegram{}, Scheduler: &fakeScheduler{}, DownloadDir: primary, DownloadRoots: provider, Info: Info{Version: "test"}}
	remoteDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPut, "/api/remote/download-directories/selection", strings.NewReader(`{"path":"old-only"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		updateRemoteSelectedDownloadDirectory(w, req, deps)
		remoteDone <- w
	}()
	select {
	case <-provider.entered:
	case <-time.After(time.Second):
		t.Fatal("relative selection did not acquire the root lock")
	}
	rootDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPut, "/api/download-directories/selection", strings.NewReader(`{"root":"`+newRoot+`","path":""}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		updateSelectedDownloadDirectory(w, req, deps)
		rootDone <- w
	}()
	close(provider.release)
	if w := <-remoteDone; w.Code != http.StatusNoContent {
		t.Fatalf("relative selection status=%d body=%s", w.Code, w.Body.String())
	}
	if w := <-rootDone; w.Code != http.StatusNoContent {
		t.Fatalf("root switch status=%d body=%s", w.Code, w.Body.String())
	}
	root, _ := q.GetSetting(context.Background(), downloadRootSetting)
	directory, _ := q.GetSetting(context.Background(), downloadDirectorySetting)
	if root != newRoot || directory != "" {
		t.Fatalf("serialized switch left mixed settings: root=%q directory=%q", root, directory)
	}
}
