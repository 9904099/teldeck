package tgclient

import (
	"context"
	"encoding/json"
	"github.com/9904099/teldeck/internal/account"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestApplicationSwitchWaitsForAllAccountsAndSerializesStart(t *testing.T) {
	s := proxyTestService(t)
	p, err := s.AddApplicationProxy("new", "socks5://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]*runner{}
	for _, id := range []string{"a", "b"} {
		ctx, cancel := context.WithCancel(s.ctx)
		r := &runner{clientCtx: ctx, cancel: cancel, done: make(chan struct{}), state: State{Status: "authorized"}}
		s.runners[id] = r
		old[id] = r
	}
	result := make(chan error, 1)
	go func() { _, err := s.ConnectApplicationProxy(context.Background(), p.ID); result <- err }()
	for _, r := range old {
		select {
		case <-r.clientCtx.Done():
		case <-time.After(time.Second):
			t.Fatal("not all accounts canceled")
		}
	}
	started := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := s.Start(ctx, "b")
		started <- err
	}()
	close(old["a"].done)
	select {
	case err := <-result:
		t.Fatal("switch skipped other account", err)
	case <-time.After(10 * time.Millisecond):
	}
	s.mu.Lock()
	b := s.runners["b"]
	s.mu.Unlock()
	if b != old["b"] {
		t.Fatal("session writer replaced before exit")
	}
	close(old["b"].done)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	<-started
	s.mu.Lock()
	for id, r := range s.runners {
		if r.credentials.ProxyURL != "socks5://127.0.0.1:1" {
			t.Errorf("%s not using application route", id)
		}
	}
	s.mu.Unlock()
	if _, err = s.DisconnectApplicationProxy(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
}
func TestApplicationSwitchTimeoutGatesAllAccountsAndRestart(t *testing.T) {
	s := proxyTestService(t)
	p, _ := s.AddApplicationProxy("new", "socks5://127.0.0.1:1")
	ctx, cancel := context.WithCancel(s.ctx)
	r := &runner{clientCtx: ctx, cancel: cancel, done: make(chan struct{})}
	s.runners["b"] = r
	deadline, done := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer done()
	if _, err := s.ConnectApplicationProxy(deadline, p.ID); err == nil {
		t.Fatal("timeout succeeded")
	}
	if s.runners["b"] != r {
		t.Fatal("overlapped old session")
	}
	close(r.done)
	reopened := NewService(context.Background(), s.accounts, nil, s.dataDir)
	for _, service := range []*Service{s, reopened} {
		for _, id := range []string{"a", "b"} {
			if _, err := service.Start(context.Background(), id); err == nil {
				t.Fatal("automatic reconnect after timeout")
			}
		}
	}
}
func TestApplicationConcurrentSavesAndValidation(t *testing.T) {
	s := proxyTestService(t)
	var wg sync.WaitGroup
	for _, raw := range []string{"http://127.0.0.1:1", "http://127.0.0.1:2", "http://127.0.0.1:3"} {
		wg.Add(1)
		go func(raw string) {
			defer wg.Done()
			if _, err := s.AddApplicationProxy("", raw); err != nil {
				t.Error(err)
			}
		}(raw)
	}
	wg.Wait()
	v, err := s.ApplicationProxies()
	if err != nil || len(v.Items) != 3 || len(s.runners) != 0 {
		t.Fatal(v, err)
	}
	for _, raw := range []string{"", "ftp://user:secret@localhost", "socks5://", "%secret", "http://127.0.0.1:1"} {
		if _, err := s.AddApplicationProxy("", raw); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("unsafe validation", err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(s.dataDir, "proxy", "settings.json"))
	var saved proxySettings
	if err := json.Unmarshal(b, &saved); err != nil || len(saved.Items) != 3 {
		t.Fatal("lost or invalid atomic config", err)
	}
}
func TestApplicationUnsafeStorageFailsClosed(t *testing.T) {
	for _, kind := range []string{"directory-symlink", "file-symlink", "corrupt"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			target := t.TempDir()
			proxyDir := filepath.Join(dir, "proxy")
			if kind == "directory-symlink" {
				if err := os.Symlink(target, proxyDir); err != nil {
					t.Fatal(err)
				}
			} else {
				os.Mkdir(proxyDir, 0700)
				if kind == "file-symlink" {
					os.WriteFile(filepath.Join(target, "settings"), []byte("unchanged"), 0600)
					os.Symlink(filepath.Join(target, "settings"), filepath.Join(proxyDir, "settings.json"))
				} else {
					os.WriteFile(filepath.Join(proxyDir, "settings.json"), []byte("broken"), 0600)
				}
			}
			store := account.NewStore(filepath.Join(dir, "accounts"))
			store.Save(account.Credentials{ID: "a", APIID: 1, APIHash: "test"})
			s := NewService(context.Background(), store, nil, dir)
			if _, err := s.ApplicationProxies(); err == nil {
				t.Fatal("unsafe config accepted")
			}
			if _, err := s.AddApplicationProxy("", "socks5://127.0.0.1:1"); err == nil {
				t.Fatal("unsafe config overwritten")
			}
			if _, err := s.Start(context.Background(), "a"); err == nil || len(s.runners) != 0 {
				t.Fatal("unsafe config fell back to direct")
			}
		})
	}
}
func TestApplicationDisconnectConnectResumesAccounts(t *testing.T) {
	s := proxyTestService(t)
	p, _ := s.AddApplicationProxy("", "socks5://127.0.0.1:1")
	s.ConnectApplicationProxy(context.Background(), p.ID)
	for _, id := range []string{"a", "b"} {
		unlock := s.lockAccount(id)
		_, err := s.startRunner(id)
		unlock()
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DisconnectApplicationProxy(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConnectApplicationProxy(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	n := len(s.runners)
	s.mu.Unlock()
	if n != 2 {
		t.Fatal("previous accounts not resumed", n)
	}
}
func TestApplicationExistingPermissionsRestored(t *testing.T) {
	s := proxyTestService(t)
	path := filepath.Join(s.dataDir, "proxy", "settings.json")
	os.Chmod(path, 0644)
	os.Chmod(filepath.Dir(path), 0755)
	reopened := NewService(context.Background(), s.accounts, nil, s.dataDir)
	if _, err := reopened.ApplicationProxies(); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700} {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm() != want {
			t.Fatal("unsafe existing permissions", p)
		}
	}
}
func TestApplicationFailedWritePreservesPolicy(t *testing.T) {
	s := proxyTestService(t)
	p, _ := s.AddApplicationProxy("one", "socks5://127.0.0.1:1")
	s.ConnectApplicationProxy(context.Background(), p.ID)
	path := filepath.Join(s.dataDir, "proxy", "settings.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path, path+".backup"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AddApplicationProxy("two", "http://127.0.0.1:2"); err == nil {
		t.Fatal("failed replacement accepted")
	}
	v, _ := s.ApplicationProxies()
	if v.State != "enabled" || len(v.Items) != 1 {
		t.Fatal("failed save changed memory", v)
	}
	after, _ := os.ReadFile(path + ".backup")
	if string(before) != string(after) {
		t.Fatal("old config changed")
	}
}
func TestApplicationConflictingLegacySelectionRequiresMigration(t *testing.T) {
	dir := t.TempDir()
	store := account.NewStore(filepath.Join(dir, "accounts"))
	if err := store.Save(account.Credentials{ID: "a", APIID: 1, APIHash: "fixture", ProxyURL: "socks5://127.0.0.1:1", ActiveProxyID: "other", Proxies: []account.Proxy{{ID: "other", URL: "http://127.0.0.1:2"}}}); err != nil {
		t.Fatal(err)
	}
	s := NewService(context.Background(), store, nil, dir)
	v, err := s.ApplicationProxies()
	if err != nil || !v.MigrationRequired || v.State != "migration_required" || len(v.Items) != 2 {
		t.Fatal("ambiguous old active silently selected", v, err)
	}
}
func TestApplicationCanceledStartCreatesNoRunner(t *testing.T) {
	s := proxyTestService(t)
	p, _ := s.AddApplicationProxy("", "socks5://127.0.0.1:1")
	s.ConnectApplicationProxy(context.Background(), p.ID)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Start(ctx, "a"); err == nil {
		t.Fatal("canceled Start succeeded")
	}
	s.mu.Lock()
	n := len(s.runners)
	s.mu.Unlock()
	if n != 0 {
		t.Fatal("canceled Start created runner")
	}
}
