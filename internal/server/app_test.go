package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/account"
	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/netproxy"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/remote"
	"github.com/9904099/teldeck/internal/tgclient"
	"golang.org/x/crypto/bcrypt"
)

func TestSecurityHeadersAllowOnlyConfiguredFrameAncestor(t *testing.T) {
	h := sameOrigin(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), "https://nas.example.com")
	r := httptest.NewRequest(http.MethodGet, "https://teldeck.example.com/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	want := "frame-ancestors https://nas.example.com"
	if got := w.Header().Get("Content-Security-Policy"); !strings.Contains(got, want) || strings.Contains(got, "frame-ancestors 'none'") {
		t.Fatalf("Content-Security-Policy = %q", got)
	}
}

func TestClientIPTrustsRealIPOnlyFromLoopbackProxy(t *testing.T) {
	proxied := httptest.NewRequest(http.MethodPost, "https://teldeck.example.com/api/auth/login", nil)
	proxied.RemoteAddr = "127.0.0.1:4242"
	proxied.Header.Set("X-Real-IP", "203.0.113.25")
	if got := clientIP(proxied); got != "203.0.113.25" {
		t.Fatalf("proxied clientIP = %q", got)
	}
	direct := httptest.NewRequest(http.MethodPost, "https://teldeck.example.com/api/auth/login", nil)
	direct.RemoteAddr = "192.0.2.50:4242"
	direct.Header.Set("X-Real-IP", "203.0.113.25")
	if got := clientIP(direct); got != "192.0.2.50" {
		t.Fatalf("direct clientIP trusted spoofed header: %q", got)
	}
}

type fakeTelegram struct {
	accounts      []account.Public
	state         tgclient.State
	saved         account.Credentials
	proxyUpdate   string
	phone         string
	code          string
	resolved      []remote.MediaReference
	resolve       catalog.Media
	resolveChatID int64
	resolveErr    error
	resolveErrAt  int
}

type blockingTelegram struct {
	*fakeTelegram
	started chan struct{}
	release chan struct{}
	calls   int
	mu      sync.Mutex
}

func (f *blockingTelegram) SyncMedia(ctx context.Context, _ string, _ int64) (int, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	close(f.started)
	select {
	case <-f.release:
		return 3, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

type switchingTelegram struct {
	*fakeTelegram
	started  chan int64
	canceled chan int64
	mu       sync.Mutex
	active   int
	maximum  int
}

func (f *switchingTelegram) SyncMedia(ctx context.Context, _ string, chatID int64) (int, error) {
	f.mu.Lock()
	f.active++
	if f.active > f.maximum {
		f.maximum = f.active
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
	f.started <- chatID
	if chatID == 7 {
		<-ctx.Done()
		f.canceled <- chatID
		time.Sleep(75 * time.Millisecond)
		return 0, ctx.Err()
	}
	return 2, nil
}

type shutdownTelegram struct {
	*fakeTelegram
	started  chan struct{}
	finished chan struct{}
}

func (f *shutdownTelegram) SyncMedia(ctx context.Context, _ string, _ int64) (int, error) {
	close(f.started)
	<-ctx.Done()
	time.Sleep(25 * time.Millisecond)
	close(f.finished)
	return 0, ctx.Err()
}

func (f *fakeTelegram) Accounts() ([]account.Public, error) { return f.accounts, nil }
func (f *fakeTelegram) SaveAccount(c account.Credentials) error {
	f.saved = c
	f.accounts = []account.Public{c.Public()}
	return nil
}
func (f *fakeTelegram) Start(context.Context, string) (tgclient.State, error)   { return f.state, nil }
func (f *fakeTelegram) Status(string) tgclient.State                            { return f.state }
func (f *fakeTelegram) StartQR(context.Context, string) (tgclient.State, error) { return f.state, nil }
func (f *fakeTelegram) StartPhone(_ context.Context, _ string, phone string) (tgclient.State, error) {
	f.phone = phone
	return f.state, nil
}
func (f *fakeTelegram) SubmitCode(_ context.Context, _ string, code string) (tgclient.State, error) {
	f.code = code
	return f.state, nil
}
func (f *fakeTelegram) SubmitPassword(context.Context, string, string) (tgclient.State, error) {
	return f.state, nil
}
func (f *fakeTelegram) Logout(context.Context, string) error { return nil }

// UpdateProxy 模拟真实 Service 的校验语义：账号必须存在，代理地址必须能被
// netproxy 解析（与建连同一套规则），成功后反映到账号公开视图。
func (f *fakeTelegram) UpdateProxy(id, proxyURL string) (account.Public, error) {
	for i := range f.accounts {
		if f.accounts[i].ID != id {
			continue
		}
		proxyURL = strings.TrimSpace(proxyURL)
		if proxyURL != "" {
			if _, err := netproxy.DialFunc(proxyURL); err != nil {
				return account.Public{}, fmt.Errorf("proxy URL: %w", err)
			}
		}
		f.proxyUpdate = proxyURL
		f.accounts[i].ProxyConfigured = proxyURL != ""
		return f.accounts[i], nil
	}
	return account.Public{}, fmt.Errorf("account %q not found", id)
}
func (f *fakeTelegram) SyncChats(context.Context, string) (int, error)        { return 2, nil }
func (f *fakeTelegram) SyncMedia(context.Context, string, int64) (int, error) { return 3, nil }
func (f *fakeTelegram) ResolveRemoteMedia(_ context.Context, accountID string, chatID, messageID int64) (catalog.Media, error) {
	f.resolved = append(f.resolved, remote.MediaReference{ChatID: chatID, MessageID: messageID})
	if f.resolveErr != nil && (f.resolveErrAt == 0 || len(f.resolved) == f.resolveErrAt) {
		return catalog.Media{}, f.resolveErr
	}
	media := f.resolve
	media.AccountID, media.ChatID, media.MessageID = accountID, chatID, messageID
	if media.ChatID < 0 {
		media.ChatID = -media.ChatID
	}
	if f.resolveChatID != 0 {
		media.ChatID = f.resolveChatID
	}
	return media, nil
}

type fakeScheduler struct {
	action, id string
	count      int
}

func (f *fakeScheduler) Pause(_ context.Context, id string) error {
	f.action, f.id = "pause", id
	f.count++
	return nil
}
func (f *fakeScheduler) Resume(_ context.Context, id string) error {
	f.action, f.id = "resume", id
	f.count++
	return nil
}
func (f *fakeScheduler) Cancel(_ context.Context, id string) error {
	f.action, f.id = "cancel", id
	f.count++
	return nil
}
func (f *fakeScheduler) Retry(_ context.Context, id string) error {
	f.action, f.id = "retry", id
	f.count++
	return nil
}
func (f *fakeScheduler) Notify() {}

func testApp(t *testing.T) (http.Handler, *catalog.Store, *queue.Store, *fakeTelegram, *fakeScheduler) {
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
	tg := &fakeTelegram{state: tgclient.State{AccountID: "a", Status: "waiting_scan", QRURL: "tg://login?token=abc", QRExpires: time.Now().Add(time.Minute)}}
	sch := &fakeScheduler{}
	return NewApp(Dependencies{Queue: q, Catalog: cat, Telegram: tg, Scheduler: sch, DownloadDir: filepath.Join(dir, "downloads"), Info: Info{Version: "test"}}), cat, q, tg, sch
}

func requestJSON(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(data))
	if path == "/api/auth/login" {
		r.Header.Set("Origin", "http://example.com")
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAccountAPIStoresSecretsButNeverReturnsThem(t *testing.T) {
	h, _, _, tg, _ := testApp(t)
	w := requestJSON(t, h, http.MethodPost, "/api/accounts", map[string]any{"id": "a", "label": "A", "api_id": 123, "api_hash": "top-secret", "proxy_url": "socks5://user:pass@127.0.0.1:1080"})
	if w.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "top-secret") || strings.Contains(w.Body.String(), "pass") {
		t.Fatalf("secret leaked: %s", w.Body.String())
	}
	if tg.saved.APIHash != "top-secret" {
		t.Fatal("credential not passed to store")
	}
	w = requestJSON(t, h, http.MethodGet, "/api/accounts", nil)
	if strings.Contains(w.Body.String(), "top-secret") || strings.Contains(w.Body.String(), "proxy_url") {
		t.Fatalf("list leaked: %s", w.Body.String())
	}
}

func TestQRImageEndpointReturnsPNGWithoutExposingCredential(t *testing.T) {
	h, _, _, _, _ := testApp(t)
	w := requestJSON(t, h, http.MethodGet, "/api/accounts/a/qr.png", nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || len(w.Body.Bytes()) < 8 || string(w.Body.Bytes()[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("status=%d content=%q bytes=%x", w.Code, w.Header().Get("Content-Type"), w.Body.Bytes()[:min(8, len(w.Body.Bytes()))])
	}
}

func TestPhoneCodeLoginDoesNotEchoSensitiveInput(t *testing.T) {
	h, _, _, tg, _ := testApp(t)
	w := requestJSON(t, h, http.MethodPost, "/api/accounts/a/phone", map[string]string{"phone": "+8613800000000"})
	if w.Code != http.StatusAccepted || tg.phone != "+8613800000000" || strings.Contains(w.Body.String(), "+8613800000000") {
		t.Fatalf("phone status=%d body=%s stored=%q", w.Code, w.Body.String(), tg.phone)
	}
	w = requestJSON(t, h, http.MethodPost, "/api/accounts/a/code", map[string]string{"code": "12345"})
	if w.Code != http.StatusOK || tg.code != "12345" || strings.Contains(w.Body.String(), "12345") {
		t.Fatalf("code status=%d body=%s stored=%q", w.Code, w.Body.String(), tg.code)
	}
}

func TestMediaSearchSelectionAndQueueSelectedAreEndToEnd(t *testing.T) {
	h, cat, q, _, _ := testApp(t)
	ctx := context.Background()
	if err := cat.UpsertChats(ctx, []catalog.Chat{{AccountID: "a", ID: 7, Kind: "channel", Title: "Movies"}}); err != nil {
		t.Fatal(err)
	}
	if err := cat.UpsertMedia(ctx, []catalog.Media{{AccountID: "a", ChatID: 7, MessageID: 9, FileName: "../clip.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 100, Date: time.Now().UTC(), LocationType: "document", FileID: 1}}); err != nil {
		t.Fatal(err)
	}
	w := requestJSON(t, h, http.MethodPut, "/api/accounts/a/chats/7/media/9/selection", map[string]bool{"selected": true})
	if w.Code != http.StatusNoContent {
		t.Fatalf("select status=%d %s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodGet, "/api/accounts/a/chats/7/media?q=clip&type=video", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "clip.mp4") {
		t.Fatalf("search=%d %s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/downloads", nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("queue=%d %s", w.Code, w.Body.String())
	}
	tasks, err := q.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].FileName != "clip.mp4" || strings.Contains(tasks[0].TargetPath, "..") {
		t.Fatalf("tasks=%+v", tasks)
	}
}

func TestBulkSelectionHonorsCompleteMediaFilters(t *testing.T) {
	h, cat, _, _, _ := testApp(t)
	ctx := context.Background()
	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	items := []catalog.Media{
		{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "match.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 200, Date: now},
		{AccountID: "a", ChatID: 7, MessageID: 2, FileName: "small.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 10, Date: now},
		{AccountID: "a", ChatID: 7, MessageID: 3, FileName: "old.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 200, Date: now.Add(-48 * time.Hour)},
	}
	if err := cat.UpsertMedia(ctx, items); err != nil {
		t.Fatal(err)
	}
	w := requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/selection", map[string]any{
		"selected": true, "types": []string{"video"}, "min_size": 100,
		"date_from": now.Add(-time.Hour), "date_to": now.Add(time.Hour),
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"updated":1`) {
		t.Fatalf("filtered selection status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/selection", map[string]any{"selected": true, "message_ids": []int64{2, 3}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"updated":2`) {
		t.Fatalf("page selection status=%d body=%s", w.Code, w.Body.String())
	}
	selected, err := cat.ListSelected(ctx, "a", 7)
	if err != nil || len(selected) != 3 {
		t.Fatalf("selected=%+v err=%v", selected, err)
	}
	w = requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/selection", map[string]any{"selected": false, "message_ids": []int64{}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("empty page selection status=%d body=%s", w.Code, w.Body.String())
	}
	selected, err = cat.ListSelected(ctx, "a", 7)
	if err != nil || len(selected) != 3 {
		t.Fatalf("empty message_ids changed broad selection: selected=%+v err=%v", selected, err)
	}
}

func TestBulkSelectionDatabaseFailureIsInternalAndRedacted(t *testing.T) {
	h, cat, _, _, _ := testApp(t)
	if err := cat.Close(); err != nil {
		t.Fatal(err)
	}
	w := requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/selection", map[string]any{"selected": true, "message_ids": []int64{1}})
	if w.Code != http.StatusInternalServerError || strings.TrimSpace(w.Body.String()) != `{"error":"request failed"}` {
		t.Fatalf("database failure status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestPreviewContextEndpointIsScopedToConversation(t *testing.T) {
	h, cat, _, _, _ := testApp(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := cat.UpsertMedia(ctx, []catalog.Media{
		{AccountID: "a", ChatID: 7, MessageID: 2, FileName: "new.mp4", MIMEType: "video/mp4", MediaType: "video", Date: now},
		{AccountID: "a", ChatID: 7, MessageID: 1, FileName: "old.jpg", MIMEType: "image/jpeg", MediaType: "photo", Date: now.Add(-time.Minute)},
	}); err != nil {
		t.Fatal(err)
	}
	w := requestJSON(t, h, http.MethodGet, "/api/accounts/a/chats/7/media/2/preview-context", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"message_id":1`) {
		t.Fatalf("preview context status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodGet, "/api/accounts/a/chats/8/media/2/preview-context", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-chat preview context status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestDownloadActionRoutesToScheduler(t *testing.T) {
	h, _, _, _, sch := testApp(t)
	w := requestJSON(t, h, http.MethodPost, "/api/downloads/task-1/action", map[string]string{"action": "pause"})
	if w.Code != http.StatusNoContent || sch.action != "pause" || sch.id != "task-1" {
		t.Fatalf("status=%d action=%s id=%s", w.Code, sch.action, sch.id)
	}
}

func TestRemoteDevicePairsByTelegramIdentityAndQueuesThroughNASSession(t *testing.T) {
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
	tg := &fakeTelegram{
		state:   tgclient.State{AccountID: "primary", Status: "authorized", UserID: 9904099, DisplayName: "Owner"},
		resolve: catalog.Media{FileName: "clip.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 123, LocationType: "document", FileID: 7},
	}
	sch := &fakeScheduler{}
	h := NewApp(Dependencies{Queue: q, Catalog: cat, Remote: remoteStore, Telegram: tg, Scheduler: sch, DownloadDir: filepath.Join(dir, "downloads"), Info: Info{Version: "test", NodeName: "飞牛 NAS"}})

	pair := requestJSON(t, h, http.MethodPost, "/api/device-pairings", map[string]string{"account_id": "primary"})
	if pair.Code != http.StatusCreated {
		t.Fatalf("pair status=%d body=%s", pair.Code, pair.Body.String())
	}
	var pairing remote.Pairing
	if err := json.Unmarshal(pair.Body.Bytes(), &pairing); err != nil {
		t.Fatal(err)
	}
	claim := requestJSON(t, h, http.MethodPost, "/api/device-pairings/claim", map[string]any{"code": pairing.Code, "name": "Xiaomi 15", "telegram_user_id": 9904099})
	if claim.Code != http.StatusCreated {
		t.Fatalf("claim status=%d body=%s", claim.Code, claim.Body.String())
	}
	var claimed struct {
		Token  string        `json:"token"`
		Device remote.Device `json:"device"`
	}
	if err := json.Unmarshal(claim.Body.Bytes(), &claimed); err != nil {
		t.Fatal(err)
	}
	mobileDirectory := filepath.Join(dir, "downloads", "手机任务")
	if err := os.MkdirAll(mobileDirectory, 0o750); err != nil {
		t.Fatal(err)
	}
	directoriesRequest := httptest.NewRequest(http.MethodGet, "/api/remote/download-directories", nil)
	directoriesRequest.Header.Set("Authorization", "Bearer "+claimed.Token)
	directoriesResponse := httptest.NewRecorder()
	h.ServeHTTP(directoriesResponse, directoriesRequest)
	if directoriesResponse.Code != http.StatusOK || !strings.Contains(directoriesResponse.Body.String(), "手机任务") || strings.Contains(directoriesResponse.Body.String(), `"root"`) {
		t.Fatalf("remote directories status=%d body=%s", directoriesResponse.Code, directoriesResponse.Body.String())
	}
	rootRequest := httptest.NewRequest(http.MethodPut, "/api/remote/download-directories/selection", strings.NewReader(`{"root":"/vol1/private","path":""}`))
	rootRequest.Header.Set("Content-Type", "application/json")
	rootRequest.Header.Set("Authorization", "Bearer "+claimed.Token)
	rootResponse := httptest.NewRecorder()
	h.ServeHTTP(rootResponse, rootRequest)
	if rootResponse.Code != http.StatusForbidden {
		t.Fatalf("remote root selection status=%d body=%s", rootResponse.Code, rootResponse.Body.String())
	}
	selectionRequest := httptest.NewRequest(http.MethodPut, "/api/remote/download-directories/selection", strings.NewReader(`{"path":"手机任务"}`))
	selectionRequest.Header.Set("Content-Type", "application/json")
	selectionRequest.Header.Set("Authorization", "Bearer "+claimed.Token)
	selectionResponse := httptest.NewRecorder()
	h.ServeHTTP(selectionResponse, selectionRequest)
	if selectionResponse.Code != http.StatusNoContent {
		t.Fatalf("remote directory selection status=%d body=%s", selectionResponse.Code, selectionResponse.Body.String())
	}
	request := httptest.NewRequest(http.MethodPost, "/api/remote/downloads", strings.NewReader(`{"items":[{"chat_id":-55,"message_id":9,"file_name":"phone-name.mp4","expected_size":123,"idempotency_key":"xiaomi15-55-9"}]}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+claimed.Token)
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("remote queue status=%d body=%s", response.Code, response.Body.String())
	}
	tasks, err := q.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].AccountID != "primary" || tasks[0].ChatID != 55 || tasks[0].MessageID != 9 || tasks[0].FileName != "clip.mp4" || !strings.Contains(tasks[0].TargetPath, filepath.Join("手机任务", "primary")) {
		t.Fatalf("tasks=%+v", tasks)
	}
	if len(tg.resolved) != 1 || tg.resolved[0].ChatID != -55 {
		t.Fatalf("NAS session was not used to resolve the source: %+v", tg.resolved)
	}
	tg.resolveChatID = 66
	mismatched := httptest.NewRequest(http.MethodPost, "/api/remote/downloads", strings.NewReader(`{"items":[{"chat_id":-55,"message_id":10,"idempotency_key":"wrong-chat"}]}`))
	mismatched.Header.Set("Content-Type", "application/json")
	mismatched.Header.Set("Authorization", "Bearer "+claimed.Token)
	mismatchedResponse := httptest.NewRecorder()
	h.ServeHTTP(mismatchedResponse, mismatched)
	if mismatchedResponse.Code != http.StatusBadGateway {
		t.Fatalf("mismatched chat status=%d body=%s", mismatchedResponse.Code, mismatchedResponse.Body.String())
	}
}

func TestRemoteDownloadRejectsProtectedContentBeforeQueueInsert(t *testing.T) {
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
	tg := &fakeTelegram{state: tgclient.State{AccountID: "primary", Status: "authorized", UserID: 9904099}, resolve: catalog.Media{FileName: "allowed.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 123, LocationType: "document", FileID: 7}, resolveErr: remote.ErrProtectedContent, resolveErrAt: 2}
	h := NewApp(Dependencies{Queue: q, Catalog: cat, Remote: remoteStore, Telegram: tg, Scheduler: &fakeScheduler{}, DownloadDir: filepath.Join(dir, "downloads"), Info: Info{Version: "test", NodeName: "NAS"}})
	pair := requestJSON(t, h, http.MethodPost, "/api/device-pairings", map[string]string{"account_id": "primary"})
	var pairing remote.Pairing
	_ = json.Unmarshal(pair.Body.Bytes(), &pairing)
	claim := requestJSON(t, h, http.MethodPost, "/api/device-pairings/claim", map[string]any{"code": pairing.Code, "name": "Xiaomi 15", "telegram_user_id": 9904099})
	var claimed struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(claim.Body.Bytes(), &claimed)
	request := httptest.NewRequest(http.MethodPost, "/api/remote/downloads", strings.NewReader(`{"items":[{"chat_id":-55,"message_id":8,"idempotency_key":"allowed-1"},{"chat_id":-55,"message_id":9,"idempotency_key":"protected-1"}]}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+claimed.Token)
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "protected") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	tasks, err := q.List(context.Background())
	if err != nil || len(tasks) != 0 {
		t.Fatalf("protected task persisted: tasks=%+v err=%v", tasks, err)
	}
}

func TestRemoteQueueDoesNotExposeNASPaths(t *testing.T) {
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
	if err := q.Add(context.Background(), queue.Task{ID: "primary-55-9", AccountID: "primary", FileName: "clip.mp4", TargetPath: "/secret/nas/clip.mp4", TempPath: "/secret/nas/clip.mp4.part", ExpectedSize: 123, Status: queue.StatusQueued}); err != nil {
		t.Fatal(err)
	}
	tg := &fakeTelegram{state: tgclient.State{AccountID: "primary", Status: "authorized", UserID: 9904099}}
	h := NewApp(Dependencies{Queue: q, Catalog: cat, Remote: remoteStore, Telegram: tg, Scheduler: &fakeScheduler{}, DownloadDir: filepath.Join(dir, "downloads"), Info: Info{Version: "test", NodeName: "NAS"}})
	pair := requestJSON(t, h, http.MethodPost, "/api/device-pairings", map[string]string{"account_id": "primary"})
	var pairing remote.Pairing
	_ = json.Unmarshal(pair.Body.Bytes(), &pairing)
	claim := requestJSON(t, h, http.MethodPost, "/api/device-pairings/claim", map[string]any{"code": pairing.Code, "name": "Xiaomi 15", "telegram_user_id": 9904099})
	var claimed struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(claim.Body.Bytes(), &claimed)
	request := httptest.NewRequest(http.MethodGet, "/api/remote/downloads", nil)
	request.Header.Set("Authorization", "Bearer "+claimed.Token)
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "clip.mp4") || strings.Contains(response.Body.String(), "/secret/nas") || strings.Contains(response.Body.String(), "target_path") || strings.Contains(response.Body.String(), "temp_path") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestRemoteDeviceCanControlAndDeleteOwnedDownloadsInBatch(t *testing.T) {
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
	downloadDir := filepath.Join(dir, "downloads")
	failedTemp := filepath.Join(downloadDir, "primary", "failed.mp4.part")
	completedTarget := filepath.Join(downloadDir, "primary", "completed.mp4")
	if err := os.MkdirAll(filepath.Dir(failedTemp), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(failedTemp, []byte("partial"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(completedTarget, []byte("complete"), 0o640); err != nil {
		t.Fatal(err)
	}
	for _, task := range []queue.Task{
		{ID: "primary-failed", AccountID: "primary", FileName: "failed.mp4", TargetPath: strings.TrimSuffix(failedTemp, ".part"), TempPath: failedTemp, ExpectedSize: 20, DownloadedBytes: 7, Status: queue.StatusFailed},
		{ID: "primary-completed", AccountID: "primary", FileName: "completed.mp4", TargetPath: completedTarget, TempPath: completedTarget + ".part", ExpectedSize: 8, DownloadedBytes: 8, Status: queue.StatusCompleted},
		{ID: "primary-queued", AccountID: "primary", FileName: "queued.mp4", TargetPath: filepath.Join(downloadDir, "primary", "queued.mp4"), TempPath: filepath.Join(downloadDir, "primary", "queued.mp4.part"), Status: queue.StatusQueued},
		{ID: "primary-running", AccountID: "primary", FileName: "running.mp4", TargetPath: filepath.Join(downloadDir, "primary", "running.mp4"), TempPath: filepath.Join(downloadDir, "primary", "running.mp4.part"), Status: queue.StatusRunning},
		{ID: "other-failed", AccountID: "secondary", FileName: "other.mp4", TargetPath: filepath.Join(downloadDir, "secondary", "other.mp4"), TempPath: filepath.Join(downloadDir, "secondary", "other.mp4.part"), Status: queue.StatusFailed},
	} {
		if err := q.Add(context.Background(), task); err != nil {
			t.Fatal(err)
		}
	}
	tg := &fakeTelegram{state: tgclient.State{AccountID: "primary", Status: "authorized", UserID: 9904099}}
	sch := &fakeScheduler{}
	h := NewApp(Dependencies{Queue: q, Catalog: cat, Remote: remoteStore, Telegram: tg, Scheduler: sch, DownloadDir: downloadDir, Info: Info{Version: "test", NodeName: "NAS"}})
	pair := requestJSON(t, h, http.MethodPost, "/api/device-pairings", map[string]string{"account_id": "primary"})
	var pairing remote.Pairing
	if err := json.Unmarshal(pair.Body.Bytes(), &pairing); err != nil {
		t.Fatal(err)
	}
	claim := requestJSON(t, h, http.MethodPost, "/api/device-pairings/claim", map[string]any{"code": pairing.Code, "name": "Xiaomi 15", "telegram_user_id": 9904099})
	var claimed struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(claim.Body.Bytes(), &claimed); err != nil {
		t.Fatal(err)
	}

	action := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/remote/downloads/actions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+claimed.Token)
		response := httptest.NewRecorder()
		h.ServeHTTP(response, req)
		return response
	}
	start := action(`{"ids":["primary-failed"],"action":"start"}`)
	if start.Code != http.StatusOK || sch.action != "resume" || sch.id != "primary-failed" || sch.count != 1 {
		t.Fatalf("start status=%d action=%s id=%s body=%s", start.Code, sch.action, sch.id, start.Body.String())
	}
	sch.action, sch.id, sch.count = "", "", 0
	paused := action(`{"ids":["primary-queued","primary-running"],"action":"pause"}`)
	if paused.Code != http.StatusOK || sch.action != "pause" || sch.count != 2 || !strings.Contains(paused.Body.String(), `"updated":2`) {
		t.Fatalf("pause status=%d action=%s count=%d body=%s", paused.Code, sch.action, sch.count, paused.Body.String())
	}
	sch.action, sch.id, sch.count = "", "", 0
	stopped := action(`{"ids":["primary-queued","primary-running"],"action":"stop"}`)
	if stopped.Code != http.StatusOK || sch.action != "cancel" || sch.count != 2 || !strings.Contains(stopped.Body.String(), `"updated":2`) {
		t.Fatalf("stop status=%d action=%s count=%d body=%s", stopped.Code, sch.action, sch.count, stopped.Body.String())
	}
	sch.action, sch.id, sch.count = "", "", 0
	crossAccount := action(`{"ids":["primary-failed","other-failed"],"action":"stop"}`)
	if crossAccount.Code != http.StatusNotFound || sch.action != "" || sch.count != 0 {
		t.Fatalf("cross-account status=%d action=%s body=%s", crossAccount.Code, sch.action, crossAccount.Body.String())
	}
	deleted := action(`{"ids":["primary-failed","primary-completed"],"action":"delete"}`)
	if deleted.Code != http.StatusOK || !strings.Contains(deleted.Body.String(), `"updated":2`) {
		t.Fatalf("delete status=%d body=%s", deleted.Code, deleted.Body.String())
	}
	if _, err := q.Get(context.Background(), "primary-failed"); err == nil {
		t.Fatal("failed remote task was not deleted")
	}
	if _, err := q.Get(context.Background(), "primary-completed"); err == nil {
		t.Fatal("completed remote task was not deleted")
	}
	if _, err := os.Stat(failedTemp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial file still exists: %v", err)
	}
	if _, err := os.Stat(completedTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("completed file still exists: %v", err)
	}
}

func TestCrossOriginMutationIsRejected(t *testing.T) {
	h, _, _, _, _ := testApp(t)
	r := httptest.NewRequest(http.MethodPost, "/api/accounts", strings.NewReader(`{}`))
	r.Header.Set("Origin", "https://evil.example")
	r.Header.Set("Host", "127.0.0.1:8787")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestHTTPSResponsesSetHSTS(t *testing.T) {
	h, _, _, _, _ := testApp(t)
	r := httptest.NewRequest(http.MethodGet, "https://192.0.2.10:18787/api/health", nil)
	r.TLS = &tls.ConnectionState{}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Strict-Transport-Security") == "" {
		t.Fatalf("status=%d hsts=%q", w.Code, w.Header().Get("Strict-Transport-Security"))
	}
}

func TestLoopbackModeReportsAuthenticationDisabled(t *testing.T) {
	h, _, _, _, _ := testApp(t)
	w := requestJSON(t, h, http.MethodGet, "/api/auth/session", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"auth_enabled":false`) {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestConversationEndpointReturnsTextAndMediaSelection(t *testing.T) {
	h, cat, _, _, _ := testApp(t)
	ctx := context.Background()
	when := time.Now().UTC()
	if err := cat.UpsertMessages(ctx, []catalog.Message{{AccountID: "a", ChatID: 7, ID: 9, SenderName: "Alice", Text: "看这个视频", Date: when}}); err != nil {
		t.Fatal(err)
	}
	if err := cat.UpsertMedia(ctx, []catalog.Media{{AccountID: "a", ChatID: 7, MessageID: 9, FileName: "clip.mp4", MIMEType: "video/mp4", MediaType: "video", Size: 100, Date: when, LocationType: "document", FileID: 1}}); err != nil {
		t.Fatal(err)
	}
	w := requestJSON(t, h, http.MethodGet, "/api/accounts/a/chats/7/messages", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "看这个视频") || !strings.Contains(w.Body.String(), "clip.mp4") {
		t.Fatalf("messages=%d %s", w.Code, w.Body.String())
	}
}

func TestConversationSyncReturnsImmediatelyAndReportsBackgroundProgress(t *testing.T) {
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

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	tg := &blockingTelegram{
		fakeTelegram: &fakeTelegram{state: tgclient.State{AccountID: "a", Status: "authorized"}},
		started:      make(chan struct{}),
		release:      make(chan struct{}),
	}
	t.Cleanup(func() {
		select {
		case <-tg.release:
		default:
			close(tg.release)
		}
	})
	h := NewApp(Dependencies{Context: ctx, Queue: q, Catalog: cat, Telegram: tg, Scheduler: &fakeScheduler{}, DownloadDir: filepath.Join(dir, "downloads"), Info: Info{Version: "test"}})

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/media/sync", nil)
	}()
	select {
	case w := <-done:
		if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"status":"syncing"`) {
			t.Fatalf("start status=%d body=%s", w.Code, w.Body.String())
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("conversation sync blocked the HTTP request")
	}
	<-tg.started

	w := requestJSON(t, h, http.MethodGet, "/api/accounts/a/chats/7/media/sync", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"syncing"`) {
		t.Fatalf("progress status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/media/sync", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("duplicate status=%d body=%s", w.Code, w.Body.String())
	}
	tg.mu.Lock()
	calls := tg.calls
	tg.mu.Unlock()
	if calls != 1 {
		t.Fatalf("concurrent sync calls=%d", calls)
	}

	close(tg.release)
	deadline := time.Now().Add(time.Second)
	for {
		w = requestJSON(t, h, http.MethodGet, "/api/accounts/a/chats/7/media/sync", nil)
		if strings.Contains(w.Body.String(), `"status":"connected"`) {
			if !strings.Contains(w.Body.String(), `"indexed":3`) {
				t.Fatalf("completed body=%s", w.Body.String())
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sync did not complete: %s", w.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRapidConversationSwitchKeepsOnlyLatestSyncAndSerializesTelegramCalls(t *testing.T) {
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

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	tg := &switchingTelegram{
		fakeTelegram: &fakeTelegram{state: tgclient.State{AccountID: "a", Status: "authorized"}},
		started:      make(chan int64, 3),
		canceled:     make(chan int64, 1),
	}
	h := NewApp(Dependencies{Context: ctx, Queue: q, Catalog: cat, Telegram: tg, Scheduler: &fakeScheduler{}, DownloadDir: filepath.Join(dir, "downloads"), Info: Info{Version: "test"}})

	if w := requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/media/sync?client_id=page-1&selection=1", nil); w.Code != http.StatusAccepted {
		t.Fatalf("first start status=%d body=%s", w.Code, w.Body.String())
	}
	if chatID := <-tg.started; chatID != 7 {
		t.Fatalf("first chat=%d", chatID)
	}
	if w := requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/8/media/sync?client_id=page-1&selection=2", nil); w.Code != http.StatusAccepted {
		t.Fatalf("second start status=%d body=%s", w.Code, w.Body.String())
	}
	if w := requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/9/media/sync?client_id=page-1&selection=3", nil); w.Code != http.StatusAccepted {
		t.Fatalf("third start status=%d body=%s", w.Code, w.Body.String())
	}
	select {
	case chatID := <-tg.canceled:
		if chatID != 7 {
			t.Fatalf("canceled chat=%d", chatID)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("previous conversation sync was not canceled")
	}
	select {
	case chatID := <-tg.started:
		if chatID != 9 {
			t.Fatalf("replacement chat=%d, want latest chat 9", chatID)
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("latest replacement conversation sync did not start")
	}
	tg.mu.Lock()
	maximum := tg.maximum
	tg.mu.Unlock()
	if maximum != 1 {
		t.Fatalf("maximum concurrent conversation syncs=%d, want 1", maximum)
	}
	if w := requestJSON(t, h, http.MethodPost, "/api/accounts/a/chats/7/media/sync?client_id=page-1&selection=1", nil); w.Code != http.StatusAccepted {
		t.Fatalf("stale start status=%d body=%s", w.Code, w.Body.String())
	}
	select {
	case chatID := <-tg.started:
		t.Fatalf("delayed stale selection started chat %d", chatID)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestConversationSyncRejectsMalformedClientOrdering(t *testing.T) {
	h, _, _, _, _ := testApp(t)
	for _, path := range []string{
		"/api/accounts/a/chats/7/media/sync?client_id=page-1",
		"/api/accounts/a/chats/7/media/sync?selection=1",
		"/api/accounts/a/chats/7/media/sync?client_id=bad%20id&selection=1",
		"/api/accounts/a/chats/7/media/sync?client_id=page-1&selection=0",
	} {
		w := requestJSON(t, h, http.MethodPost, path, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("path=%q status=%d body=%s", path, w.Code, w.Body.String())
		}
	}
}

func TestConversationSyncShutdownWaitsForBackgroundWork(t *testing.T) {
	tg := &shutdownTelegram{
		fakeTelegram: &fakeTelegram{state: tgclient.State{AccountID: "a", Status: "authorized"}},
		started:      make(chan struct{}),
		finished:     make(chan struct{}),
	}
	m := newConversationSyncManager(context.Background(), tg)
	m.start("a", 7, "", 0)
	<-tg.started

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := m.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-tg.finished:
	default:
		t.Fatal("shutdown returned before the conversation sync exited")
	}
	if state := m.start("a", 8, "", 0); state.Status != "failed" {
		t.Fatalf("start after shutdown status=%q", state.Status)
	}
}

func TestApplicationAuthenticationProtectsUIAndAPI(t *testing.T) {
	h, _, _, _, _, _ := testAuthenticatedApp(t, false)
	w := requestJSON(t, h, http.MethodGet, "/api/accounts", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated API status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodGet, "/api/accounts/a/chats/7/media/9/content", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated media status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodGet, "/", nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login.html" {
		t.Fatalf("unauthenticated page status=%d location=%q", w.Code, w.Header().Get("Location"))
	}
	w = requestJSON(t, h, http.MethodGet, "/api/health", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("health status=%d", w.Code)
	}
	w = requestJSON(t, h, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "wrong-password"})
	if w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 || strings.Contains(w.Body.String(), "admin") {
		t.Fatalf("wrong login status=%d cookies=%v body=%s", w.Code, w.Result().Cookies(), w.Body.String())
	}
	w = requestJSON(t, h, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "correct horse battery staple"})
	if w.Code != http.StatusNoContent {
		t.Fatalf("login status=%d body=%s", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Path != "/" || cookies[0].Secure {
		t.Fatalf("unexpected cookie: %+v", cookies)
	}
	session := requestWithSession(t, h, http.MethodGet, "/api/auth/session", nil, cookies[0], "")
	if session.Code != http.StatusOK || !strings.Contains(session.Body.String(), "csrf_token") || strings.Contains(session.Body.String(), "correct horse") {
		t.Fatalf("session status=%d body=%s", session.Code, session.Body.String())
	}
	var payload struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(session.Body.Bytes(), &payload); err != nil || payload.CSRFToken == "" {
		t.Fatalf("invalid session payload: %v %s", err, session.Body.String())
	}
	w = requestWithSession(t, h, http.MethodPost, "/api/downloads/task-1/action", map[string]string{"action": "pause"}, cookies[0], "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestWithSession(t, h, http.MethodDelete, "/api/download-files", map[string][]string{"paths": {"file.mp4"}}, cookies[0], "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("download deletion missing CSRF status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestWithSession(t, h, http.MethodPost, "/api/downloads/task-1/action", map[string]string{"action": "pause"}, cookies[0], payload.CSRFToken)
	if w.Code != http.StatusNoContent {
		t.Fatalf("authenticated mutation status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestWithSession(t, h, http.MethodPost, "/api/auth/logout", nil, cookies[0], payload.CSRFToken)
	if w.Code != http.StatusNoContent || len(w.Result().Cookies()) != 1 || w.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatalf("logout status=%d cookies=%v body=%s", w.Code, w.Result().Cookies(), w.Body.String())
	}
	w = requestWithSession(t, h, http.MethodGet, "/api/accounts", nil, cookies[0], "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("logged-out session remained valid: %d", w.Code)
	}
}

func TestApplicationAuthenticationCanSetSecureCookie(t *testing.T) {
	h, _, _, _, _, _ := testAuthenticatedApp(t, true)
	w := requestJSON(t, h, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "correct horse battery staple"})
	if w.Code != http.StatusNoContent || len(w.Result().Cookies()) != 1 || !w.Result().Cookies()[0].Secure {
		t.Fatalf("secure login status=%d cookies=%v", w.Code, w.Result().Cookies())
	}
}

func TestLoginIsRateLimited(t *testing.T) {
	h, _, _, _, _, _ := testAuthenticatedApp(t, false)
	for i := 0; i < 5; i++ {
		w := requestJSON(t, h, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "wrong-password"})
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status=%d", i+1, w.Code)
		}
	}
	w := requestJSON(t, h, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "wrong-password"})
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limit status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestConcurrentLoginFailuresAreRateLimited(t *testing.T) {
	h, _, _, _, _, _ := testAuthenticatedApp(t, false)
	const requests = 20
	codes := make(chan int, requests)
	var group sync.WaitGroup
	for i := 0; i < requests; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			w := requestJSON(t, h, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "wrong-password"})
			codes <- w.Code
		}()
	}
	group.Wait()
	close(codes)
	unauthorized, limited := 0, 0
	for code := range codes {
		switch code {
		case http.StatusUnauthorized:
			unauthorized++
		case http.StatusTooManyRequests:
			limited++
		default:
			t.Fatalf("unexpected status=%d", code)
		}
	}
	if unauthorized < 1 || unauthorized > 5 || limited != requests-unauthorized {
		t.Fatalf("unauthorized=%d limited=%d", unauthorized, limited)
	}
}

func TestLoginRequiresJSONContentType(t *testing.T) {
	h, _, _, _, _, _ := testAuthenticatedApp(t, false)
	r := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"username":"admin","password":"correct horse battery staple"}`))
	r.Header.Set("Content-Type", "text/plain")
	r.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnsupportedMediaType || len(w.Result().Cookies()) != 0 {
		t.Fatalf("status=%d cookies=%v body=%s", w.Code, w.Result().Cookies(), w.Body.String())
	}
}

func TestLoginRequiresExactConfiguredOrigin(t *testing.T) {
	h, _, _, _, _, _ := testAuthenticatedApp(t, false)
	for _, origin := range []string{"", "null", "https://evil.example", "http://example.com, https://evil.example"} {
		r := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"username":"admin","password":"correct horse battery staple"}`))
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
			t.Fatalf("origin=%q status=%d cookies=%v body=%s", origin, w.Code, w.Result().Cookies(), w.Body.String())
		}
	}
}

func TestLoginBodyIsLimitedToOneKiB(t *testing.T) {
	h, _, _, _, _, _ := testAuthenticatedApp(t, false)
	r := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"username":"admin","password":"`+strings.Repeat("x", 2048)+`"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestLoginPasswordVerificationConcurrencyIsBounded(t *testing.T) {
	_, _, _, _, _, auth := testAuthenticatedApp(t, false)
	entered := make(chan struct{}, 3)
	release := make(chan struct{})
	auth.comparePassword = func(_, _ []byte) error {
		entered <- struct{}{}
		<-release
		return bcrypt.ErrMismatchedHashAndPassword
	}
	codes := make(chan int, 3)
	serve := func(remote string) {
		r := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"username":"admin","password":"wrong-password"}`))
		r.RemoteAddr = remote
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://example.com")
		w := httptest.NewRecorder()
		auth.login(w, r)
		codes <- w.Code
	}
	go serve("192.0.2.1:1001")
	<-entered
	go serve("192.0.2.2:1002")
	<-entered
	go serve("192.0.2.3:1003")
	select {
	case <-entered:
		close(release)
		for i := 0; i < 3; i++ {
			<-codes
		}
		t.Fatal("third password verification entered while two were active")
	case code := <-codes:
		if code != http.StatusTooManyRequests {
			close(release)
			t.Fatalf("third status=%d", code)
		}
	}
	close(release)
	for i := 0; i < 2; i++ {
		<-codes
	}
}

func TestAuthenticatorRejectsWeakBcryptCost(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery staple"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewAuthenticator(AuthOptions{Username: "admin", PasswordHash: hash, AllowedOrigin: "http://example.com"}); err == nil {
		t.Fatal("expected weak bcrypt cost rejection")
	}
}

func TestLoginAttemptClientMapIsBounded(t *testing.T) {
	_, _, _, _, _, auth := testAuthenticatedApp(t, false)
	now := time.Now()
	for i := 0; i < maxLoginClients; i++ {
		if !auth.reserveLoginAttempt(fmt.Sprintf("192.0.2.%d", i), now) {
			t.Fatalf("client %d rejected before capacity", i)
		}
	}
	if auth.reserveLoginAttempt("198.51.100.1", now) || len(auth.attempts) != maxLoginClients {
		t.Fatalf("attempt map exceeded capacity: %d", len(auth.attempts))
	}
}

func TestAuthenticationWebShellHasLoginAndLogoutWithoutBrowserSecretStorage(t *testing.T) {
	h, _, _, _, _, _ := testAuthenticatedApp(t, false)
	w := requestJSON(t, h, http.MethodGet, "/login.html", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "应用登录") || !strings.Contains(w.Body.String(), "/login.js") {
		t.Fatalf("login page status=%d body=%s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodGet, "/login.js", nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "localStorage") || strings.Contains(w.Body.String(), "sessionStorage") {
		t.Fatalf("unsafe login script status=%d body=%s", w.Code, w.Body.String())
	}
	script := w.Body.String()
	clearAt := strings.Index(script, "form.elements.password.value=''")
	fetchAt := strings.Index(script, "await fetch('/api/auth/login'")
	if clearAt < 0 || fetchAt < 0 || clearAt > fetchAt {
		t.Fatalf("password is not cleared before network I/O: %s", script)
	}
	login := requestJSON(t, h, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "correct horse battery staple"})
	cookie := login.Result().Cookies()[0]
	w = requestWithSession(t, h, http.MethodGet, "/", nil, cookie, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "id=\"logout\"") {
		t.Fatalf("app shell status=%d body=%s", w.Code, w.Body.String())
	}
}

func testAuthenticatedApp(t *testing.T, secure bool) (http.Handler, *catalog.Store, *queue.Store, *fakeTelegram, *fakeScheduler, *Authenticator) {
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
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery staple"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthenticator(AuthOptions{Username: "admin", PasswordHash: hash, AllowedOrigin: "http://example.com", SecureCookie: secure, SessionTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	tg := &fakeTelegram{state: tgclient.State{AccountID: "a", Status: "authorized"}}
	sch := &fakeScheduler{}
	h := NewApp(Dependencies{Queue: q, Catalog: cat, Telegram: tg, Scheduler: sch, DownloadDir: filepath.Join(dir, "downloads"), Info: Info{Version: "test"}, Auth: auth})
	return h, cat, q, tg, sch, auth
}

func requestWithSession(t *testing.T, h http.Handler, method, path string, body any, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(data))
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r.AddCookie(cookie)
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestGlobalSearchAggregatesChatsMediaAndDownloads(t *testing.T) {
	h, cat, q, tg, _ := testApp(t)
	tg.accounts = []account.Public{{ID: "a", Label: "主账号"}}
	ctx := context.Background()
	if err := cat.UpsertChats(ctx, []catalog.Chat{
		// 会话标题刻意带 latin "clip"，让同一个关键词能同时命中三类来源。
		{AccountID: "a", ID: 7, Kind: "channel", Title: "Clip 电影频道", Username: "movies"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := cat.UpsertMedia(ctx, []catalog.Media{
		{AccountID: "a", ChatID: 7, MessageID: 9, FileName: "clip.mp4", MediaType: "video", MIMEType: "video/mp4", Size: 100, Date: time.Now().UTC()},
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.Add(ctx, queue.Task{ID: "t1", AccountID: "a", ChatID: 7, MessageID: 10, FileName: "clip-queue.mp4", TargetPath: "/tmp/clip-queue.mp4", Status: queue.StatusQueued}); err != nil {
		t.Fatal(err)
	}

	// 三类来源必须同时聚合：会话、媒体、下载任务。
	w := requestJSON(t, h, http.MethodGet, "/api/search?q=clip", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("search status=%d body=%s", w.Code, w.Body.String())
	}
	var payload struct {
		Query   string `json:"query"`
		Results []struct {
			Kind      string `json:"kind"`
			Title     string `json:"title"`
			Sub       string `json:"sub"`
			AccountID string `json:"account_id"`
			ChatID    int64  `json:"chat_id"`
			ChatKind  string `json:"chat_kind"`
			MessageID int64  `json:"message_id"`
			MediaType string `json:"media_type"`
			Size      int64  `json:"size"`
		} `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode search response: %v (%s)", err, w.Body.String())
	}
	if payload.Query != "clip" {
		t.Fatalf("query echo = %q", payload.Query)
	}
	kinds := map[string]int{}
	for _, r := range payload.Results {
		kinds[r.Kind]++
		if r.AccountID != "a" {
			t.Fatalf("result leaks foreign account: %+v", r)
		}
	}
	for _, kind := range []string{"chat", "media", "download"} {
		if kinds[kind] == 0 {
			t.Fatalf("global search missing %q results: %+v", kind, payload.Results)
		}
	}
	for _, r := range payload.Results {
		switch r.Kind {
		case "chat":
			if r.Title != "Clip 电影频道" || r.ChatID != 7 || r.ChatKind != "channel" {
				t.Fatalf("chat hit = %+v", r)
			}
			// 会话副标题要带上本地化的类型标签与 @username。
			if !strings.Contains(r.Sub, "频道") || !strings.Contains(r.Sub, "@movies") {
				t.Fatalf("chat subtitle = %q", r.Sub)
			}
		case "media":
			if r.Title != "clip.mp4" || r.MessageID != 9 || r.MediaType != "video" {
				t.Fatalf("media hit = %+v", r)
			}
			if r.Sub != "Clip 电影频道" {
				t.Fatalf("media hit should carry chat title, got %+v", r)
			}
		case "download":
			if r.Title != "clip-queue.mp4" {
				t.Fatalf("download hit = %+v", r)
			}
		}
	}

	// 空查询直接返回空列表，不扫描任何表。
	w = requestJSON(t, h, http.MethodGet, "/api/search?q=", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"results":[]`) {
		t.Fatalf("empty query status=%d body=%s", w.Code, w.Body.String())
	}
	// limit 越界要回落到默认上限，避免顶栏输入拖垮接口。
	w = requestJSON(t, h, http.MethodGet, "/api/search?q=clip&limit=99999", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("over-limit search status=%d", w.Code)
	}
	// 逐字符输入中的语法字符不得返回 500：这是顶栏搜索最容易踩的坑。
	for _, q := range []string{`"`, `'`, `*`, `-`, `--`, `(`, `%`, `_`, `\`} {
		w = requestJSON(t, h, http.MethodGet, "/api/search?q="+url.QueryEscape(q), nil)
		if w.Code != http.StatusOK {
			t.Fatalf("query %q returned %d: %s", q, w.Code, w.Body.String())
		}
	}
	// 大小写不敏感。
	w = requestJSON(t, h, http.MethodGet, "/api/search?q=CLIP", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "clip.mp4") {
		t.Fatalf("case-insensitive search status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAccountProxyUpdateEndpoint(t *testing.T) {
	h, _, _, tg, _ := testApp(t)
	tg.accounts = []account.Public{{ID: "primary", Label: "主账号"}}

	// 未知账号必须拒绝，不能静默创建。
	if w := requestJSON(t, h, http.MethodPost, "/api/accounts/nope/proxy", map[string]string{"proxy_url": "socks5://127.0.0.1:1080"}); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown account status=%d body=%s", w.Code, w.Body.String())
	}
	if tg.proxyUpdate != "" {
		t.Fatalf("unknown account must not reach service, got %q", tg.proxyUpdate)
	}

	// 非法 scheme 必须拒绝（与建连同一套解析规则）。
	if w := requestJSON(t, h, http.MethodPost, "/api/accounts/primary/proxy", map[string]string{"proxy_url": "ftp://127.0.0.1:21"}); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid scheme status=%d body=%s", w.Code, w.Body.String())
	}
	if tg.proxyUpdate != "" {
		t.Fatalf("invalid scheme must not be saved, got %q", tg.proxyUpdate)
	}

	// 合法 socks5 地址：保存并反映到公开视图（凭据本身绝不回传）。
	w := requestJSON(t, h, http.MethodPost, "/api/accounts/primary/proxy", map[string]string{"proxy_url": "socks5://user:pass@127.0.0.1:1080"})
	if w.Code != http.StatusOK {
		t.Fatalf("valid proxy status=%d body=%s", w.Code, w.Body.String())
	}
	var pub account.Public
	if err := json.Unmarshal(w.Body.Bytes(), &pub); err != nil {
		t.Fatalf("decode public account: %v (%s)", err, w.Body.String())
	}
	if !pub.ProxyConfigured {
		t.Fatal("proxy_configured must be true after update")
	}
	if tg.proxyUpdate != "socks5://user:pass@127.0.0.1:1080" {
		t.Fatalf("proxy not forwarded to service: %q", tg.proxyUpdate)
	}

	// 列表视图同步反映代理状态。
	w = requestJSON(t, h, http.MethodGet, "/api/accounts", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"proxy_configured":true`) {
		t.Fatalf("accounts list status=%d body=%s", w.Code, w.Body.String())
	}

	// 空地址 = 清除代理，恢复直连。
	w = requestJSON(t, h, http.MethodPost, "/api/accounts/primary/proxy", map[string]string{"proxy_url": ""})
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"proxy_configured":true`) {
		t.Fatalf("clear proxy status=%d body=%s", w.Code, w.Body.String())
	}
	if tg.proxyUpdate != "" {
		t.Fatalf("clear proxy must save empty URL, got %q", tg.proxyUpdate)
	}
}
