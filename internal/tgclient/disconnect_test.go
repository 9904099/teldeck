package tgclient

import (
	"context"
	"github.com/9904099/teldeck/internal/account"
	"testing"
	"time"
)

func TestDisconnectPersistsAndBlocksAutomaticStart(t *testing.T) {
	s := proxyTestService(t)
	p, err := s.AddApplicationProxy("one", "socks5://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ConnectApplicationProxy(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DisconnectApplicationProxy(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	for _, service := range []*Service{s, NewService(context.Background(), s.accounts, nil, s.dataDir)} {
		for _, id := range []string{"a", "b"} {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			_, err := service.Start(ctx, id)
			cancel()
			if err == nil || service.Status(id).Status != "disconnected" {
				t.Fatal("automatic start allowed", id, err)
			}
			if _, err = service.authorized(context.Background(), id); err == nil {
				t.Fatal("download allowed")
			}
		}
	}
	if err = s.SaveAccount(account.Credentials{ID: "a", APIID: 2, APIHash: "fixture", ProxyURL: "http://127.0.0.1:2"}); err != nil {
		t.Fatal(err)
	}
	if s.Status("a").Status != "disconnected" {
		t.Fatal("account edit bypassed disconnect")
	}
}
