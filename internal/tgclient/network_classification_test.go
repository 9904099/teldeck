package tgclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"

	"github.com/9904099/teldeck/internal/queue"
	"github.com/gotd/td/tgerr"
)

func TestDownloadTransportClassification(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		network bool
	}{
		{"internal cancel", fmt.Errorf("invoke: %w", context.Canceled), true},
		{"deadline", context.DeadlineExceeded, true},
		{"reset", &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}, true},
		{"eof", io.EOF, true},
		{"permission", &tgerr.Error{Code: 403, Type: "CHAT_ADMIN_REQUIRED"}, false},
		{"auth", &tgerr.Error{Code: 401, Type: "AUTH_KEY_UNREGISTERED"}, false},
		{"missing", errors.New("source message no longer exists"), false},
		{"source", queue.ErrSourceChanged, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := classifyDownloadError(context.Background(), nil, tc.err)
			if queue.IsNetworkError(err) != tc.network {
				t.Fatalf("classification %T %v", err, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if queue.IsNetworkError(classifyDownloadError(ctx, nil, context.Canceled)) {
		t.Fatal("caller cancellation is not networking")
	}
	r := &runner{}
	r.suppressed.Store(true)
	if queue.IsNetworkError(classifyDownloadError(context.Background(), r, context.Canceled)) {
		t.Fatal("lifecycle cancellation is not networking")
	}
}
func TestLifecycleWithdrawsDownloadIntent(t *testing.T) {
	for _, action := range []string{"logout", "disable", "change"} {
		t.Run(action, func(t *testing.T) {
			s, id := restartWithDisconnectedPolicy(t)
			calls := 0
			account := "unset"
			s.SetDownloadInvalidator(func(_ context.Context, a string) error { calls++; account = a; return nil })
			var err error
			if action == "logout" {
				err = s.Logout(context.Background(), "a")
			} else if action == "disable" {
				_, err = s.DisconnectApplicationProxy(context.Background(), id)
			} else {
				_, err = s.ConnectApplicationProxy(context.Background(), id)
			}
			if err != nil {
				t.Fatal(err)
			}
			if calls == 0 {
				t.Fatal("lifecycle did not withdraw download intent")
			}
			if action == "logout" && account != "a" {
				t.Fatal(account)
			}
			if action != "logout" && account != "" {
				t.Fatal("route change must cover every account")
			}
		})
	}
}
