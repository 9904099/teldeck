package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/queue"
)

type staticRootsProvider []string

func (p staticRootsProvider) SharedAccessibleFolders(context.Context) ([]string, error) {
	return append([]string(nil), p...), nil
}

func TestDownloadDirectoryChildrenLazyListingAndCrossRootSelection(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "downloads")
	extra := filepath.Join(dir, "media_library")
	for _, p := range []string{
		filepath.Join(primary, "alpha"),
		filepath.Join(extra, "movie", "2026"),
		filepath.Join(extra, "other", "短剧"),
		filepath.Join(extra, "tv"),
		filepath.Join(extra, downloadTrashDirectory),
	} {
		if err := os.MkdirAll(p, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(extra, "video.mp4"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(primary, filepath.Join(extra, "linked")); err != nil {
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
	app := NewApp(Dependencies{
		Queue:         q,
		Catalog:       cat,
		Telegram:      &fakeTelegram{},
		Scheduler:     &fakeScheduler{},
		DownloadDir:   primary,
		DownloadRoots: staticRootsProvider{extra},
		Info:          Info{Version: "test"},
	})

	// Browsing the extra authorized root must work without switching the active root first.
	w := requestJSON(t, app, http.MethodGet, "/api/download-directories/children?root="+url.QueryEscape(extra), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("children extra root: %d %s", w.Code, w.Body.String())
	}
	var resp downloadDirectoryChildren
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Root != extra || resp.Path != "" || !resp.Writable || len(resp.Items) != 3 {
		t.Fatalf("unexpected children: %+v", resp)
	}
	// Only immediate readable non-symlink directories (movie, other, tv) appear.
	if resp.Items[0].Name != "movie" || !resp.Items[0].HasChildren || resp.Items[2].Name != "tv" || resp.Items[2].HasChildren {
		t.Fatalf("unexpected item metadata: %+v", resp.Items)
	}

	// Second level inside extra root.
	w = requestJSON(t, app, http.MethodGet, "/api/download-directories/children?root="+url.QueryEscape(extra)+"&path=other", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("children nested: %d %s", w.Code, w.Body.String())
	}
	resp = downloadDirectoryChildren{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || len(resp.Items) != 1 || resp.Items[0].Path != "other/短剧" {
		t.Fatalf("nested children=%+v err=%v", resp, err)
	}

	// Reject unauthorized root and path escape.
	if w := requestJSON(t, app, http.MethodGet, "/api/download-directories/children?root="+url.QueryEscape(t.TempDir()), nil); w.Code != http.StatusBadRequest {
		t.Fatalf("unauthorized root accepted: %d", w.Code)
	}
	if w := requestJSON(t, app, http.MethodGet, "/api/download-directories/children?root="+url.QueryEscape(extra)+"&path=../downloads", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("traversal accepted: %d", w.Code)
	}

	// Creating a folder in the browsed extra root works before switching.
	if w := requestJSON(t, app, http.MethodPost, "/api/download-directories", map[string]string{"root": extra, "path": "other/新建"}); w.Code != http.StatusCreated {
		t.Fatalf("cross-root mkdir: %d %s", w.Code, w.Body.String())
	}

	// Selecting root + nested subdirectory succeeds in one atomic request.
	if w := requestJSON(t, app, http.MethodPut, "/api/download-directories/selection", map[string]string{"root": extra, "path": "other/新建"}); w.Code != http.StatusNoContent {
		t.Fatalf("cross-root select: %d %s", w.Code, w.Body.String())
	}
	gotRoot, _ := q.GetSetting(context.Background(), downloadRootSetting)
	gotDir, _ := q.GetSetting(context.Background(), downloadDirectorySetting)
	if gotRoot != extra || gotDir != "other/新建" {
		t.Fatalf("persisted=(%q,%q) want=(%q,%q)", gotRoot, gotDir, extra, "other/新建")
	}

	// mode=roots returns roots without walking the disk.
	w = requestJSON(t, app, http.MethodGet, "/api/download-directories?mode=roots", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("mode=roots: %d %s", w.Code, w.Body.String())
	}
	var rootsResp downloadDirectoryList
	if err := json.Unmarshal(w.Body.Bytes(), &rootsResp); err != nil || len(rootsResp.Directories) != 0 || rootsResp.Root != extra {
		t.Fatalf("mode=roots payload=%+v err=%v", rootsResp, err)
	}

	// X-Directory-Mode: roots header also skips disk walk while preserving the URL.
	req, _ := http.NewRequest(http.MethodGet, "/api/download-directories", nil)
	req.Header.Set("X-Directory-Mode", "roots")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("header mode=roots: %d %s", rec.Code, rec.Body.String())
	}
	rootsResp = downloadDirectoryList{}
	if err := json.Unmarshal(rec.Body.Bytes(), &rootsResp); err != nil || len(rootsResp.Directories) != 0 || rootsResp.Root != extra || rootsResp.Selected != "other/新建" {
		t.Fatalf("header mode=roots payload=%+v err=%v", rootsResp, err)
	}
}
