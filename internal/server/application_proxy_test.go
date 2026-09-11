package server

import (
	"context"
	"encoding/json"
	"github.com/9904099/teldeck/internal/account"
	"github.com/9904099/teldeck/internal/tgclient"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplicationProxyOfflineContract(t *testing.T) {
	dir := t.TempDir()
	s := tgclient.NewService(context.Background(), account.NewStore(filepath.Join(dir, "accounts")), nil, dir)
	h := NewApp(Dependencies{Telegram: s})
	w := requestJSON(t, h, http.MethodGet, "/api/proxies", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("global GET: %d %s", w.Code, w.Body.String())
	}
	w = requestJSON(t, h, http.MethodPost, "/api/proxies", map[string]string{"label": "one", "proxy_url": "socks5://user:secret@127.0.0.1:1"})
	if w.Code != 201 || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	var v tgclient.ProxyView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Active || v.State != "disconnected" {
		t.Fatal(v)
	}
	for _, op := range []struct{ action, state string }{{"connect", "enabled"}, {"disconnect", "disconnected"}} {
		w = requestJSON(t, h, http.MethodPost, "/api/proxies/"+v.ID+"/"+op.action, nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"`+op.state+`"`) {
			t.Fatalf("%s: %d %s", op.action, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{"/api/accounts/a/proxy", "/api/accounts/a/proxies", "/api/accounts/a/proxies/p/connect", "/api/accounts/a/proxies/p/disconnect"} {
		w = requestJSON(t, h, http.MethodPost, path, map[string]string{"proxy_url": "http://127.0.0.1:2"})
		if w.Code != 410 {
			t.Fatalf("legacy %s: %d", path, w.Code)
		}
	}
}
