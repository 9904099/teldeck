package tgclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/9904099/teldeck/internal/account"
	"github.com/9904099/teldeck/internal/netproxy"
)

// State is routing policy, not an account authentication or reachability claim.
type ApplicationProxyView struct {
	Items             []ProxyView `json:"items"`
	State             string      `json:"state"`
	ActiveProxyID     string      `json:"active_proxy_id"`
	MigrationRequired bool        `json:"migration_required"`
	Direct            *ProxyProbe `json:"direct_probe,omitempty"`
}
type proxySettings struct {
	Version           int             `json:"version"`
	Items             []account.Proxy `json:"items"`
	State             string          `json:"state"`
	ActiveProxyID     string          `json:"active_proxy_id"`
	MigrationRequired bool            `json:"migration_required"`
}

func (s *Service) initApplicationProxy() error {
	path := filepath.Join(s.dataDir, "proxy", "settings.json")
	if err := safeProxyPath(filepath.Dir(path)); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("unsafe proxy settings file")
	}
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		if err := os.Chmod(filepath.Dir(path), 0700); err != nil {
			return fmt.Errorf("cannot secure proxy directory")
		}
		if err := os.Chmod(path, 0600); err != nil {
			return fmt.Errorf("cannot secure proxy settings")
		}
	}
	b, err := os.ReadFile(path)
	if err == nil {
		var cfg proxySettings
		if json.Unmarshal(b, &cfg) != nil || cfg.Version != 1 {
			return fmt.Errorf("invalid proxy settings")
		}
		if err = validateProxySettings(cfg); err != nil {
			return err
		}
		s.proxy = cfg
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("cannot read proxy settings")
	}
	cfg := proxySettings{Version: 1, Items: []account.Proxy{}, State: "direct"}
	accounts, err := s.accounts.List()
	if err != nil {
		return fmt.Errorf("cannot read legacy proxy configuration")
	}
	routes := map[string]bool{}
	disconnected := map[bool]bool{}
	byURL := map[string]string{}
	add := func(p account.Proxy) string {
		raw := strings.TrimSpace(p.URL)
		if id, ok := byURL[raw]; ok {
			return id
		}
		id := fmt.Sprintf("migrated-%d", len(cfg.Items)+1)
		p.ID, p.URL = id, raw
		cfg.Items = append(cfg.Items, p)
		byURL[raw] = id
		return id
	}
	for _, a := range accounts {
		c, err := s.accounts.LoadLegacy(a.ID)
		if err != nil {
			return fmt.Errorf("cannot read legacy proxy configuration")
		}
		if c.ActiveProxyID != "" {
			consistent := false
			for _, p := range c.Proxies {
				if p.ID == c.ActiveProxyID && strings.TrimSpace(p.URL) == strings.TrimSpace(c.ProxyURL) {
					consistent = true
				}
			}
			if !consistent {
				cfg.MigrationRequired = true
			}
		}
		for _, p := range c.Proxies {
			add(p)
		}
		route := strings.TrimSpace(c.ProxyURL)
		if route != "" {
			add(account.Proxy{Label: "原有代理", URL: route})
		}
		routes[route] = true
		disconnected[c.Disconnected] = true
	}
	if cfg.MigrationRequired || len(routes) > 1 || len(disconnected) > 1 {
		cfg.State = "migration_required"
		cfg.MigrationRequired = true
	} else if len(accounts) > 0 {
		for route := range routes {
			if route != "" {
				cfg.ActiveProxyID = byURL[route]
				cfg.State = "enabled"
			}
		}
		if disconnected[true] {
			cfg.State = "disconnected"
		}
	}
	// Invalid legacy profiles remain preserved, but can never activate a route.
	for _, p := range cfg.Items {
		if p.URL == "" {
			cfg.State = "migration_required"
			cfg.MigrationRequired = true
		}
		if _, err := netproxy.DialFunc(p.URL); err != nil {
			cfg.State = "migration_required"
			cfg.MigrationRequired = true
		}
	}
	if cfg.MigrationRequired {
		cfg.ActiveProxyID = ""
	}
	return s.persistProxy(cfg)
}

func validateProxySettings(c proxySettings) error {
	switch c.State {
	case "direct", "enabled", "disconnected", "migration_required":
	default:
		return fmt.Errorf("invalid proxy state")
	}
	if c.MigrationRequired != (c.State == "migration_required") {
		return fmt.Errorf("invalid migration state")
	}
	ids := map[string]bool{}
	found := false
	for _, p := range c.Items {
		if p.ID == "" || ids[p.ID] {
			return fmt.Errorf("invalid proxy ID")
		}
		ids[p.ID] = true
		if p.ID == c.ActiveProxyID {
			found = true
			if p.URL == "" {
				return fmt.Errorf("invalid active proxy")
			}
			if _, err := netproxy.DialFunc(p.URL); err != nil {
				return fmt.Errorf("invalid active proxy")
			}
		}
	}
	if c.State == "enabled" && !found || c.ActiveProxyID != "" && !found {
		return fmt.Errorf("active proxy missing")
	}
	if c.State == "direct" && c.ActiveProxyID != "" {
		return fmt.Errorf("invalid direct state")
	}
	return nil
}

// Refuse symlinked managed paths; the containing data directory is trusted.
func safeProxyPath(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("unsafe proxy directory")
	}
	return nil
}
func (s *Service) persistProxy(cfg proxySettings) error {
	dir := filepath.Join(s.dataDir, "proxy")
	if err := safeProxyPath(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("cannot create proxy directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return fmt.Errorf("cannot secure proxy directory")
	}
	path := filepath.Join(dir, "settings.json")
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("unsafe proxy settings file")
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("cannot encode proxy settings")
	}
	f, err := os.CreateTemp(dir, ".settings-*")
	if err != nil {
		return fmt.Errorf("cannot save proxy settings")
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return fmt.Errorf("cannot sync proxy settings")
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("cannot replace proxy settings")
	}
	// Rename succeeded: keep memory coherent even if the directory fsync fails.
	// On Windows, FlushFileBuffers (d.Sync) on a directory handle always fails
	// with ERROR_ACCESS_DENIED; file contents were already flushed via f.Sync().
	s.proxy = cfg
	if runtime.GOOS != "windows" {
		d, err := os.Open(dir)
		if err != nil {
			s.proxyErr = fmt.Errorf("cannot sync proxy directory")
			return s.proxyErr
		}
		err = d.Sync()
		closeErr = d.Close()
		if err != nil || closeErr != nil {
			s.proxyErr = fmt.Errorf("cannot sync proxy directory")
			return s.proxyErr
		}
	}
	return nil
}
func (s *Service) applicationProxyView() ApplicationProxyView {
	v := ApplicationProxyView{Items: []ProxyView{}, State: s.proxy.State, ActiveProxyID: s.proxy.ActiveProxyID, MigrationRequired: s.proxy.MigrationRequired}
	if probe, ok := s.proxyProbes["direct"]; ok {
		v.Direct = &probe
	}
	for _, p := range s.proxy.Items {
		item := ProxyView{ID: p.ID, Label: p.Label, State: "disconnected"}
		if u, err := url.Parse(p.URL); err == nil {
			item.Address = u.Scheme + "://" + u.Host
		}
		if p.ID == s.proxy.ActiveProxyID && s.proxy.State == "enabled" {
			item.Active = true
			item.State = "enabled"
		}
		if probe, ok := s.proxyProbes[p.ID]; ok {
			item.Probe = &probe
		}
		v.Items = append(v.Items, item)
	}
	return v
}
func (s *Service) ApplicationProxies() (ApplicationProxyView, error) {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	if s.proxyErr != nil {
		return ApplicationProxyView{}, fmt.Errorf("application proxy configuration unavailable")
	}
	return s.applicationProxyView(), nil
}
func (s *Service) AddApplicationProxy(label, raw string) (ProxyView, error) {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	if s.proxyErr != nil {
		return ProxyView{}, fmt.Errorf("application proxy configuration unavailable")
	}
	raw, label = strings.TrimSpace(raw), strings.TrimSpace(label)
	if raw == "" {
		return ProxyView{}, fmt.Errorf("proxy URL is required")
	}
	if _, err := netproxy.DialFunc(raw); err != nil {
		return ProxyView{}, fmt.Errorf("invalid proxy URL")
	}
	if len(label) > 128 {
		return ProxyView{}, fmt.Errorf("proxy label is too long")
	}
	for _, p := range s.proxy.Items {
		if p.URL == raw {
			return ProxyView{}, fmt.Errorf("proxy already saved")
		}
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return ProxyView{}, fmt.Errorf("cannot create proxy ID")
	}
	if label == "" {
		label = "代理"
	}
	cfg := s.proxy
	cfg.Items = append(append([]account.Proxy(nil), cfg.Items...), account.Proxy{ID: hex.EncodeToString(token[:]), Label: label, URL: raw})
	if err := s.persistProxy(cfg); err != nil {
		return ProxyView{}, err
	}
	items := s.applicationProxyView().Items
	return items[len(items)-1], nil
}
func (s *Service) ConnectApplicationProxy(ctx context.Context, id string) (ApplicationProxyView, error) {
	return s.changeApplicationProxy(ctx, id, true)
}
func (s *Service) DisconnectApplicationProxy(ctx context.Context, id string) (ApplicationProxyView, error) {
	return s.changeApplicationProxy(ctx, id, false)
}

// UpdateApplicationProxy renames a saved proxy and/or replaces its address.
// The address of the route currently in use cannot change underneath live
// connections; switch or disconnect first.
func (s *Service) UpdateApplicationProxy(id, label, raw string) (ProxyView, error) {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	if s.proxyErr != nil {
		return ProxyView{}, fmt.Errorf("application proxy configuration unavailable")
	}
	raw, label = strings.TrimSpace(raw), strings.TrimSpace(label)
	if len(label) > 128 {
		return ProxyView{}, fmt.Errorf("proxy label is too long")
	}
	cfg := s.proxy
	cfg.Items = append([]account.Proxy(nil), s.proxy.Items...)
	index := -1
	for i := range cfg.Items {
		if cfg.Items[i].ID == id {
			index = i
		}
	}
	if index < 0 {
		return ProxyView{}, fmt.Errorf("proxy not found")
	}
	if raw != "" && raw != cfg.Items[index].URL {
		if _, err := netproxy.DialFunc(raw); err != nil {
			return ProxyView{}, fmt.Errorf("invalid proxy URL")
		}
		if id == cfg.ActiveProxyID && cfg.State == "enabled" {
			return ProxyView{}, fmt.Errorf("proxy in use; switch or disconnect before changing its address")
		}
		for _, p := range cfg.Items {
			if p.ID != id && p.URL == raw {
				return ProxyView{}, fmt.Errorf("proxy already saved")
			}
		}
		cfg.Items[index].URL = raw
		delete(s.proxyProbes, id)
	}
	if label != "" {
		cfg.Items[index].Label = label
	}
	if err := s.persistProxy(cfg); err != nil {
		return ProxyView{}, err
	}
	for _, item := range s.applicationProxyView().Items {
		if item.ID == id {
			return item, nil
		}
	}
	return ProxyView{}, fmt.Errorf("proxy not found")
}

// DeleteApplicationProxy removes a saved proxy that is not the active route.
func (s *Service) DeleteApplicationProxy(id string) (ApplicationProxyView, error) {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	if s.proxyErr != nil {
		return ApplicationProxyView{}, fmt.Errorf("application proxy configuration unavailable")
	}
	cfg := s.proxy
	cfg.Items = make([]account.Proxy, 0, len(s.proxy.Items))
	found := false
	for _, p := range s.proxy.Items {
		if p.ID == id {
			found = true
			continue
		}
		cfg.Items = append(cfg.Items, p)
	}
	if !found {
		return ApplicationProxyView{}, fmt.Errorf("proxy not found")
	}
	if id == cfg.ActiveProxyID {
		if cfg.State == "enabled" {
			return ApplicationProxyView{}, fmt.Errorf("proxy in use; switch or disconnect before deleting it")
		}
		cfg.ActiveProxyID = ""
	}
	if err := s.persistProxy(cfg); err != nil {
		return ApplicationProxyView{}, err
	}
	delete(s.proxyProbes, id)
	return s.applicationProxyView(), nil
}

// UseDirectRoute switches every account to a direct (no proxy) connection.
func (s *Service) UseDirectRoute(ctx context.Context) (ApplicationProxyView, error) {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	if err := ctx.Err(); err != nil {
		return ApplicationProxyView{}, err
	}
	if s.proxyErr != nil {
		return ApplicationProxyView{}, fmt.Errorf("application proxy configuration unavailable")
	}
	return s.switchRouteLocked(ctx, "direct", "")
}
func (s *Service) changeApplicationProxy(ctx context.Context, id string, enable bool) (ApplicationProxyView, error) {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	if err := ctx.Err(); err != nil {
		return ApplicationProxyView{}, err
	}
	if s.proxyErr != nil {
		return ApplicationProxyView{}, fmt.Errorf("application proxy configuration unavailable")
	}
	var selected *account.Proxy
	for i := range s.proxy.Items {
		if s.proxy.Items[i].ID == id {
			selected = &s.proxy.Items[i]
			break
		}
	}
	if selected == nil {
		return ApplicationProxyView{}, fmt.Errorf("proxy not found")
	}
	if !enable && id != s.proxy.ActiveProxyID {
		return ApplicationProxyView{}, fmt.Errorf("proxy is not the selected route")
	}
	if enable {
		if selected.URL == "" {
			return ApplicationProxyView{}, fmt.Errorf("invalid proxy URL")
		}
		if _, err := netproxy.DialFunc(selected.URL); err != nil {
			return ApplicationProxyView{}, fmt.Errorf("invalid proxy URL")
		}
		return s.switchRouteLocked(ctx, "enabled", id)
	}
	return s.switchRouteLocked(ctx, "disconnected", s.proxy.ActiveProxyID)
}

// switchRouteLocked withdraws downloads, stops every account connection and,
// for an enabled or direct route, restarts the accounts and re-queues the
// downloads the switch paused. Caller holds appMu.
func (s *Service) switchRouteLocked(ctx context.Context, state, activeID string) (ApplicationProxyView, error) {
	if err := s.withdrawDownloads(ctx, ""); err != nil {
		return ApplicationProxyView{}, err
	}
	// Gate all future Start calls durably before touching any existing client.
	cfg := s.proxy
	cfg.State = "disconnected"
	cfg.MigrationRequired = false
	if err := s.persistProxy(cfg); err != nil {
		return ApplicationProxyView{}, err
	}
	s.mu.Lock()
	ids := make([]string, 0, len(s.runners))
	if s.resumeAccounts == nil {
		s.resumeAccounts = map[string]bool{}
	}
	for accountID, r := range s.runners {
		ids = append(ids, accountID)
		s.resumeAccounts[accountID] = true
		r.cancel()
	}
	s.mu.Unlock()
	for _, accountID := range ids {
		if err := s.stopRunner(ctx, accountID); err != nil {
			return ApplicationProxyView{}, fmt.Errorf("connections still stopping; retry operation")
		}
	}
	if err := ctx.Err(); err != nil {
		return ApplicationProxyView{}, err
	}
	if state == "disconnected" {
		return s.applicationProxyView(), nil
	}
	cfg.State = state
	cfg.ActiveProxyID = activeID
	if err := s.persistProxy(cfg); err != nil {
		return ApplicationProxyView{}, err
	}
	restarted := make([]string, 0, len(s.resumeAccounts))
	for accountID := range s.resumeAccounts {
		if _, err := s.startRunner(accountID); err != nil {
			return ApplicationProxyView{}, fmt.Errorf("route enabled; account restart failed")
		}
		delete(s.resumeAccounts, accountID)
		restarted = append(restarted, accountID)
	}
	if s.routeRestorer != nil && len(restarted) > 0 {
		// Best effort: the route itself is already active; a failure here only
		// leaves the affected downloads paused for a manual start.
		_ = s.routeRestorer(ctx, restarted)
	}
	return s.applicationProxyView(), nil
}

// SetRouteRestorer is registered once by the scheduler so a successful route
// change re-queues the downloads it had to pause.
func (s *Service) SetRouteRestorer(fn func(context.Context, []string) error) {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	s.routeRestorer = fn
}
func (s *Service) proxyBlocked() bool {
	return s.proxyErr != nil || s.proxy.State == "disconnected" || s.proxy.MigrationRequired
}
func (s *Service) applicationProxyURL() string {
	if s.proxy.State == "enabled" {
		for _, p := range s.proxy.Items {
			if p.ID == s.proxy.ActiveProxyID {
				return p.URL
			}
		}
	}
	return ""
}
