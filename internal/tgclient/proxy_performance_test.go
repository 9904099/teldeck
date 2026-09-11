package tgclient

import (
	"context"
	"testing"
	"time"
)

func TestProxyListingDoesNotHoldLifecycleForNetworkCheck(t *testing.T) {
	s := proxyTestService(t)
	p, err := s.AddApplicationProxy("fixture", "socks5://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ConnectApplicationProxy(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"authorized", "error", "awaiting_qr"} {
		s.runners["a"] = &runner{state: State{Status: status}}
		done := make(chan ApplicationProxyView, 1)
		go func() { v, _ := s.ApplicationProxies(); done <- v }()
		select {
		case v := <-done:
			if v.State != "enabled" || !v.Items[0].Active {
				t.Fatal(v)
			}
		case <-time.After(150 * time.Millisecond):
			t.Fatal("GET waited for network")
		}
	}
	delete(s.runners, "a")
}
