package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/9904099/teldeck/internal/account"
	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/remote"
	"github.com/9904099/teldeck/internal/scheduler"
	"github.com/9904099/teldeck/internal/tgclient"
)

// TestNativeWindowsAndAndroidClientPayloadsPassStrictJSONDecoders verifies that
// every JSON payload emitted by the Windows WPF client (TeldeckApiClient.cs)
// and Android native client (TeldeckClient.java) satisfies the server's strict
// DisallowUnknownFields() decoders and routes.
func TestNativeWindowsAndAndroidClientPayloadsPassStrictJSONDecoders(t *testing.T) {
	dir := t.TempDir()
	q, err := queue.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	rem, err := remote.Open(filepath.Join(dir, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	accStore := account.NewStore(filepath.Join(dir, "accounts"))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		rem.Close()
		q.Close()
		cat.Close()
	})

	tgSvc := tgclient.NewService(ctx, accStore, cat, dir)
	sch := scheduler.New(q, tgSvc, scheduler.Options{MaxConcurrent: 2, MaxWorkers: 8, Parallel: 4, ChunkSize: 512 << 10})

	app := NewApp(Dependencies{
		Context:              ctx,
		Queue:                q,
		Catalog:              cat,
		Remote:               rem,
		Telegram:             tgSvc,
		Scheduler:            sch,
		DownloadDir:          filepath.Join(dir, "downloads"),
		AllowAnyDownloadRoot: true,
		Info:                 Info{Version: "2.1.1", NodeName: "DesktopTest"},
	})

	send := func(method, path, rawJSON string) *httptest.ResponseRecorder {
		t.Helper()
		var req *http.Request
		if rawJSON != "" {
			req = httptest.NewRequest(method, path, strings.NewReader(rawJSON))
			req.Header.Set("Content-Type", "application/json; charset=utf-8")
		} else {
			req = httptest.NewRequest(method, path, nil)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), "invalid JSON request") {
			t.Fatalf("%s %s rejected JSON payload %s: status=%d body=%s", method, path, rawJSON, rec.Code, rec.Body.String())
		}
		return rec
	}

	// 1. Application Proxy add -> connect -> list -> direct -> delete
	addPx := send(http.MethodPost, "/api/proxies", `{"label":"1","proxy_url":"socks5://192.0.2.111:7890"}`)
	if addPx.Code != http.StatusCreated {
		t.Fatalf("POST /api/proxies status=%d body=%s", addPx.Code, addPx.Body.String())
	}
	var createdPx struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(addPx.Body.Bytes(), &createdPx); err != nil || createdPx.ID == "" {
		t.Fatalf("unmarshal created proxy: err=%v body=%s", err, addPx.Body.String())
	}

	connPx := send(http.MethodPost, "/api/proxies/"+createdPx.ID+"/connect", "")
	if connPx.Code != http.StatusOK {
		t.Fatalf("connect proxy status=%d body=%s", connPx.Code, connPx.Body.String())
	}

	listPx := send(http.MethodGet, "/api/proxies", "")
	if listPx.Code != http.StatusOK || !strings.Contains(listPx.Body.String(), `"items"`) {
		t.Fatalf("GET /api/proxies status=%d body=%s", listPx.Code, listPx.Body.String())
	}

	directPx := send(http.MethodPost, "/api/proxies/direct", "")
	if directPx.Code != http.StatusOK {
		t.Fatalf("POST /api/proxies/direct status=%d body=%s", directPx.Code, directPx.Body.String())
	}

	delPx := send(http.MethodDelete, "/api/proxies/"+createdPx.ID, "")
	if delPx.Code != http.StatusOK {
		t.Fatalf("DELETE /api/proxies status=%d body=%s", delPx.Code, delPx.Body.String())
	}

	// 2. Download performance tuning (max_concurrent, parallel_chunks, speed_limit)
	tune := send(http.MethodPut, "/api/settings/download", `{"max_concurrent":3,"parallel_chunks":6,"speed_limit":10485760}`)
	if tune.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings/download status=%d body=%s", tune.Code, tune.Body.String())
	}

	// 3. Save Telegram Account credentials (both zero-config built-in default and custom API credentials)
	zeroAcc := send(http.MethodPost, "/api/accounts", `{"id":"primary","label":"主账号","api_id":0,"api_hash":""}`)
	if zeroAcc.Code != http.StatusCreated || !strings.Contains(zeroAcc.Body.String(), `"api_configured":true`) || !strings.Contains(zeroAcc.Body.String(), `"custom_api":false`) {
		t.Fatalf("POST /api/accounts zero-config status=%d body=%s", zeroAcc.Code, zeroAcc.Body.String())
	}

	saveAcc := send(http.MethodPost, "/api/accounts", `{"id":"custom","label":"自定义账号","api_id":123456,"api_hash":"0123456789abcdef0123456789abcdef"}`)
	if saveAcc.Code != http.StatusCreated || !strings.Contains(saveAcc.Body.String(), `"custom_api":true`) {
		t.Fatalf("POST /api/accounts custom status=%d body=%s", saveAcc.Code, saveAcc.Body.String())
	}

	// 4. Arbitrary local directory registration
	customDir := filepath.Join(dir, "custom-drive-d")
	customJSON, _ := json.Marshal(map[string]any{"path": customDir, "select": true, "create": true})
	regRoot := send(http.MethodPost, "/api/download-directories/roots", string(customJSON))
	if regRoot.Code != http.StatusCreated {
		t.Fatalf("POST /api/download-directories/roots status=%d body=%s", regRoot.Code, regRoot.Body.String())
	}
}
