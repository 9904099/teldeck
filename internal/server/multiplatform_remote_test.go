package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/remote"
	"github.com/9904099/teldeck/internal/tgclient"
)

func TestMultiPlatformArbitraryDirectoryRegistrationAndSelection(t *testing.T) {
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

	defaultRoot := filepath.Join(dir, "default-downloads")
	otherDriveRoot := filepath.Join(dir, "drive-d", "TelegramMedia")
	h := NewApp(Dependencies{
		Queue:                q,
		Catalog:              cat,
		Telegram:             &fakeTelegram{},
		Scheduler:            &fakeScheduler{},
		DownloadDir:          defaultRoot,
		AllowAnyDownloadRoot: true,
		Info:                 Info{Version: "2.1.0", NodeName: "WinPC"},
	})

	// Registering and selecting an arbitrary directory outside defaultRoot succeeds when AllowAnyDownloadRoot=true.
	res := requestJSON(t, h, http.MethodPost, "/api/download-directories/roots", map[string]any{
		"path":   otherDriveRoot,
		"select": true,
		"create": true,
	})
	if res.Code != http.StatusCreated {
		t.Fatalf("register custom root status=%d body=%s", res.Code, res.Body.String())
	}

	listRes := requestJSON(t, h, http.MethodGet, "/api/download-directories?mode=roots", nil)
	if listRes.Code != http.StatusOK {
		t.Fatalf("list roots status=%d body=%s", listRes.Code, listRes.Body.String())
	}
	var listed downloadDirectoryList
	if err := json.Unmarshal(listRes.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if !listed.AllowAnyRoot || listed.FnOS {
		t.Fatalf("unexpected capability flags: %+v", listed)
	}
	if listed.Root == defaultRoot || !strings.HasSuffix(listed.Root, "TelegramMedia") {
		t.Fatalf("active root did not switch to custom directory: %+v", listed)
	}
}

func TestRemoteClientCanBrowseChatsMediaSubdirectoriesAndEnqueueWithoutLocalTelegramLogin(t *testing.T) {
	dir := t.TempDir()
	cat, err := catalog.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	q, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	remoteStore, err := remote.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { remoteStore.Close(); q.Close(); cat.Close() })

	ctx := context.Background()
	if err := cat.UpsertChats(ctx, []catalog.Chat{{AccountID: "primary", ID: 88, Kind: "channel", Title: "4K Movies"}}); err != nil {
		t.Fatal(err)
	}
	media := catalog.Media{AccountID: "primary", ChatID: 88, MessageID: 12, FileName: "dune.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 4096, Date: time.Now().UTC(), LocationType: "document", FileID: 99}
	if err := cat.UpsertMedia(ctx, []catalog.Media{media}); err != nil {
		t.Fatal(err)
	}

	tg := &fakeTelegram{
		state:   tgclient.State{AccountID: "primary", Status: "authorized", UserID: 10001, DisplayName: "NAS Owner"},
		resolve: media,
	}
	downloadRoot := filepath.Join(dir, "downloads")
	if err := os.MkdirAll(downloadRoot, 0o750); err != nil {
		t.Fatal(err)
	}
	h := NewApp(Dependencies{
		Queue:       q,
		Catalog:     cat,
		Remote:      remoteStore,
		Telegram:    tg,
		Scheduler:   &fakeScheduler{},
		DownloadDir: downloadRoot,
		Info:        Info{Version: "2.1.0", NodeName: "飞牛 NAS"},
	})

	pairRes := requestJSON(t, h, http.MethodPost, "/api/device-pairings", map[string]string{"account_id": "primary"})
	if pairRes.Code != http.StatusCreated {
		t.Fatalf("create pairing status=%d body=%s", pairRes.Code, pairRes.Body.String())
	}
	var pairing remote.Pairing
	_ = json.Unmarshal(pairRes.Body.Bytes(), &pairing)

	// Claim without telegram_user_id (code-only pairing from Android / Windows remote mode).
	claimRes := requestJSON(t, h, http.MethodPost, "/api/device-pairings/claim", map[string]any{
		"code": pairing.Code,
		"name": "Android Phone",
	})
	if claimRes.Code != http.StatusCreated {
		t.Fatalf("claim status=%d body=%s", claimRes.Code, claimRes.Body.String())
	}
	var claimed struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(claimRes.Body.Bytes(), &claimed)

	remoteReq := func(method, path, body string) *httptest.ResponseRecorder {
		var reader *strings.Reader
		if body != "" {
			reader = strings.NewReader(body)
		} else {
			reader = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("Authorization", "Bearer "+claimed.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if r := remoteReq(http.MethodGet, "/api/remote/chats", ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "4K Movies") {
		t.Fatalf("remote chats status=%d body=%s", r.Code, r.Body.String())
	}
	if r := remoteReq(http.MethodGet, "/api/remote/chats/88/media", ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "dune.mp4") {
		t.Fatalf("remote media status=%d body=%s", r.Code, r.Body.String())
	}
	if r := remoteReq(http.MethodPost, "/api/remote/download-directories", `{"path":"电影/科幻"}`); r.Code != http.StatusCreated {
		t.Fatalf("remote mkdir status=%d body=%s", r.Code, r.Body.String())
	}
	if r := remoteReq(http.MethodGet, "/api/remote/download-directories/children?path=电影", ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "科幻") {
		t.Fatalf("remote children status=%d body=%s", r.Code, r.Body.String())
	}
	if r := remoteReq(http.MethodPost, "/api/remote/downloads", `{"directory":"电影/科幻","file_name":"沙丘4K.mp4","flat":true,"items":[{"chat_id":88,"message_id":12,"idempotency_key":"k1"}]}`); r.Code != http.StatusCreated {
		t.Fatalf("remote enqueue status=%d body=%s", r.Code, r.Body.String())
	}
	tasks, err := q.List(ctx)
	if err != nil || len(tasks) != 1 || tasks[0].TargetPath != filepath.Join(downloadRoot, "电影", "科幻", "沙丘4K.mp4") {
		t.Fatalf("unexpected remote task target: %+v err=%v", tasks, err)
	}
}
