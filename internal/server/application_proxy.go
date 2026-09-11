package server

import (
	"context"
	"fmt"
	"github.com/9904099/teldeck/internal/tgclient"
	"net/http"
	"time"
)

type applicationProxyManager interface {
	ApplicationProxies() (tgclient.ApplicationProxyView, error)
	AddApplicationProxy(string, string) (tgclient.ProxyView, error)
	ConnectApplicationProxy(context.Context, string) (tgclient.ApplicationProxyView, error)
	DisconnectApplicationProxy(context.Context, string) (tgclient.ApplicationProxyView, error)
}

func registerApplicationProxyRoutes(mux *http.ServeMux, deps Dependencies) {
	for _, pattern := range []string{"POST /api/accounts/{account}/proxy", "GET /api/accounts/{account}/proxies", "POST /api/accounts/{account}/proxies", "POST /api/accounts/{account}/proxies/{proxy}/connect", "POST /api/accounts/{account}/proxies/{proxy}/disconnect"} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			writeError(w, http.StatusGone, fmt.Errorf("account proxy API retired; use /api/proxies"))
		})
	}
	manager := func(w http.ResponseWriter) (applicationProxyManager, bool) {
		m, ok := deps.Telegram.(applicationProxyManager)
		if !ok {
			writeError(w, http.StatusNotImplemented, fmt.Errorf("application proxies unavailable"))
		}
		return m, ok
	}
	mux.HandleFunc("GET /api/proxies", func(w http.ResponseWriter, r *http.Request) {
		m, ok := manager(w)
		if !ok {
			return
		}
		v, err := m.ApplicationProxies()
		if err != nil {
			writeError(w, 503, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("POST /api/proxies", func(w http.ResponseWriter, r *http.Request) {
		m, ok := manager(w)
		if !ok {
			return
		}
		var body struct {
			Label    string `json:"label"`
			ProxyURL string `json:"proxy_url"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		v, err := m.AddApplicationProxy(body.Label, body.ProxyURL)
		if err != nil {
			writeError(w, 400, err)
			return
		}
		writeJSON(w, 201, v)
	})
	for _, action := range []string{"connect", "disconnect"} {
		mux.HandleFunc("POST /api/proxies/{proxy}/"+action, func(w http.ResponseWriter, r *http.Request) {
			m, ok := manager(w)
			if !ok {
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			var v tgclient.ApplicationProxyView
			var err error
			if action == "connect" {
				v, err = m.ConnectApplicationProxy(ctx, r.PathValue("proxy"))
			} else {
				v, err = m.DisconnectApplicationProxy(ctx, r.PathValue("proxy"))
			}
			if err != nil {
				writeError(w, 409, err)
				return
			}
			writeJSON(w, 200, v)
		})
	}
}
