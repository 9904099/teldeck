package server

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/9904099/teldeck/internal/account"
	"github.com/9904099/teldeck/internal/tgclient"
)

// The app proxy must work without any Telegram account or live Telegram session.
func TestApplicationProxyIsIndependentOfAccountLifecycle(t *testing.T) {
	_, cat, q, _, sch := testApp(t)
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service := tgclient.NewService(ctx, account.NewStore(filepath.Join(dir, "accounts")), cat, dir)
	app := NewApp(Dependencies{Context: ctx, Queue: q, Catalog: cat, Telegram: service, Scheduler: sch, DownloadDir: filepath.Join(dir, "downloads")})
	defer app.Shutdown(context.Background())
	added := requestJSON(t, app, http.MethodPost, "/api/proxies", map[string]string{"label": "fixture", "proxy_url": "socks5://fixture-user:fixture-pass@127.0.0.1:9"})
	if added.Code != http.StatusCreated {
		t.Fatalf("global proxy add before any account: %d %s", added.Code, added.Body.String())
	}
	var before struct {
		Items             []tgclient.ProxyView `json:"items"`
		ActiveID          string               `json:"active_proxy_id"`
		MigrationRequired bool                 `json:"migration_required"`
	}
	list := requestJSON(t, app, http.MethodGet, "/api/proxies", nil)
	if list.Code != 200 {
		t.Fatalf("proxy listing: %d %s", list.Code, list.Body.String())
	}
	if err := json.Unmarshal(list.Body.Bytes(), &before); err != nil {
		t.Fatal(err)
	}
	if len(before.Items) != 1 || before.ActiveID != "" || before.MigrationRequired {
		t.Fatalf("save unexpectedly connected or requires account: %+v", before)
	}
	if strings.Contains(list.Body.String(), "fixture-pass") || strings.Contains(added.Body.String(), "fixture-pass") {
		t.Fatal("proxy secret leaked")
	}
	enabled := requestJSON(t, app, http.MethodPost, "/api/proxies/"+before.Items[0].ID+"/connect", nil)
	if enabled.Code != http.StatusOK {
		t.Fatalf("app route cannot enable without an account: %d %s", enabled.Code, enabled.Body.String())
	}
	list = requestJSON(t, app, http.MethodGet, "/api/proxies", nil)
	var enabledView struct {
		State    string `json:"state"`
		ActiveID string `json:"active_proxy_id"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &enabledView); err != nil {
		t.Fatal(err)
	}
	if enabledView.State != "enabled" || enabledView.ActiveID != before.Items[0].ID {
		t.Fatalf("policy must not be mislabeled authenticated connection: %+v", enabledView)
	}
	for _, id := range []string{"a", "b"} {
		created := requestJSON(t, app, http.MethodPost, "/api/accounts", map[string]any{"id": id, "api_id": 123, "api_hash": "fixture-only"})
		if created.Code != 201 {
			t.Fatalf("account create: %d %s", created.Code, created.Body.String())
		}
		if strings.Contains(created.Body.String(), "proxy_configured") {
			t.Fatal("account public DTO still implies per-account proxy")
		}
	}
	after := requestJSON(t, app, http.MethodGet, "/api/proxies", nil)
	if after.Body.String() != list.Body.String() {
		t.Fatalf("adding accounts changed application proxy: before=%s after=%s", list.Body.String(), after.Body.String())
	}
	legacy := requestJSON(t, app, http.MethodPost, "/api/accounts/a/proxy", map[string]string{"proxy_url": "http://127.0.0.1:10"})
	if legacy.Code != http.StatusGone {
		t.Fatalf("legacy scoped write must not silently change whole app: %d", legacy.Code)
	}
	still := requestJSON(t, app, http.MethodGet, "/api/proxies", nil)
	if still.Body.String() != after.Body.String() {
		t.Fatal("legacy account write changed app proxy")
	}
	accountProxy := requestJSON(t, app, http.MethodPost, "/api/accounts", map[string]any{"id": "c", "api_id": 123, "api_hash": "fixture-only", "proxy_url": "http://127.0.0.1:10"})
	if accountProxy.Code != http.StatusBadRequest {
		t.Fatalf("account-level proxy override accepted: %d %s", accountProxy.Code, accountProxy.Body.String())
	}
}
