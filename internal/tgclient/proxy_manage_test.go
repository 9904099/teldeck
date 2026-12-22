package tgclient

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/9904099/teldeck/internal/account"
)

func newProxyTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	s := NewService(context.Background(), account.NewStore(filepath.Join(dir, "accounts")), nil, dir)
	if s.proxyErr != nil {
		t.Fatal(s.proxyErr)
	}
	return s
}

func TestApplicationProxyEditDeleteAndDirect(t *testing.T) {
	s := newProxyTestService(t)
	ctx := context.Background()
	a, err := s.AddApplicationProxy("A", "socks5://user:secret@127.0.0.1:1081")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.AddApplicationProxy("B", "http://127.0.0.1:8080")
	if err != nil {
		t.Fatal(err)
	}
	restored := [][]string{}
	s.SetRouteRestorer(func(_ context.Context, accounts []string) error {
		restored = append(restored, accounts)
		return nil
	})
	if _, err := s.ConnectApplicationProxy(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateApplicationProxy(a.ID, "", "socks5://127.0.0.1:1090"); err == nil {
		t.Fatal("address of the route in use must not change underneath connections")
	}
	renamed, err := s.UpdateApplicationProxy(a.ID, "主代理", "")
	if err != nil || renamed.Label != "主代理" {
		t.Fatalf("rename active proxy: %+v %v", renamed, err)
	}
	if _, err := s.UpdateApplicationProxy(b.ID, "", "socks5://user:secret@127.0.0.1:1081"); err == nil {
		t.Fatal("duplicate proxy URL accepted")
	}
	edited, err := s.UpdateApplicationProxy(b.ID, "", "socks5://127.0.0.1:1085")
	if err != nil || edited.Address != "socks5://127.0.0.1:1085" {
		t.Fatalf("edit inactive proxy: %+v %v", edited, err)
	}
	if _, err := s.DeleteApplicationProxy(a.ID); err == nil {
		t.Fatal("active proxy deleted")
	}
	view, err := s.UseDirectRoute(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != "direct" || view.ActiveProxyID != "" || s.proxyBlocked() {
		t.Fatalf("direct route: %+v blocked=%v", view, s.proxyBlocked())
	}
	if s.applicationProxyURL() != "" {
		t.Fatal("direct route must not dial through a proxy")
	}
	view, err = s.DeleteApplicationProxy(a.ID)
	if err != nil || len(view.Items) != 1 || view.Items[0].ID != b.ID {
		t.Fatalf("delete after switching away: %+v %v", view, err)
	}
	if _, err := s.DeleteApplicationProxy("missing"); err == nil {
		t.Fatal("deleting unknown proxy succeeded")
	}
	// Settings must still pass validation after reload.
	reloaded := NewService(context.Background(), s.accounts, nil, s.dataDir)
	if reloaded.proxyErr != nil {
		t.Fatalf("persisted settings invalid: %v", reloaded.proxyErr)
	}
	if got, _ := reloaded.ApplicationProxies(); got.State != "direct" || len(got.Items) != 1 {
		t.Fatalf("reloaded=%+v", got)
	}
}

func TestDeleteDisconnectedActiveProxyClearsSelection(t *testing.T) {
	s := newProxyTestService(t)
	ctx := context.Background()
	a, _ := s.AddApplicationProxy("A", "socks5://127.0.0.1:1081")
	if _, err := s.ConnectApplicationProxy(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DisconnectApplicationProxy(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	view, err := s.DeleteApplicationProxy(a.ID)
	if err != nil || view.ActiveProxyID != "" || view.State != "disconnected" {
		t.Fatalf("view=%+v err=%v", view, err)
	}
	if reloaded := NewService(context.Background(), s.accounts, nil, s.dataDir); reloaded.proxyErr != nil {
		t.Fatalf("persisted settings invalid: %v", reloaded.proxyErr)
	}
}

func TestProxyProbeMeasuresReachabilityWithoutLeakingSecrets(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	s := newProxyTestService(t)
	s.probeTargets = []string{listener.Addr().String()}
	probe, err := s.TestApplicationProxy(context.Background(), "direct")
	if err != nil || !probe.OK || probe.LatencyMS < 1 {
		t.Fatalf("direct probe=%+v err=%v", probe, err)
	}
	// A proxy that refuses connections reports a fixed category only.
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := closed.Addr().String()
	closed.Close()
	p, err := s.AddApplicationProxy("dead", "socks5://user:topsecret@"+dead)
	if err != nil {
		t.Fatal(err)
	}
	probe, err = s.TestApplicationProxy(context.Background(), p.ID)
	if err != nil || probe.OK || probe.Error == "" || strings.Contains(probe.Error, "topsecret") || strings.Contains(probe.Error, dead) {
		t.Fatalf("dead proxy probe=%+v err=%v", probe, err)
	}
	view, _ := s.ApplicationProxies()
	if view.Direct == nil || !view.Direct.OK || view.Items[0].Probe == nil || view.Items[0].Probe.OK {
		t.Fatalf("probe results not exposed: %+v", view)
	}
	if _, err := s.TestApplicationProxy(context.Background(), "missing"); err == nil {
		t.Fatal("unknown proxy probe succeeded")
	}
}
