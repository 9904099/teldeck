package tgclient

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/account"
)

func proxyTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	s := NewService(ctx, account.NewStore(filepath.Join(dir, "accounts")), nil, dir)
	for _, id := range []string{"a", "b"} {
		if err := s.SaveAccount(account.Credentials{ID: id, APIID: 1, APIHash: "test-only"}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		cancel()
		for _, id := range []string{"a", "b"} {
			unlock := s.lockAccount(id)
			ctx, done := context.WithTimeout(context.Background(), time.Second)
			if err := s.stopRunner(ctx, id); err != nil {
				t.Error(err)
			}
			done()
			unlock()
		}
	})
	return s
}

func TestRunnerCancelInitializedBeforeRun(t *testing.T) {
	s := proxyTestService(t)
	c, _ := s.accounts.Load("a")
	c.ProxyURL = "socks5://127.0.0.1:1"
	r, err := s.newRunner(c)
	if err != nil {
		t.Fatal(err)
	}
	if r.cancel == nil || r.done == nil || r.clientCtx == nil {
		t.Fatal("lifecycle uninitialized")
	}
	r.cancel()
	go r.run()
	select {
	case <-r.done:
	case <-time.After(time.Second):
		t.Fatal("pre-run cancel lost")
	}
	if r.snapshot().Status == "authorized" {
		t.Fatal("exited runner authorized")
	}
}
