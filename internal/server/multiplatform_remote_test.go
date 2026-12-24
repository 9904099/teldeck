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

func TestMultiChatMediaSearchDownloadedFilterConversationFilterAndCrossChatBatchEnqueue(t *testing.T) {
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
	now := time.Now().UTC()
	if err := cat.UpsertChats(ctx, []catalog.Chat{
		{AccountID: "primary", ID: 101, Kind: "channel", Title: "纪录片频道"},
		{AccountID: "primary", ID: 202, Kind: "group", Title: "无损音乐群"},
		{AccountID: "primary", ID: 303, Kind: "channel", Title: "其他归档"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := cat.UpsertMedia(ctx, []catalog.Media{
		{AccountID: "primary", ChatID: 101, MessageID: 11, FileName: "planet_ep1.mkv", MIMEType: "video/x-matroska", MediaType: "video", Size: 2048, Date: now, LocationType: "document", FileID: 10111},
		{AccountID: "primary", ChatID: 101, MessageID: 12, FileName: "planet_ep2_done.mkv", MIMEType: "video/x-matroska", MediaType: "video", Size: 2048, Date: now.Add(time.Second), LocationType: "document", FileID: 10112},
		{AccountID: "primary", ChatID: 202, MessageID: 21, FileName: "symphony.flac", MIMEType: "audio/flac", MediaType: "audio", Size: 1024, Date: now.Add(2 * time.Second), LocationType: "document", FileID: 20221},
		{AccountID: "primary", ChatID: 303, MessageID: 31, FileName: "ignored.zip", MIMEType: "application/zip", MediaType: "archive", Size: 512, Date: now.Add(3 * time.Second), LocationType: "document", FileID: 30331},
	}); err != nil {
		t.Fatal(err)
	}
	if err := cat.SetDownloaded(ctx, "primary", 101, 12, true); err != nil {
		t.Fatal(err)
	}
	if err := cat.UpsertMessages(ctx, []catalog.Message{
		{AccountID: "primary", ChatID: 101, ID: 10, Date: now.Add(-time.Second), Text: "纯文本通知"},
		{AccountID: "primary", ChatID: 101, ID: 11, Date: now, Text: "第一集 4K"},
		{AccountID: "primary", ChatID: 101, ID: 12, Date: now.Add(time.Second), Text: "第二集 已下载"},
	}); err != nil {
		t.Fatal(err)
	}

	downloadRoot := filepath.Join(dir, "downloads")
	if err := os.MkdirAll(downloadRoot, 0o750); err != nil {
		t.Fatal(err)
	}
	h := NewApp(Dependencies{
		Queue:       q,
		Catalog:     cat,
		Remote:      remoteStore,
		Telegram:    &fakeTelegram{state: tgclient.State{AccountID: "primary", Status: "authorized", UserID: 10001}},
		Scheduler:   &fakeScheduler{},
		DownloadDir: downloadRoot,
		Info:        Info{Version: "2.2.0", NodeName: "飞牛 NAS"},
	})

	// 1. Multi-chat media search + downloaded=false excludes downloaded items & unselected chats and returns chat_title.
	mediaRes := requestJSON(t, h, http.MethodGet, "/api/accounts/primary/media?chats=101,202&downloaded=false", nil)
	if mediaRes.Code != http.StatusOK {
		t.Fatalf("multi-chat media status=%d body=%s", mediaRes.Code, mediaRes.Body.String())
	}
	var mediaPayload struct {
		Items []catalog.Media `json:"items"`
		Total int             `json:"total"`
	}
	if err := json.Unmarshal(mediaRes.Body.Bytes(), &mediaPayload); err != nil {
		t.Fatal(err)
	}
	if len(mediaPayload.Items) != 2 || mediaPayload.Total != 2 {
		t.Fatalf("expected 2 undownloaded items across chats 101 & 202, got %d/%d: %+v", len(mediaPayload.Items), mediaPayload.Total, mediaPayload.Items)
	}
	for _, it := range mediaPayload.Items {
		if it.Downloaded || it.ChatID == 303 || it.ChatTitle == "" {
			t.Fatalf("unexpected media item in filtered multi-chat result: %+v", it)
		}
	}

	// 2. Conversation message filtering: media_only=true & downloaded=false leaves only message 11.
	msgRes := requestJSON(t, h, http.MethodGet, "/api/accounts/primary/chats/101/messages?media_only=true&downloaded=false&q=第一集", nil)
	if msgRes.Code != http.StatusOK {
		t.Fatalf("filtered messages status=%d body=%s", msgRes.Code, msgRes.Body.String())
	}
	var msgPayload struct {
		Items []catalog.Message `json:"items"`
		Total int               `json:"total"`
	}
	if err := json.Unmarshal(msgRes.Body.Bytes(), &msgPayload); err != nil {
		t.Fatal(err)
	}
	if len(msgPayload.Items) != 1 || msgPayload.Total != 1 || msgPayload.Items[0].ID != 11 || msgPayload.Items[0].Media == nil {
		t.Fatalf("expected only undownloaded media message 11, got: %+v", msgPayload)
	}

	// 3. Cross-chat selection, summary, and batch download enqueue.
	selRes := requestJSON(t, h, http.MethodPost, "/api/accounts/primary/media/selection", map[string]any{
		"selected": true,
		"items": []map[string]any{
			{"chat_id": 101, "message_id": 11},
			{"chat_id": 202, "message_id": 21},
		},
	})
	if selRes.Code != http.StatusOK {
		t.Fatalf("cross-chat selection status=%d body=%s", selRes.Code, selRes.Body.String())
	}
	sumRes := requestJSON(t, h, http.MethodGet, "/api/accounts/primary/media/selection/summary?chats=101,202&preview=1", nil)
	if sumRes.Code != http.StatusOK || !strings.Contains(sumRes.Body.String(), `"count":2`) {
		t.Fatalf("cross-chat summary status=%d body=%s", sumRes.Code, sumRes.Body.String())
	}
	enqRes := requestJSON(t, h, http.MethodPost, "/api/accounts/primary/downloads", map[string]any{
		"items": []map[string]any{
			{"chat_id": 101, "message_id": 11},
			{"chat_id": 202, "message_id": 21},
		},
		"flat": true,
	})
	if enqRes.Code != http.StatusCreated {
		t.Fatalf("cross-chat enqueue status=%d body=%s", enqRes.Code, enqRes.Body.String())
	}
	tasks, err := q.List(ctx)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("expected 2 queued cross-chat tasks, got %d err=%v", len(tasks), err)
	}

	// 4. Remote endpoint parity for multi-chat media search and message filtering.
	pairRes := requestJSON(t, h, http.MethodPost, "/api/device-pairings", map[string]string{"account_id": "primary"})
	var pairing remote.Pairing
	_ = json.Unmarshal(pairRes.Body.Bytes(), &pairing)
	claimRes := requestJSON(t, h, http.MethodPost, "/api/device-pairings/claim", map[string]any{"code": pairing.Code, "name": "WinClient"})
	var claimed struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(claimRes.Body.Bytes(), &claimed)

	reqRemote := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+claimed.Token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if r := reqRemote("/api/remote/media?chats=101,202&downloaded=false"); r.Code != http.StatusOK || strings.Contains(r.Body.String(), "planet_ep2_done.mkv") || !strings.Contains(r.Body.String(), "纪录片频道") {
		t.Fatalf("remote multi-chat media status=%d body=%s", r.Code, r.Body.String())
	}
	if r := reqRemote("/api/remote/chats/101/messages?media_only=true&downloaded=false"); r.Code != http.StatusOK || strings.Contains(r.Body.String(), "纯文本通知") || strings.Contains(r.Body.String(), "planet_ep2_done.mkv") {
		t.Fatalf("remote filtered messages status=%d body=%s", r.Code, r.Body.String())
	}
}
