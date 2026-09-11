package tgclient

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/account"
)

func restartWithDisconnectedPolicy(t *testing.T) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	store := account.NewStore(filepath.Join(dir, "accounts"))
	for _, id := range []string{"a", "b"} {
		if err := store.Save(account.Credentials{ID: id, APIID: 1, APIHash: "fixture"}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := NewService(ctx, store, nil, dir)
	proxy, err := s.AddApplicationProxy("fixture", "socks5://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ConnectApplicationProxy(ctx, proxy.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DisconnectApplicationProxy(ctx, proxy.ID); err != nil {
		t.Fatal(err)
	}
	restored := NewService(ctx, store, nil, dir)
	t.Cleanup(func() {
		cancel()
		stop, done := context.WithTimeout(context.Background(), time.Second)
		defer done()
		for _, id := range []string{"a", "b"} {
			unlock := restored.lockAccount(id)
			err := restored.stopRunner(stop, id)
			unlock()
			if err != nil {
				t.Error(err)
			}
		}
	})
	return restored, proxy.ID
}

func TestApplicationEnableResumesRequestedAccountsAfterRestart(t *testing.T) {
	s, id := restartWithDisconnectedPolicy(t)
	if _, err := s.Start(context.Background(), "a"); err == nil {
		t.Fatal("disconnected policy allowed start")
	}
	if _, err := s.ConnectApplicationProxy(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	a, b := s.runners["a"], s.runners["b"]
	s.mu.Unlock()
	if a == nil {
		t.Fatal("blocked startup intent was lost after restart")
	}
	if b != nil {
		t.Fatal("enable started account that was never requested")
	}
}

func TestApplicationLogoutWithdrawsBlockedStartupIntent(t *testing.T) {
	s, id := restartWithDisconnectedPolicy(t)
	s.Start(context.Background(), "a")
	if err := s.Logout(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConnectApplicationProxy(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	a := s.runners["a"]
	s.mu.Unlock()
	if a != nil {
		t.Fatal("logged-out account revived")
	}
}

func TestApplicationCanceledAndInvalidStartDoNotResume(t *testing.T) {
	s, id := restartWithDisconnectedPolicy(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Start(ctx, "a"); err == nil {
		t.Fatal("canceled start accepted")
	}
	if _, err := s.Start(context.Background(), "missing"); err == nil {
		t.Fatal("missing account accepted")
	}
	if _, err := s.ConnectApplicationProxy(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	n := len(s.runners)
	s.mu.Unlock()
	if n != 0 {
		t.Fatal("canceled or invalid start revived")
	}
}
